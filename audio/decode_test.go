package audio_test

import (
	"math"
	"testing"

	"github.com/yh2237/audiodsp/audio"
)

func TestGaplessTiming(t *testing.T) {
	// 80 ms of 1 kHz stereo audio at 48 kHz, including codec delay metadata.
	for _, path := range []string{"testdata/tone.mp3", "testdata/tone.opus"} {
		t.Run(path, func(t *testing.T) {
			pcm, err := audio.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if pcm.SampleRate != 48000 || pcm.Channels != 2 || len(pcm.Data) != 3840*2 {
				t.Fatalf("got %d Hz, %d channels, %d samples", pcm.SampleRate, pcm.Channels, len(pcm.Data))
			}
			for _, start := range []int{0, 3840 - 480} {
				var dot, energy float64
				for i := start; i < start+480; i++ {
					v := float64(pcm.Data[2*i])
					dot += v * math.Sin(2*math.Pi*float64(i)/48)
					energy += v * v
				}
				if energy == 0 || dot/math.Sqrt(240*energy) < 0.9 {
					t.Fatalf("misaligned tone at frame %d", start)
				}
			}
		})
	}
}
