// Package termfilter removes terminal control sequences that let
// untrusted output act on the terminal that displays it.
//
// A Writer passes text, the C0 controls an interactive shell needs
// (BEL, BS, TAB, LF, CR), SGR colour and attribute sequences, and
// cursor movement, erase, insert, delete and scroll-region sequences.
// It drops everything else: OSC, DCS, APC, PM and SOS strings (which
// carry clipboard writes, hyperlinks, titles and iTerm2 file
// transfers), CSI sequences that query or report terminal state or
// change its modes, and other escape sequences. The 8-bit C1 forms of
// these introducers, raw or UTF-8 encoded, are treated like their
// 7-bit equivalents. Passed sequences are written in 7-bit form.
//
// Invalid UTF-8 is replaced with U+FFFD. Sequences split across Write
// calls are reassembled; a sequence longer than a small bound is
// dropped, never flushed raw.
package termfilter

import (
	"bytes"
	"io"
	"strings"
	"unicode/utf8"
)

// maxSeq bounds the bytes buffered for one escape or CSI sequence.
const maxSeq = 64

type state uint8

const (
	stGround  state = iota
	stEsc           // after ESC, collecting intermediates
	stCSI           // after CSI, collecting parameters and intermediates
	stCSIDrop       // inside an over-long CSI, waiting for its final byte
	stEscDrop       // inside an over-long escape, waiting for its final byte
	stStr           // inside an OSC, DCS, APC, PM or SOS string
	stStrEsc        // ESC seen inside a string
)

// A Writer filters what is written to it and writes the result to an
// underlying writer. Each passed sequence reaches the underlying writer
// in a single Write call. A Writer is not safe for concurrent use.
type Writer struct {
	w        io.Writer
	textOnly bool
	st       state
	seq      []byte // pending ESC or CSI sequence, 7-bit form
	part     []byte // pending partial UTF-8 encoding
	out      []byte
}

// NewWriter returns a Writer that writes filtered output to w.
func NewWriter(w io.Writer) *Writer {
	return &Writer{w: w}
}

