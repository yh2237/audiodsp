// Package wav reads and writes RIFF/WAVE audio as 16-bit integer PCM.
package wav

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
)

// PCM is interleaved 16-bit PCM. Data holds Channels samples per frame.
type PCM struct {
	SampleRate int
	Channels   int
	Data       []int16
}

const (
	headerSize       = 44
	formatPCM        = 1
	formatIEEEFloat  = 3
	formatExtensible = 0xfffe
)

// Initial capacity limit for a data chunk. Larger chunks grow while reading so a
// corrupt size field cannot force a huge allocation before any samples arrive.
const maxInitialSamples = 16 << 20

// Decode reads a RIFF/WAVE stream containing integer PCM (8, 16, 24, or 32-bit),
// IEEE float (32 or 64-bit), or WAVE_FORMAT_EXTENSIBLE wrapping one of those
// formats, and converts samples to 16-bit integer PCM.
// Unknown chunks are skipped, and a data chunk that appears before fmt is ignored.
// When several data chunks follow fmt, the last one is returned. Trailing bytes
// that cannot form a complete sample are discarded. Odd-sized chunks require padding,
// except that a final data chunk may end at EOF without its pad byte.
func Decode(input io.Reader) (*PCM, error) {
	reader := bufio.NewReader(input)
	var headerBuf [12]byte
	if _, err := io.ReadFull(reader, headerBuf[:]); err != nil {
		return nil, err
	}
	if string(headerBuf[0:4]) != "RIFF" || string(headerBuf[8:12]) != "WAVE" {
		return nil, errors.New("wav: invalid header")
	}

	var (
		fmtFound      bool
		dataFound     bool
		audioFormat   uint16
		sampleRate    uint32
		channels      uint16
		bitsPerSample uint16
		samples       []int16
	)
	for {
		var chunk [8]byte
		if _, err := io.ReadFull(reader, chunk[:]); err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
		id := string(chunk[:4])
		size := binary.LittleEndian.Uint32(chunk[4:])
		switch {
		case id == "fmt ":
			if size < 16 {
				return nil, errors.New("wav: invalid fmt chunk")
			}
			var format [16]byte
			if _, err := io.ReadFull(reader, format[:]); err != nil {
				return nil, eof(err)
			}
			audioFormat = binary.LittleEndian.Uint16(format[0:])
			channels = binary.LittleEndian.Uint16(format[2:])
			sampleRate = binary.LittleEndian.Uint32(format[4:])
			bitsPerSample = binary.LittleEndian.Uint16(format[14:])
			if audioFormat == formatExtensible {
				if size < 40 {
					return nil, errors.New("wav: extensible fmt chunk is too short")
				}
				var ext [24]byte
				if _, err := io.ReadFull(reader, ext[:]); err != nil {
					return nil, eof(err)
				}
				audioFormat = binary.LittleEndian.Uint16(ext[8:10])
				if err := skip(reader, int64(size)-40); err != nil {
					return nil, err
				}
			} else if err := skip(reader, int64(size)-16); err != nil {
				return nil, err
			}
			fmtFound = true
		case id == "data" && fmtFound:
			sampleBytes, ok := supportedSampleBytes(audioFormat, bitsPerSample)
			if !ok {
				return nil, fmt.Errorf("wav: unsupported format %d with %d bits", audioFormat, bitsPerSample)
			}
			count64 := uint64(size) / uint64(sampleBytes)
			if count64 > uint64(math.MaxInt) {
				return nil, errors.New("wav: sample count overflows int")
			}
			var err error
			if samples, err = readSamples(reader, int(count64), audioFormat, bitsPerSample, sampleBytes); err != nil {
				return nil, err
			}
			if rem := int64(size % uint32(sampleBytes)); rem > 0 {
				if err := skip(reader, rem); err != nil {
					return nil, err
				}
			}
			dataFound = true
		default:
			if err := skip(reader, int64(size)); err != nil {
				return nil, err
			}
		}
		if size%2 == 1 {
			if _, err := reader.ReadByte(); err != nil {
				if err == io.EOF && id == "data" && fmtFound {
					break
				}
				return nil, eof(err)
			}
		}
	}

	if !fmtFound || !dataFound {
		return nil, errors.New("wav: missing fmt or data chunk")
	}
	if sampleRate == 0 || channels == 0 || sampleRate > math.MaxInt32 {
		return nil, errors.New("wav: sample rate and channels must be positive")
	}
	if len(samples)%int(channels) != 0 {
		return nil, errors.New("wav: sample data is not aligned to channels")
	}
	return &PCM{SampleRate: int(sampleRate), Channels: int(channels), Data: samples}, nil
}

func supportedSampleBytes(format, bitsPerSample uint16) (int, bool) {
	switch {
	case format == formatPCM && (bitsPerSample == 8 || bitsPerSample == 16 || bitsPerSample == 24 || bitsPerSample == 32):
		return int(bitsPerSample / 8), true
	case format == formatIEEEFloat && (bitsPerSample == 32 || bitsPerSample == 64):
		return int(bitsPerSample / 8), true
	default:
		return 0, false
	}
}

