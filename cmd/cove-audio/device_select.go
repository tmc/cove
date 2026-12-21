package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

type audioDevice struct {
	Index    int
	Name     string
	Channels uint16
}

func (d audioDevice) isStereo() bool {
	return d.Channels >= 2
}

func isIntegratedVirtIOAudio(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "virtio") || strings.Contains(lower, "red hat")
}

func isStereoMixDevice(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "stereo mix") ||
		strings.Contains(lower, "what u hear") ||
		strings.Contains(lower, "loopback")
}

// selectAudioDevice picks a stereo capture device. When selector is "" or
// "auto", it prefers integrated VirtIO sound, then Stereo Mix/loopback, then
// optional VB-CABLE, and finally a sole stereo input device.
func selectAudioDevice(devices []audioDevice, selector string) (audioDevice, error) {
	if len(devices) == 0 {
		return audioDevice{}, fmt.Errorf("no wave input devices found")
	}
	selector = strings.TrimSpace(selector)
	if selector != "" && !strings.EqualFold(selector, "auto") {
		if idx, err := strconv.Atoi(selector); err == nil {
			for _, d := range devices {
				if d.Index == idx {
					if !d.isStereo() {
						return audioDevice{}, fmt.Errorf("audio device %d (%q) is not stereo (%d channels)", d.Index, d.Name, d.Channels)
					}
					return d, nil
				}
			}
			return audioDevice{}, fmt.Errorf("audio device index %d not found", idx)
		}
		lowerSel := strings.ToLower(selector)
		var matches []audioDevice
		for _, d := range devices {
			if strings.Contains(strings.ToLower(d.Name), lowerSel) && d.isStereo() {
				matches = append(matches, d)
			}
		}
		if len(matches) == 1 {
			return matches[0], nil
		}
		if len(matches) > 1 {
			return audioDevice{}, fmt.Errorf("multiple stereo audio devices match %q; specify an index from -list", selector)
		}
		return audioDevice{}, fmt.Errorf("no stereo audio device matching %q", selector)
	}

	pickUnique := func(match func(audioDevice) bool, label string) (audioDevice, bool, error) {
		var matches []audioDevice
		for _, d := range devices {
			if d.isStereo() && match(d) {
				matches = append(matches, d)
			}
		}
		if len(matches) == 1 {
			return matches[0], true, nil
		}
		if len(matches) > 1 {
			return audioDevice{}, false, fmt.Errorf("multiple %s devices found; pass -device <index>", label)
		}
		return audioDevice{}, false, nil
	}

	for _, tier := range []struct {
		label string
		match func(audioDevice) bool
	}{
		{"VirtIO sound", func(d audioDevice) bool { return isIntegratedVirtIOAudio(d.Name) }},
		{"Stereo Mix", func(d audioDevice) bool { return isStereoMixDevice(d.Name) }},
		{"VB-CABLE output", func(d audioDevice) bool { return cableOutput(d.Name) }},
	} {
		if dev, ok, err := pickUnique(tier.match, tier.label); err != nil {
			return audioDevice{}, err
		} else if ok {
			return dev, nil
		}
	}

	var stereo []audioDevice
	for _, d := range devices {
		if d.isStereo() {
			stereo = append(stereo, d)
		}
	}
	if len(stereo) == 1 {
		return stereo[0], nil
	}
	if len(stereo) == 0 {
		return audioDevice{}, fmt.Errorf("no stereo wave input devices found (enable Stereo Mix, VirtIO Sound, or optional VB-CABLE)")
	}
	return audioDevice{}, fmt.Errorf("multiple stereo input devices available; pass -device <index|name> (run -list)")
}

type stereoChannelReport struct {
	LeftPrimary   float64
	LeftCrosstalk float64
	RightPrimary  float64
	RightCrosstalk float64
	LeftSepDB     float64
	RightSepDB    float64
}

func goertzelAmplitude(samples []int16, sampleRate int, freqHz float64) float64 {
	n := len(samples)
	if n == 0 || sampleRate <= 0 {
		return 0
	}
	omega := 2 * math.Pi * freqHz / float64(sampleRate)
	coeff := 2 * math.Cos(omega)
	var sPrev, sPrev2 float64
	for _, x := range samples {
		s := float64(x) + coeff*sPrev - sPrev2
		sPrev2 = sPrev
		sPrev = s
	}
	realPart := sPrev - sPrev2*math.Cos(omega)
	imagPart := sPrev2 * math.Sin(omega)
	return 2 * math.Hypot(realPart, imagPart) / float64(n)
}

// verifyStereoPCM validates s16le interleaved stereo PCM framing and measures
// left/right channel separation at the target test frequencies.
func verifyStereoPCM(pcm []byte, sampleRate int, leftHz, rightHz float64) (stereoChannelReport, error) {
	if len(pcm) == 0 || len(pcm)%4 != 0 {
		return stereoChannelReport{}, fmt.Errorf("invalid stereo s16le byte length %d (must be non-empty multiple of 4)", len(pcm))
	}
	if sampleRate <= 0 {
		return stereoChannelReport{}, fmt.Errorf("invalid sample rate %d", sampleRate)
	}
	frames := len(pcm) / 4
	left := make([]int16, frames)
	right := make([]int16, frames)
	for i := range frames {
		left[i] = int16(binary.LittleEndian.Uint16(pcm[i*4 : i*4+2]))
		right[i] = int16(binary.LittleEndian.Uint16(pcm[i*4+2 : i*4+4]))
	}
	rep := stereoChannelReport{
		LeftPrimary:    goertzelAmplitude(left, sampleRate, leftHz),
		LeftCrosstalk:  goertzelAmplitude(left, sampleRate, rightHz),
		RightPrimary:   goertzelAmplitude(right, sampleRate, rightHz),
		RightCrosstalk: goertzelAmplitude(right, sampleRate, leftHz),
	}
	sepDB := func(primary, cross float64) float64 {
		if primary <= 0 {
			return 0
		}
		if cross < 1e-6 {
			cross = 1e-6
		}
		return 20 * math.Log10(primary/cross)
	}
	rep.LeftSepDB = sepDB(rep.LeftPrimary, rep.LeftCrosstalk)
	rep.RightSepDB = sepDB(rep.RightPrimary, rep.RightCrosstalk)
	return rep, nil
}

func generateStereoTestPCM(sampleRate int, duration time.Duration, leftHz, rightHz, amplitude float64) []byte {
	frames := int(float64(sampleRate) * duration.Seconds())
	buf := make([]byte, frames*4)
	for i := range frames {
		t := float64(i) / float64(sampleRate)
		l := int16(math.Round(amplitude * math.Sin(2*math.Pi*leftHz*t)))
		r := int16(math.Round(amplitude * math.Sin(2*math.Pi*rightHz*t)))
		binary.LittleEndian.PutUint16(buf[i*4:i*4+2], uint16(l))
		binary.LittleEndian.PutUint16(buf[i*4+2:i*4+4], uint16(r))
	}
	return buf
}