// Write filters p and writes the result to the underlying writer. It
// returns len(p) unless the underlying write fails; dropped bytes are
// consumed, not reported as short writes.
func (w *Writer) Write(p []byte) (int, error) {
	w.out = w.out[:0]
	buf := p
	if len(w.part) > 0 {
		buf = append(w.part, p...)
		w.part = nil
	}
	for i := 0; i < len(buf); {
		b := buf[i]
		if b < utf8.RuneSelf {
			w.step(rune(b), buf[i:i+1])
			i++
			continue
		}
		if !utf8.FullRune(buf[i:]) {
			w.part = append([]byte(nil), buf[i:]...)
			break
		}
		r, size := utf8.DecodeRune(buf[i:])
		switch {
		case r == utf8.RuneError && size == 1 && b <= 0x9f:
			w.c1(b) // raw 8-bit C1
		case r == utf8.RuneError && size == 1:
			w.step(utf8.RuneError, []byte(string(utf8.RuneError)))
		case r >= 0x80 && r <= 0x9f:
			w.c1(byte(r)) // UTF-8 encoded C1
		default:
			w.step(r, buf[i:i+size])
		}
		i += size
	}
	if len(w.out) > 0 {
		if _, err := w.w.Write(w.out); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// c1 feeds a C1 control as ESC plus its 7-bit final.
func (w *Writer) c1(b byte) {
	w.step(0x1b, nil)
	w.step(rune(b-0x40), nil)
}

// step advances the state machine by one character. raw holds the
// character's input bytes for text that passes in the ground state.
func (w *Writer) step(c rune, raw []byte) {
	switch w.st {
	case stGround:
		w.ground(c, raw)

	case stEsc:
		switch {
		case c == 0x1b:
			w.seq = append(w.seq[:0], 0x1b)
		case c < 0x20 || c >= 0x7f:
			w.reset()
			w.ground(c, raw)
		case len(w.seq) == 1 && c == '[':
			w.seq = append(w.seq, '[')
			w.st = stCSI
		case len(w.seq) == 1 && (c == ']' || c == 'P' || c == 'X' || c == '^' || c == '_'):
			w.seq = w.seq[:0]
			w.st = stStr
		case c < 0x30: // intermediate
			if len(w.seq) >= maxSeq {
				w.seq = w.seq[:0]
				w.st = stEscDrop
				return
			}
			w.seq = append(w.seq, byte(c))
		default: // final
			w.seq = append(w.seq, byte(c))
			if allowEsc(w.seq) {
				w.emit(w.seq)
			}
			w.reset()
		}

	case stCSI:
		switch {
		case c == 0x1b:
			w.seq = append(w.seq[:0], 0x1b)
			w.st = stEsc
		case c < 0x20 || c >= 0x7f:
			w.reset()
			w.ground(c, raw)
		case c < 0x40: // parameter or intermediate
			if len(w.seq) >= maxSeq {
				w.seq = w.seq[:0]
				w.st = stCSIDrop
				return
			}
			w.seq = append(w.seq, byte(c))
		default: // final
			w.seq = append(w.seq, byte(c))
			if allowCSI(w.seq[2:]) {
				w.emit(w.seq)
			}
			w.reset()
		}

	case stCSIDrop, stEscDrop:
		lo := rune(0x40)
		if w.st == stEscDrop {
			lo = 0x30
		}
		switch {
		case c == 0x1b:
			w.seq = append(w.seq[:0], 0x1b)
			w.st = stEsc
		case c < 0x20 || c >= 0x7f:
			w.reset()
			w.ground(c, raw)
		case c >= lo:
			w.reset()
		}

	case stStr:
		switch c {
		case 0x07, 0x18, 0x1a: // BEL ends an OSC; CAN and SUB cancel
			w.reset()
		case 0x1b:
			w.st = stStrEsc
		}

	case stStrEsc:
		if c == '\\' {
			w.reset()
			return
		}
		w.seq = append(w.seq[:0], 0x1b)
		w.st = stEsc
		w.step(c, raw)
	}
}

func (w *Writer) ground(c rune, raw []byte) {
	switch {
	case c == 0x1b:
		w.seq = append(w.seq[:0], 0x1b)
		w.st = stEsc
	case c == '\n' || c == '\t':
		w.out = append(w.out, byte(c))
	case c == '\r' || c == '\b' || c == 0x07:
		if !w.textOnly {
			w.out = append(w.out, byte(c))
		}
	case c < 0x20 || c == 0x7f:
		// Other C0 controls and DEL are dropped.
	default:
		w.out = append(w.out, raw...)
	}
}

func (w *Writer) emit(seq []byte) {
	if !w.textOnly {
		w.out = append(w.out, seq...)
	}
}

func (w *Writer) reset() {
	w.seq = w.seq[:0]
	w.st = stGround
}

// allowEsc reports whether the escape sequence seq (ESC, any
// intermediates, final) may pass.
func allowEsc(seq []byte) bool {
	switch len(seq) {
	case 2:
		// DECSC, DECRC, RI, IND, NEL, DECKPAM, DECKPNM.
		return strings.IndexByte("78MDE=>", seq[1]) >= 0
	case 3:
		// Designate the ASCII, UK or line-drawing set as G0 or G1.
		return (seq[1] == '(' || seq[1] == ')') && strings.IndexByte("0AB", seq[2]) >= 0
	}
	return false
}

// allowCSI reports whether the CSI sequence body (parameters,
// intermediates and final byte, without the introducer) may pass.
func allowCSI(body []byte) bool {
	final := body[len(body)-1]
	params := body[:len(body)-1]
	for _, b := range params {
		switch {
		case b >= '0' && b <= '9', b == ';':
		case b == ':' && final == 'm': // SGR sub-parameters
		default:
			// Private markers (<=>?) and intermediates select
			// queries, reports and mode changes.
			return false
		}
	}
	switch final {
	case 'm': // SGR
		return true
	case 'A', 'B', 'C', 'D', 'E', 'F', 'G', 'H', 'f', 'd', 'e', '`', 'a', 'I', 'Z':
		// Cursor movement and tabulation.
		return true
	case 'J', 'K', 'X', 'P', '@', 'L', 'M':
		// Erase, delete and insert.
		return true
	case 'r': // scroll region
		return true
	case 'S', 'T': // scroll; xterm's five-parameter T starts mouse tracking
		return bytes.IndexByte(params, ';') < 0
	case 's', 'u': // save and restore cursor; with parameters, s sets margins
		return len(params) == 0
	}
	return false
}

// Strip returns b with dangerous sequences removed, as a Writer would
// write it. An incomplete trailing sequence is dropped.
func Strip(b []byte) []byte {
	var buf bytes.Buffer
	NewWriter(&buf).Write(b)
	return buf.Bytes()
}

// Text returns s with every escape sequence and every control
// character other than newline and tab removed. It is for untrusted
// text embedded in messages, such as guest error output.
func Text(s string) string {
	if isPlain(s) {
		return s
	}
	var buf bytes.Buffer
	w := &Writer{w: &buf, textOnly: true}
	w.Write([]byte(s))
	return buf.String()
}

// isPlain reports whether s is valid UTF-8 with no controls other than
// newline and tab.
func isPlain(s string) bool {
	for _, r := range s {
		if r == utf8.RuneError || r == 0x7f || (r < 0x20 && r != '\n' && r != '\t') || (r >= 0x80 && r <= 0x9f) {
			return false
		}
	}
	return true
}
