package termfilter

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"testing"
	"unicode/utf8"
)

const (
	esc = "\x1b"
	csi = "\x1b["
	st  = "\x1b\\"
)

var stripTests = []struct {
	name string
	in   string
	want string
}{
	{"plain", "hello, world\n", "hello, world\n"},
	{"utf8", "héllo €𝄞\n", "héllo €𝄞\n"},
	{"shell controls", "a\tb\r\n\b\a", "a\tb\r\n\b\a"},
	{"other c0", "a\x00b\x01c\x0ed\x0fe\x7ff", "abcdef"},

	{"sgr", csi + "1;31mred" + csi + "m", csi + "1;31mred" + csi + "m"},
	{"sgr truecolor colon", csi + "38:2::1:2:3mx", csi + "38:2::1:2:3mx"},
	{"sgr private", csi + ">4;2m", ""},
	{"sgr question", csi + "?4m", ""},
	{"private after param", csi + "1?m", ""},
	{"cursor", csi + "10;20H" + csi + "A" + csi + "3C" + csi + "2J" + csi + "K",
		csi + "10;20H" + csi + "A" + csi + "3C" + csi + "2J" + csi + "K"},
	{"scroll region", csi + "1;24r", csi + "1;24r"},
	{"scroll one param", csi + "3S" + csi + "2T", csi + "3S" + csi + "2T"},
	{"mouse tracking T", csi + "1;2;3;4;5T", ""},
	{"save restore", csi + "s" + csi + "u", csi + "s" + csi + "u"},
	{"margins s", csi + "1;80s", ""},
	{"colon outside sgr", csi + "1:2H", ""},
	{"intermediate", csi + "2 q", ""},
	{"window ops", csi + "21t" + csi + "14t", ""},
	{"device status", csi + "6n" + csi + "5n", ""},
	{"device attributes", csi + "c" + csi + ">c" + csi + "=c", ""},
	{"modes", csi + "?1049h" + csi + "?25l" + csi + "4h" + csi + "?1000h" + csi + "?2004h", ""},
	{"decrqm", csi + "?2026$p", ""},

	{"osc52 bel", "a" + esc + "]52;c;aGVsbG8=\x07b", "ab"},
	{"osc52 st", "a" + esc + "]52;c;aGVsbG8=" + st + "b", "ab"},
	{"osc8", esc + "]8;;http://evil/" + st + "click" + esc + "]8;;" + st, "click"},
	{"osc title", esc + "]0;pwned\x07x", "x"},
	{"osc 1337 file", esc + "]1337;File=name=eA==;inline=0:AAAA\x07", ""},
	{"dcs decrqss", esc + "P$qm" + st + "x", "x"},
	{"dcs tmux passthrough", esc + "Ptmux;" + esc + esc + "]52;c;eA==\x07" + st + "y", "y"},
	{"apc", esc + "_Gf=100;AAAA" + st + "z", "z"},
	{"pm sos", esc + "^pm" + st + esc + "Xsos" + st + "z", "z"},
	{"string cancelled", esc + "]52;c;x\x18ok", "ok"},
	{"esc in string starts sequence", esc + "]0;t" + esc + "[31mx", csi + "31mx"},

	{"esc allowed", esc + "7" + esc + "8" + esc + "M" + esc + "=" + esc + ">", esc + "7" + esc + "8" + esc + "M" + esc + "=" + esc + ">"},
	{"charset", esc + "(0q" + esc + "(B", esc + "(0q" + esc + "(B"},
	{"ris", esc + "cx", "x"},
	{"decid", esc + "Zx", "x"},
	{"decaln", esc + "#8x", "x"},
	{"utf8 off", esc + "%@x", "x"},
	{"esc then control", esc + "\nx", "\nx"},
	{"esc esc", esc + esc + "[1m", csi + "1m"},
	{"csi aborted by control", csi + "31\nm", "\nm"},
	{"csi aborted by esc", csi + "31" + csi + "1m", csi + "1m"},

	{"c1 raw csi sgr", "\x9b1mx", csi + "1mx"},
	{"c1 raw csi query", "\x9b6nx", "x"},
	{"c1 raw osc", "\x9d52;c;eA==\x9cx", "x"},
	{"c1 raw dcs", "\x90$qm\x9cx", "x"},
	{"c1 utf8 csi query", "\u009b6nx", "x"},
	{"c1 utf8 osc", "\u009d52;c;eA==\u009cx", "x"},
	{"c1 utf8 st", esc + "]52;c;x\u009cx", "x"},
	{"invalid utf8", "a\xffb\xe2\x82c", "a�b�c"},

	{"over-long csi", csi + string(bytes.Repeat([]byte("1;"), 100)) + "mx", "x"},
	{"over-long csi then text", csi + string(bytes.Repeat([]byte("1"), 200)) + "Hok", "ok"},
	{"over-long escape", esc + string(bytes.Repeat([]byte(" "), 100)) + "Fok", "ok"},
	{"incomplete trailing", "x" + csi + "31", "x"},
}