// readSamples decodes directly from the bufio buffer without a full-size byte copy.
func readSamples(reader *bufio.Reader, count int, audioFormat, bitsPerSample uint16, sampleBytes int) ([]int16, error) {
	samples := make([]int16, 0, min(count, maxInitialSamples))
	maxChunk := max(1, reader.Size()/sampleBytes)
	for len(samples) < count {
		n := min(count-len(samples), maxChunk)
		data, err := reader.Peek(n * sampleBytes)
		if err != nil {
			return nil, eof(err)
		}
		start := len(samples)
		samples = slices.Grow(samples, n)[:start+n]
		dst := samples[start:]
		switch {
		case audioFormat == formatPCM && bitsPerSample == 8:
			for i := range dst {
				dst[i] = int16(int(data[i])-128) << 8
			}
		case audioFormat == formatPCM && bitsPerSample == 16:
			for i := range dst {
				dst[i] = int16(binary.LittleEndian.Uint16(data[i*2:]))
			}
		case audioFormat == formatPCM && bitsPerSample == 24:
			for i := range dst {
				value := int32(data[i*3]) | int32(data[i*3+1])<<8 | int32(data[i*3+2])<<16
				if value&0x800000 != 0 {
					value -= 0x1000000
				}
				dst[i] = int16(value >> 8)
			}
		case audioFormat == formatPCM && bitsPerSample == 32:
			for i := range dst {
				dst[i] = int16(int32(binary.LittleEndian.Uint32(data[i*4:])) >> 16)
			}
		case audioFormat == formatIEEEFloat && bitsPerSample == 32:
			for i := range dst {
				dst[i] = floatToInt16(float64(math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))))
			}
		case audioFormat == formatIEEEFloat && bitsPerSample == 64:
			for i := range dst {
				dst[i] = floatToInt16(math.Float64frombits(binary.LittleEndian.Uint64(data[i*8:])))
			}
		}
		if _, err := reader.Discard(n * sampleBytes); err != nil {
			return nil, err
		}
	}
	return samples, nil
}

func floatToInt16(value float64) int16 {
	switch {
	case math.IsNaN(value):
		value = 0
	case value > 1:
		value = 1
	case value < -1:
		value = -1
	}
	return int16(math.Round(value * 32767))
}

// ReadFile opens path and decodes its RIFF/WAVE stream.
func ReadFile(path string) (*PCM, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return Decode(file)
}

// WriteFile encodes pcm as 16-bit PCM RIFF/WAVE into path.
func WriteFile(path string, pcm *PCM) (err error) {
	if pcm == nil {
		return errors.New("wav: nil pcm")
	}
	if _, err := header(pcm); err != nil {
		return err
	}
	if len(pcm.Data)%pcm.Channels != 0 {
		return errors.New("wav: sample data is not aligned to channels")
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	return Encode(file, pcm)
}

func skip(reader *bufio.Reader, n int64) error {
	if n <= 0 {
		return nil
	}
	if _, err := io.CopyN(io.Discard, reader, n); err != nil {
		return eof(err)
	}
	return nil
}

// A stream that ends inside a chunk is truncated, not a clean end of input.
func eof(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

func header(pcm *PCM) ([headerSize]byte, error) {
	var out [headerSize]byte
	if pcm.SampleRate <= 0 || pcm.Channels <= 0 || pcm.Channels > math.MaxUint16/2 {
		return out, errors.New("wav: sample rate and channels must be positive")
	}
	byteRate := uint64(pcm.SampleRate) * uint64(pcm.Channels) * 2
	dataSize := uint64(len(pcm.Data)) * 2
	if byteRate > math.MaxUint32 || dataSize > math.MaxUint32-(headerSize-8) {
		return out, errors.New("wav: data does not fit a RIFF/WAVE file")
	}
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:], uint32(dataSize+headerSize-8))
	copy(out[8:16], "WAVEfmt ")
	binary.LittleEndian.PutUint32(out[16:], 16)
	binary.LittleEndian.PutUint16(out[20:], 1)
	binary.LittleEndian.PutUint16(out[22:], uint16(pcm.Channels))
	binary.LittleEndian.PutUint32(out[24:], uint32(pcm.SampleRate))
	binary.LittleEndian.PutUint32(out[28:], uint32(byteRate))
	binary.LittleEndian.PutUint16(out[32:], uint16(pcm.Channels*2))
	binary.LittleEndian.PutUint16(out[34:], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:], uint32(dataSize))
	return out, nil
}

// Encode writes a 44-byte PCM header followed by the samples. Samples are converted
// through a fixed buffer, so the output is not built in memory first.
func Encode(output io.Writer, pcm *PCM) error {
	head, err := header(pcm)
	if err != nil {
		return err
	}
	if _, err := output.Write(head[:]); err != nil {
		return err
	}
	var buffer [8192]byte
	for data := pcm.Data; len(data) > 0; {
		n := min(len(data), len(buffer)/2)
		for i, sample := range data[:n] {
			binary.LittleEndian.PutUint16(buffer[i*2:], uint16(sample))
		}
		if _, err := output.Write(buffer[:n*2]); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

// Bytes returns the encoded file in a newly allocated slice of exactly its size.
func Bytes(pcm *PCM) ([]byte, error) {
	head, err := header(pcm)
	if err != nil {
		return nil, err
	}
	out := make([]byte, headerSize+len(pcm.Data)*2)
	copy(out, head[:])
	for i, sample := range pcm.Data {
		binary.LittleEndian.PutUint16(out[headerSize+i*2:], uint16(sample))
	}
	return out, nil
}
