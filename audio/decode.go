// Package audio decodes audio files into interleaved 16-bit PCM.
package audio

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-audio/aiff"
	"github.com/mewkiz/flac"
	"github.com/yh2237/audiodsp/wav"
)

func ReadFile(path string) (*wav.PCM, error) { return ReadFileContext(context.Background(), path) }

func ReadFileContext(ctx context.Context, path string) (*wav.PCM, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := &reader{ctx, f}
	pcm, err := decode(r, strings.ToLower(filepath.Ext(path)))
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && (pcm.Channels < 1 || pcm.SampleRate < 1 || len(pcm.Data) == 0 || len(pcm.Data)%pcm.Channels != 0) {
		err = fmt.Errorf("invalid or empty PCM")
	}
	if err != nil {
		return nil, fmt.Errorf("decode %q: %w", path, err)
	}
	return pcm, nil
}

type reader struct {
	ctx context.Context
	*os.File
}

func (r *reader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.File.Read(p)
}

func decode(r *reader, ext string) (*wav.PCM, error) {
	var head [64]byte
	n, err := r.ReadAt(head[:], 0)
	if err != nil && err != io.EOF {
		return nil, err
	}
	switch string(head[:4]) {
	case "RIFF":
		return wav.Decode(r)
	case "fLaC":
		return readFLAC(r)
	case "FORM":
		return readAIFF(r)
	case "OggS":
		if n >= 36 && bytes.HasPrefix(head[28:n], []byte("OpusHead")) {
			return readOpus(r)
		}
		return readVorbis(r)
	}
	if ext == ".mp3" || string(head[:3]) == "ID3" || head[0] == 255 && head[1]&0xe0 == 0xe0 {
		return readMP3(r)
	}
	return nil, fmt.Errorf("unsupported audio format")
}

func sample(v float64) int16 { return int16(max(-32768, min(32767, math.Round(v*32768)))) }
func integer(v int32, bits uint) int16 {
	if bits > 16 {
		return int16(v >> (bits - 16))
	}
	return int16(v << (16 - bits))
}

func readAIFF(r io.ReadSeeker) (*wav.PCM, error) {
	d := aiff.NewDecoder(r)
	if err := d.FwdToPCM(); err != nil {
		return nil, err
	}
	if d.NumChans == 0 || d.SampleRate <= 0 {
		return nil, fmt.Errorf("invalid AIFF format")
	}
	switch string(d.Encoding[:]) {
	case "\x00\x00\x00\x00", "NONE", "sowt", "twos":
	default:
		return nil, fmt.Errorf("unsupported AIFC encoding %q", d.Encoding)
	}
	b, err := d.FullPCMBuffer()
	if err != nil {
		return nil, err
	}
	pcm := &wav.PCM{SampleRate: d.SampleRate, Channels: int(d.NumChans), Data: make([]int16, len(b.Data))}
	for i, v := range b.Data {
		pcm.Data[i] = integer(int32(v), uint(d.BitDepth))
	}
	return pcm, nil
}

func readFLAC(r io.Reader) (*wav.PCM, error) {
	s, err := flac.New(r)
	if err != nil {
		return nil, err
	}
	pcm := &wav.PCM{SampleRate: int(s.Info.SampleRate), Channels: int(s.Info.NChannels)}
	for {
		frame, err := s.ParseNext()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(frame.Subframes) != pcm.Channels {
			return nil, fmt.Errorf("FLAC channel count changed")
		}
		for i := 0; i < int(frame.BlockSize); i++ {
			for _, ch := range frame.Subframes {
				pcm.Data = append(pcm.Data, integer(ch.Samples[i], uint(s.Info.BitsPerSample)))
			}
		}
	}
	return pcm, nil
}