func TestStrip(t *testing.T) {
	for _, tt := range stripTests {
		t.Run(tt.name, func(t *testing.T) {
			if got := string(Strip([]byte(tt.in))); got != tt.want {
				t.Errorf("Strip(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestWriterSplit(t *testing.T) {
	for _, tt := range stripTests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			w := NewWriter(&buf)
			for i := range len(tt.in) {
				n, err := w.Write([]byte{tt.in[i]})
				if n != 1 || err != nil {
					t.Fatalf("Write = %d, %v; want 1, nil", n, err)
				}
			}
			if got := buf.String(); got != tt.want {
				t.Errorf("byte-at-a-time %q = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestWriterAtomic checks that a passed sequence reaches the underlying
// writer in one Write, so output interleaved from another writer cannot
// split it.
func TestWriterAtomic(t *testing.T) {
	var rec recorder
	w := NewWriter(&rec)
	for _, s := range []string{"\x1b", "[", "3", "1", "m", "x"} {
		w.Write([]byte(s))
	}
	want := []string{csi + "31m", "x"}
	if len(rec.writes) != len(want) {
		t.Fatalf("writes = %q, want %q", rec.writes, want)
	}
	for i := range want {
		if rec.writes[i] != want[i] {
			t.Fatalf("writes = %q, want %q", rec.writes, want)
		}
	}
}

type recorder struct{ writes []string }

func (r *recorder) Write(p []byte) (int, error) {
	r.writes = append(r.writes, string(p))
	return len(p), nil
}

func TestWriterError(t *testing.T) {
	want := errors.New("boom")
	w := NewWriter(errWriter{want})
	if n, err := w.Write([]byte("x")); n != 0 || err != want {
		t.Errorf("Write = %d, %v; want 0, %v", n, err, want)
	}
	// Dropped input writes nothing and so cannot fail.
	if n, err := w.Write([]byte(csi + "6n")); n != 4 || err != nil {
		t.Errorf("Write = %d, %v; want 4, nil", n, err)
	}
}

type errWriter struct{ err error }

func (w errWriter) Write([]byte) (int, error) { return 0, w.err }

func TestText(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"exit 1: no such file", "exit 1: no such file"},
		{"line one\n\tline two", "line one\n\tline two"},
		{"spoof\rok", "spoofok"},
		{"red " + csi + "31mtext" + csi + "0m", "red text"},
		{"clip " + esc + "]52;c;eA==\x07done", "clip done"},
		{"bs\b\b\bx\a", "bsx"},
		{"c1 \x9b6n \u009d0;t\u009c.", "c1  ."},
		{"bad \xff", "bad �"},
	}
	for _, tt := range tests {
		if got := Text(tt.in); got != tt.want {
			t.Errorf("Text(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// safeOutput matches output a Writer may produce. It is written
// independently of the state machine.
var safeOutput = regexp.MustCompile(`^(?:` +
	`[^\x00-\x1f\x7f\x{80}-\x{9f}]` + // text
	`|[\x07\x08\t\n\r]` +
	`|\x1b\[[0-9;:]*m` +
	"|\\x1b\\[[0-9;]*[ABCDEFGHfde`aIZJKXP@LMr]" +
	`|\x1b\[[0-9]*[ST]` +
	`|\x1b\[[su]` +
	`|\x1b[78MDE=>]` +
	`|\x1b[()][0AB]` +
	`)*$`)

var safeText = regexp.MustCompile(`^[^\x00-\x08\x0b-\x1f\x7f\x{80}-\x{9f}]*$`)

func checkOutput(t *testing.T, in, out []byte) {
	t.Helper()
	if !utf8.Valid(out) {
		t.Fatalf("Strip(%q) = %q: invalid UTF-8", in, out)
	}
	if !safeOutput.Match(out) {
		t.Fatalf("Strip(%q) = %q: unsafe output", in, out)
	}
	if again := Strip(out); !bytes.Equal(again, out) {
		t.Fatalf("Strip not idempotent: Strip(%q) = %q, Strip of that = %q", in, out, again)
	}
}

func FuzzStrip(f *testing.F) {
	for _, tt := range stripTests {
		f.Add([]byte(tt.in), uint8(3))
	}
	f.Fuzz(func(t *testing.T, in []byte, chunk uint8) {
		out := Strip(in)
		checkOutput(t, in, out)

		// Any chunking gives the same output.
		n := int(chunk%16) + 1
		var buf bytes.Buffer
		w := NewWriter(&buf)
		for p := in; len(p) > 0; {
			k := min(n, len(p))
			if m, err := w.Write(p[:k]); m != k || err != nil {
				t.Fatalf("Write = %d, %v; want %d, nil", m, err, k)
			}
			p = p[k:]
		}
		if !bytes.Equal(buf.Bytes(), out) {
			t.Fatalf("chunked by %d: %q, want %q", n, buf.Bytes(), out)
		}

		text := Text(string(in))
		if !utf8.ValidString(text) || !safeText.MatchString(text) {
			t.Fatalf("Text(%q) = %q: unsafe output", in, text)
		}
		if Text(text) != text {
			t.Fatalf("Text not idempotent on %q", in)
		}
	})
}

func BenchmarkWriter(b *testing.B) {
	line := []byte("drwxr-xr-x  5 user staff  160 " + csi + "1;34mdir" + csi + "0m\n")
	data := bytes.Repeat(line, 1000)
	w := NewWriter(io.Discard)
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		w.Write(data)
	}
}
