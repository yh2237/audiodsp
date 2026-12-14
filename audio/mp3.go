package audio

import (
	"encoding/binary"
	"io"

	"github.com/hajimehoshi/go-mp3"
	"github.com/yh2237/audiodsp/wav"
)

type mp3Layout struct {
	mono          bool
	skip, padding int
}

func mp3Header(r io.ReaderAt) mp3Layout {
	var data [256]byte
	n, _ := r.ReadAt(data[:], 0)
	if n >= 10 && string(data[:3]) == "ID3" {
		var size int64
		for _, b := range data[6:10] {
			size = size*128 + int64(b&127)
		}
		n, _ = r.ReadAt(data[:], 10+size)
	}
	if n < 4 || data[0] != 255 || data[1]&0xe0 != 0xe0 {
		return mp3Layout{}
	}
	h := mp3Layout{mono: data[3]>>6 == 3}
	samples, offset := 1152, 36
	if h.mono {
		offset = 21
	}
	if data[1]&0x18 != 0x18 {
		samples = 576
		offset = 21
		if h.mono {
			offset = 13
		}
	}
	if n < offset+8 {
		return h
	}
	tag := string(data[offset : offset+4])
	if tag != "Xing" && tag != "Info" {
		return h
	}
	h.skip = samples
	fields := binary.BigEndian.Uint32(data[offset+4:])
	offset += 8
	for bit, length := range []int{4, 4, 100, 4} {
		if fields&(1<<bit) != 0 {
			offset += length
		}
	}
	if n < offset+24 {
		return h
	}
	switch string(data[offset : offset+4]) {
	case "LAME", "Lavc", "Lavf":
	default:
		return h
	}
	b := data[offset+21 : offset+24]
	delay := int(b[0])<<4 | int(b[1]>>4)
	padding := int(b[1]&15)<<8 | int(b[2])
	// Layer III synthesis adds 529 samples to the encoder delay.
	if padding >= 529 {
		h.skip += delay + 529
		h.padding = padding - 529
	}
	return h
}

func readMP3(r *reader) (*wav.PCM, error) {
	h := mp3Header(r)
	d, err := mp3.NewDecoder(struct{ io.Reader }{r})
	if err != nil {
		return nil, err
	}
	pcm := &wav.PCM{SampleRate: d.SampleRate(), Channels: 2}
	if h.mono {
		pcm.Channels = 1
	}
	var buf [8192]byte
	for {
		n, err := io.ReadFull(d, buf[:])
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return nil, err
		}
		for i := 0; i+4 <= n; i += 4 {
			pcm.Data = append(pcm.Data, int16(binary.LittleEndian.Uint16(buf[i:])))
			if !h.mono {
				pcm.Data = append(pcm.Data, int16(binary.LittleEndian.Uint16(buf[i+2:])))
			}
		}
		if err != nil {
			break
		}
	}
	if h.skip+h.padding >= len(pcm.Data)/pcm.Channels {
		return nil, io.ErrUnexpectedEOF
	}
	pcm.Data = pcm.Data[h.skip*pcm.Channels : len(pcm.Data)-h.padding*pcm.Channels]
	return pcm, nil
}
