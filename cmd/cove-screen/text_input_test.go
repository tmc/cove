package main

import (
	"testing"
	"unicode/utf16"
)

func TestEncodeUnicodeTextSteps(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantUnits int
		wantVKeys int
	}{
		{"ascii", "hello", 5, 0},
		{"latin diacritics", "café naïve über ñ ß", 19, 0},
		{"japanese kanji kana", "こんにちは日本語", 8, 0},
		{"korean hangul", "안녕하세요", 5, 0},
		{"chinese", "中文输入法", 5, 0},
		{"arabic rtl", "مرحبا", 5, 0},
		{"emoji surrogate pair", "🙂🚀", 4, 0},
		{"crlf and lf newlines", "a\r\nb\nc", 3, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			steps := encodeUnicodeTextSteps(tt.input)
			var units []uint16
			vkeys := 0
			for _, s := range steps {
				if s.virtualKey != 0 {
					if s.virtualKey != vkReturn {
						t.Fatalf("unexpected virtual key %#x", s.virtualKey)
					}
					vkeys++
				} else {
					units = append(units, s.utf16Unit)
				}
			}
			if len(units) != tt.wantUnits || vkeys != tt.wantVKeys {
				t.Fatalf("got units=%d vkeys=%d, want units=%d vkeys=%d", len(units), vkeys, tt.wantUnits, tt.wantVKeys)
			}
			if tt.wantVKeys == 0 {
				if roundTrip := string(utf16.Decode(units)); roundTrip != tt.input {
					t.Fatalf("utf16 roundtrip = %q, want %q", roundTrip, tt.input)
				}
			}
		})
	}
}
