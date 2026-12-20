package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func FuzzValidateTransferName(f *testing.F) {
	seeds := []string{
		"",
		".",
		"..",
		"/",
		`\`,
		"document.txt",
		"sub/document.txt",
		"a/b/c/file.bin",
		"日本語.txt",
		"../escape",
		`sub\..\escape`,
		`sub/../../escape`,
		"document:stream",
		"C:/Windows/win.ini",
		`C:\Windows\win.ini`,
		"name\x00.txt",
		"document.",
		"document ",
		"sub./file.txt",
		"sub /file.txt",
		"NUL",
		"nul.txt",
		"CON",
		"con.tar.gz",
		"PRN",
		"AUX",
		"CLOCK$",
		"CONIN$",
		"CONOUT$",
		"COM1",
		"sub/COM1.dat",
		"COM9.txt",
		"COM0.txt",
		"LPT1",
		"LPT9",
		"LPT0",
		`\\server\share\file.txt`,
		"//server/share/file.txt",
		".hidden",
		"sub/.hidden/file",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	reserved := map[string]bool{
		"CON": true, "PRN": true, "AUX": true, "NUL": true,
		"CONIN$": true, "CONOUT$": true, "CLOCK$": true,
		"COM1": true, "COM2": true, "COM3": true, "COM4": true,
		"COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
		"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true,
		"LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	}

	f.Fuzz(func(t *testing.T, name string) {
		err := validateTransferName(name)
		if err != nil {
			return
		}
		if name == "" || filepath.Clean(name) == "." || !filepath.IsLocal(name) {
			t.Fatalf("accepted non-local or empty path %q", name)
		}
		if strings.ContainsAny(name, ":\x00") {
			t.Fatalf("accepted forbidden char in %q", name)
		}
		for _, part := range strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == '\\' }) {
			if part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
				t.Fatalf("accepted ambiguous segment %q in %q", part, name)
			}
			base, _, _ := strings.Cut(strings.ToUpper(part), ".")
			if reserved[base] {
				t.Fatalf("accepted reserved device name %q in %q", part, name)
			}
		}
	})
}
