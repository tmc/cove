package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"path"
	"strings"
	"testing"
)

func buildFuzzCoverectPacket(w, h uint16, rects []struct {
	x, y, rw, rh uint16
	format       byte
	data         []byte
}) []byte {
	var buf bytes.Buffer
	buf.WriteString("COVERECT")
	_ = binary.Write(&buf, binary.BigEndian, w)
	_ = binary.Write(&buf, binary.BigEndian, h)
	_ = binary.Write(&buf, binary.BigEndian, uint16(len(rects)))
	for _, r := range rects {
		_ = binary.Write(&buf, binary.BigEndian, r.x)
		_ = binary.Write(&buf, binary.BigEndian, r.y)
		_ = binary.Write(&buf, binary.BigEndian, r.rw)
		_ = binary.Write(&buf, binary.BigEndian, r.rh)
		buf.WriteByte(r.format)
		_ = binary.Write(&buf, binary.BigEndian, uint32(len(r.data)))
		buf.Write(r.data)
	}
	return buf.Bytes()
}

func FuzzIngestDirtyRects(f *testing.F) {
	var jpegBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.SetRGBA(0, 0, color.RGBA{R: 255, G: 128, B: 64, A: 255})
	_ = jpeg.Encode(&jpegBuf, img, &jpeg.Options{Quality: 75})

	rgbaTile := bytes.Repeat([]byte{1, 2, 3, 255}, 4*4)
	bgraTile := bytes.Repeat([]byte{3, 2, 1, 255}, 4*4)

	seeds := [][]byte{
		{},
		[]byte("COVERECT"),
		[]byte("COVERECT\x00\x08\x00\x08\x00\x00"),
		buildFuzzCoverectPacket(8, 8, nil),
		buildFuzzCoverectPacket(8, 8, []struct {
			x, y, rw, rh uint16
			format       byte
			data         []byte
		}{{0, 0, 4, 4, 2, rgbaTile}}),
		buildFuzzCoverectPacket(8, 8, []struct {
			x, y, rw, rh uint16
			format       byte
			data         []byte
		}{{4, 4, 4, 4, 3, bgraTile}}),
		buildFuzzCoverectPacket(8, 8, []struct {
			x, y, rw, rh uint16
			format       byte
			data         []byte
		}{{0, 0, 4, 4, 1, jpegBuf.Bytes()}}),
		buildFuzzCoverectPacket(8, 8, []struct {
			x, y, rw, rh uint16
			format       byte
			data         []byte
		}{{6, 6, 4, 4, 2, rgbaTile}}),
		buildFuzzCoverectPacket(8, 8, []struct {
			x, y, rw, rh uint16
			format       byte
			data         []byte
		}{{0, 0, 4, 4, 99, rgbaTile}}),
		buildFuzzCoverectPacket(65535, 65535, nil),
		append(buildFuzzCoverectPacket(8, 8, nil), 0xff),
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, body []byte) {
		s := newVZDisplayServer("fuzz-tok")
		s.session = "fuzz-session"
		s.latestRGBA = image.NewRGBA(image.Rect(0, 0, 8, 8))
		s.size = image.Pt(8, 8)
		s.needKeyframe.Store(false)

		err := s.ingestDirtyRects("fuzz-session", body)
		if err == nil {
			if len(body) < 14 {
				t.Fatalf("ingestDirtyRects accepted short body len=%d", len(body))
			}
			w := int(binary.BigEndian.Uint16(body[8:10]))
			h := int(binary.BigEndian.Uint16(body[10:12]))
			if !vzValidFrameSize(w, h) {
				t.Fatalf("ingestDirtyRects accepted invalid dimensions %dx%d", w, h)
			}
			if (w != 8 || h != 8) && !s.needKeyframe.Load() {
				t.Fatalf("dimension mismatch %dx%d did not request keyframe", w, h)
			}
		}

		// Session mismatch must never panic and must request keyframe if packet parses.
		s.needKeyframe.Store(false)
		if err := s.ingestDirtyRects("other-session", body); err == nil {
			if !s.needKeyframe.Load() {
				t.Fatalf("session mismatch did not request keyframe")
			}
		}
	})
}

