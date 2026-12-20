package main

import (
	"fmt"

	"github.com/tmc/apple/appkit"
)

// Command maps to the Windows key; Option maps to Alt. AppKit retains Cmd-Q/W.
var vzWindowsKeys = [128]uint16{
	0: 'A', 1: 'S', 2: 'D', 3: 'F', 4: 'H', 5: 'G', 6: 'Z', 7: 'X', 8: 'C', 9: 'V',
	11: 'B', 12: 'Q', 13: 'W', 14: 'E', 15: 'R', 16: 'Y', 17: 'T',
	18: '1', 19: '2', 20: '3', 21: '4', 22: '6', 23: '5', 24: 0xBB,
	25: '9', 26: '7', 27: 0xBD, 28: '8', 29: '0', 30: 0xDD, 31: 'O',
	32: 'U', 33: 0xDB, 34: 'I', 35: 'P', 36: 0x0D, 37: 'L', 38: 'J', 39: 0xDE,
	40: 'K', 41: 0xBA, 42: 0xDC, 43: 0xBC, 44: 0xBF, 45: 'N', 46: 'M', 47: 0xBE,
	48: 0x09, 49: 0x20, 50: 0xC0, 51: 0x08, 53: 0x1B,
	54: 0x5C, 55: 0x5B, 56: 0xA0, 58: 0xA4, 59: 0xA2,
	60: 0xA1, 61: 0xA5, 62: 0xA3,
	65: 0x6E, 67: 0x6A, 69: 0x6B, 75: 0x6F, 76: 0x0D, 78: 0x6D,
	82: 0x60, 83: 0x61, 84: 0x62, 85: 0x63, 86: 0x64, 87: 0x65,
	88: 0x66, 89: 0x67, 91: 0x68, 92: 0x69,
	96: 0x74, 97: 0x75, 98: 0x76, 99: 0x72, 100: 0x77, 101: 0x78,
	103: 0x7A, 109: 0x79, 111: 0x7B, 115: 0x24, 116: 0x21, 117: 0x2E,
	118: 0x73, 119: 0x23, 120: 0x71, 121: 0x22, 122: 0x70,
	123: 0x25, 124: 0x27, 125: 0x28, 126: 0x26,
}

func (i *vzDisplayInput) key(code uint16, text string, down bool) {
	if int(code) >= len(vzWindowsKeys) || vzWindowsKeys[code] == 0 {
		if down && text != "" {
			i.server.enqueue(vzTextCommand(text))
		}
		return
	}
	vk := vzWindowsKeys[code]
	if down {
		i.pressed[code] = true
		i.server.enqueue(fmt.Sprintf("kbd:%d,1", vk))
	} else if i.pressed[code] {
		i.pressed[code] = false
		i.server.enqueue(fmt.Sprintf("kbd:%d,0", vk))
	}
}

func (i *vzDisplayInput) modifiers(code uint16, flags appkit.NSEventModifierFlags) {
	var mask appkit.NSEventModifierFlags
	switch code {
	case 54, 55:
		mask = appkit.NSEventModifierFlagCommand
	case 56, 60:
		mask = appkit.NSEventModifierFlagShift
	case 58, 61:
		mask = appkit.NSEventModifierFlagOption
	case 59, 62:
		mask = appkit.NSEventModifierFlagControl
	default:
		return
	}
	i.key(code, "", flags&mask != 0 && !i.pressed[code])
}

func (i *vzDisplayInput) release() {
	clear(i.pressed[:])
	i.server.enqueue("release")
}
