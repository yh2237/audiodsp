package audio

import (
	"fmt"
	"io"
	"math"

	"github.com/jfreymuth/oggvorbis"
	"github.com/thesyncim/gopus"
	"github.com/thesyncim/gopus/container/ogg"
	"github.com/yh2237/audiodsp/wav"
)

func readVorbis(r io.Reader) (*wav.PCM, error) {
	d, err := oggvorbis.NewReader(r)
	if err != nil {
		return nil, err
	}
	pcm := &wav.PCM{SampleRate: d.SampleRate(), Channels: d.Channels()}
	buf := make([]float32, 4096*pcm.Channels)
	for {
		n, err := d.Read(buf)
		for _, v := range buf[:n] {
			pcm.Data = append(pcm.Data, sample(float64(v)))
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, io.ErrNoProgress
		}
	}
	return pcm, nil
}

func readOpus(r io.Reader) (*wav.PCM, error) {
	stream, err := ogg.NewReader(r)
	if err != nil {
		return nil, err
	}
	channels := int(stream.Channels())
	if channels < 1 || channels > 2 || stream.Header.MappingFamily != 0 {
		return nil, fmt.Errorf("unsupported Opus channel mapping")
	}
	d, err := gopus.NewDecoder(gopus.DefaultDecoderConfig(48000, channels))
	if err != nil {
		return nil, err
	}
	gain := math.Pow(10, float64(stream.Header.OutputGain)/(20*256))
	pcm := &wav.PCM{SampleRate: 48000, Channels: channels}
	buf := make([]float32, 5760*channels)
	var end uint64
	for {
		packet, pos, err := stream.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		n, err := d.Decode(packet, buf)
		if err != nil {
			return nil, err
		}
		for _, v := range buf[:n*channels] {
			pcm.Data = append(pcm.Data, sample(float64(v)*gain))
		}
		end = pos
	}
	start := int(stream.PreSkip())
	if end <= uint64(start) || end > uint64(len(pcm.Data)/channels) {
		return nil, fmt.Errorf("invalid Opus playback range")
	}
	pcm.Data = pcm.Data[start*channels : int(end)*channels]
	return pcm, nil
}