func FuzzIsAllowedGuestPath(f *testing.F) {
	seeds := [][2]string{
		{`C:\Cove\hello.txt`, `C:\Cove`},
		{`c:/cove/sub/file.bin`, `C:\Cove`},
		{`C:\Cove\日本語.txt`, `C:\Cove`},
		{`C:\Cove`, `C:\Cove`},
		{`C:\Cove\`, `C:\Cove`},
		{`C:\CoveEvil\hello.txt`, `C:\Cove`},
		{`C:\Cove\..\Windows\win.ini`, `C:\Cove`},
		{`C:\Cove\sub\..\..\Windows\win.ini`, `C:\Cove`},
		{`C:\Cove\.\hello.txt`, `C:\Cove`},
		{`C:\Cove\\hello.txt`, `C:\Cove`},
		{`\\server\share\hello.txt`, `C:\Cove`},
		{`//server/share/hello.txt`, `C:\Cove`},
		{`C:\Cove\hello.txt:ads`, `C:\Cove`},
		{"C:\\Cove\\hello\x00.txt", `C:\Cove`},
		{`C:\Cove\hello.`, `C:\Cove`},
		{`C:\Cove\hello `, `C:\Cove`},
		{`C:\Cove\sub.\hello.txt`, `C:\Cove`},
		{`C:\Cove\sub \hello.txt`, `C:\Cove`},
		{`C:\Cove\CON`, `C:\Cove`},
		{`C:\Cove\nul.txt`, `C:\Cove`},
		{`C:\Cove\sub\COM1.dat`, `C:\Cove`},
		{`C:\Cove\LPT9`, `C:\Cove`},
		{`C:\Cove\CONIN$`, `C:\Cove`},
		{`C:\Cove\CONOUT$`, `C:\Cove`},
		{`C:\Cove\CLOCK$`, `C:\Cove`},
		{"", `C:\Cove`},
		{`C:\Cove\a.txt`, ""},
	}
	for _, s := range seeds {
		f.Add(s[0], s[1])
	}

	reserved := map[string]bool{
		"CON": true, "PRN": true, "AUX": true, "NUL": true,
		"CONIN$": true, "CONOUT$": true, "CLOCK$": true,
		"COM1": true, "COM2": true, "COM3": true, "COM4": true,
		"COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
		"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true,
		"LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	}

	f.Fuzz(func(t *testing.T, guestPath, root string) {
		if !isAllowedGuestPath(guestPath, root) {
			return
		}
		if guestPath == "" || root == "" {
			t.Fatalf("accepted empty path/root: (%q, %q)", guestPath, root)
		}
		if strings.ContainsRune(guestPath, 0) || strings.ContainsRune(root, 0) {
			t.Fatalf("accepted null byte: (%q, %q)", guestPath, root)
		}
		if strings.HasPrefix(guestPath, `\\`) || strings.HasPrefix(guestPath, "//") {
			t.Fatalf("accepted UNC path: (%q, %q)", guestPath, root)
		}
		normRoot := strings.TrimRight(strings.ReplaceAll(root, `\`, "/"), "/")
		rawGuest := strings.ReplaceAll(guestPath, `\`, "/")
		if strings.HasSuffix(rawGuest, "/") {
			t.Fatalf("accepted directory path: (%q, %q)", guestPath, root)
		}
		lowerClean := strings.ToLower(path.Clean(rawGuest))
		if !strings.HasPrefix(lowerClean, strings.ToLower(normRoot)+"/") {
			t.Fatalf("cleaned path escaped root: guest=%q clean=%q root=%q", guestPath, lowerClean, normRoot)
		}
		rel := rawGuest[len(normRoot)+1:]
		for _, part := range strings.Split(rel, "/") {
			if part == "" || part == "." || part == ".." {
				t.Fatalf("accepted traversal/empty segment %q in %q", part, guestPath)
			}
			if strings.ContainsAny(part, ":\x00") {
				t.Fatalf("accepted colon/null in segment %q of %q", part, guestPath)
			}
			if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
				t.Fatalf("accepted trailing dot/space in segment %q of %q", part, guestPath)
			}
			base, _, _ := strings.Cut(strings.ToUpper(part), ".")
			if reserved[base] {
				t.Fatalf("accepted reserved device name %q in %q", part, guestPath)
			}
		}
	})
}
