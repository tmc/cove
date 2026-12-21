package main

import "unicode/utf16"

type textInputStep struct {
	virtualKey uint16 // non-zero for control keys like VK_RETURN
	utf16Unit  uint16 // non-zero for KEYEVENTF_UNICODE scan code
}

const vkReturn = 0x0D

// encodeUnicodeTextSteps converts UTF-8 text into Windows SendInput steps.
// Newlines become VK_RETURN so multi-line IME/text commits work in standard
// Win32 controls, while all other runes (including international scripts and
// surrogate-pair emoji) are encoded as UTF-16 code units.
func encodeUnicodeTextSteps(text string) []textInputStep {
	runes := []rune(text)
	steps := make([]textInputStep, 0, len(runes))
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '\r' {
			if i+1 < len(runes) && runes[i+1] == '\n' {
				i++
			}
			steps = append(steps, textInputStep{virtualKey: vkReturn})
			continue
		}
		if r == '\n' {
			steps = append(steps, textInputStep{virtualKey: vkReturn})
			continue
		}
		r1, r2 := utf16.EncodeRune(r)
		if r1 == '\uFFFD' && r2 == '\uFFFD' {
			steps = append(steps, textInputStep{utf16Unit: uint16(r)})
		} else {
			steps = append(steps, textInputStep{utf16Unit: uint16(r1)}, textInputStep{utf16Unit: uint16(r2)})
		}
	}
	return steps
}
