package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func main() {
	list := flag.Bool("list", false, "list wave input devices without capturing")
	file := flag.String("endpoint-file", "", "stream stereo guest audio to the host in ENDPOINT.JSON")
	legacyFile := flag.String("url-file", "", "alias for -endpoint-file (ENDPOINT.JSON)")
	device := flag.String("device", "auto", "wave input device index, name substring, or auto")
	reconnect := flag.Bool("reconnect", true, "automatically reconnect on transient host or transport errors")
	flag.Parse()
	endpointFile := *file
	if endpointFile == "" {
		endpointFile = *legacyFile
	}
	if flag.NArg() != 0 || *list == (endpointFile != "") {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *list, endpointFile, *device, *reconnect); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "cove-audio:", err)
		os.Exit(1)
	}
}

var winmm = windows.NewLazySystemDLL("winmm.dll")

//go:uintptrescapes
func wave(proc string, args ...uintptr) error {
	code, _, _ := winmm.NewProc(proc).Call(args...)
	if code != 0 {
		return fmt.Errorf("%s: multimedia error %d", proc, code)
	}
	return nil
}

func deviceCaps(id uintptr) (string, uint16, error) {
	var caps struct {
		manufacturer, product uint16
		version               uint32
		name                  [32]uint16
		formats               uint32
		channels, reserved    uint16
	}
	err := wave("waveInGetDevCapsW", id, uintptr(unsafe.Pointer(&caps)), unsafe.Sizeof(caps))
	return windows.UTF16ToString(caps.name[:]), caps.channels, err
}

func enumerateDevices() ([]audioDevice, error) {
	n, _, _ := winmm.NewProc("waveInGetNumDevs").Call()
	devices := make([]audioDevice, 0, n)
	for i := uintptr(0); i < n; i++ {
		name, channels, err := deviceCaps(i)
		if err != nil {
			return nil, err
		}
		devices = append(devices, audioDevice{
			Index:    int(i),
			Name:     name,
			Channels: channels,
		})
	}
	return devices, nil
}

func run(ctx context.Context, list bool, file, selector string, reconnect bool) error {
	devices, err := enumerateDevices()
	if err != nil {
		return err
	}
	if list {
		for _, d := range devices {
			fmt.Printf("%d %q channels=%d\n", d.Index, d.Name, d.Channels)
		}
		return nil
	}
	selected, err := selectAudioDevice(devices, selector)
	if err != nil {
		return err
	}
	cfg, err := loadAudioEndpoint(file)
	if err != nil {
		return err
	}
	captureFn := func(ctx context.Context, w io.Writer) error {
		return capture(ctx, uintptr(selected.Index), selected.Name, w)
	}
	if reconnect {
		return streamWithReconnect(ctx, cfg, captureFn, 200*time.Millisecond, 2*time.Second)
	}
	return stream(ctx, cfg, captureFn)
}

type waveHeader struct {
	data             uintptr
	length, recorded uint32
	user             uintptr
	flags, loops     uint32
	next, reserved   uintptr
}

func capture(ctx context.Context, id uintptr, wantName string, w io.Writer) error {
	event, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		return fmt.Errorf("create audio event: %w", err)
	}
	defer windows.CloseHandle(event)
	// WAVEFORMATEX, PCM stereo at 48 kHz with 16-bit samples.
	format := struct {
		tag, channels      uint16
		rate, bytes        uint32
		align, bits, extra uint16
	}{1, 2, 48000, 192000, 4, 16, 0}
	var h uintptr
	const callbackEvent = 0x50000
	if err := wave("waveInOpen", uintptr(unsafe.Pointer(&h)), id, uintptr(unsafe.Pointer(&format)), uintptr(event), 0, callbackEvent); err != nil {
		return err
	}
	defer wave("waveInClose", h)
	// Device numbering can change between enumeration and opening.
	name, _, err := deviceCaps(h)
	if err != nil || name != wantName {
		return fmt.Errorf("opened audio device changed from %q to %q", wantName, name)
	}

	var pins runtime.Pinner
	defer pins.Unpin()
	// Four 20 ms buffers bound latency if the receiver stalls.
	var buffers [4]struct {
		header waveHeader
		data   [3840]byte
	}
	pins.Pin(&buffers)
	const size = unsafe.Sizeof(waveHeader{})
	for i := range buffers {
		b := &buffers[i]
		b.header.data = uintptr(unsafe.Pointer(&b.data[0]))
		b.header.length = uint32(len(b.data))
		p := uintptr(unsafe.Pointer(&b.header))
		if err := wave("waveInPrepareHeader", h, p, size); err != nil {
			return err
		}
		defer wave("waveInUnprepareHeader", h, p, size)
	}
	defer wave("waveInReset", h)
	for i := range buffers {
		if err := wave("waveInAddBuffer", h, uintptr(unsafe.Pointer(&buffers[i].header)), size); err != nil {
			return err
		}
	}
	if err := wave("waveInStart", h); err != nil {
		return err
	}
	const done = 1
	for i := 0; ctx.Err() == nil; {
		b := &buffers[i]
		if atomic.LoadUint32(&b.header.flags)&done == 0 {
			if _, err := windows.WaitForSingleObject(event, 100); err != nil {
				return fmt.Errorf("wait for audio: %w", err)
			}
			continue
		}
		n := b.header.recorded
		if n > uint32(len(b.data)) || n%4 != 0 {
			return fmt.Errorf("invalid PCM buffer size")
		}
		if _, err := w.Write(b.data[:n]); err != nil {
			return err
		}
		b.header.recorded = 0
		if err := wave("waveInAddBuffer", h, uintptr(unsafe.Pointer(&b.header)), size); err != nil {
			return err
		}
		i = (i + 1) % len(buffers)
	}
	return ctx.Err()
}
