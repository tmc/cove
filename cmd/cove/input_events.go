// input_events.go — CGEvent keyboard and mouse event helpers backed by
// github.com/tmc/apple/coregraphics.

package main

import (
	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/coregraphics"
)

// CGEvent mouse and keyboard event types.
const (
	cgEventLeftMouseDown  = uint32(coregraphics.KCGEventLeftMouseDown)
	cgEventLeftMouseUp    = uint32(coregraphics.KCGEventLeftMouseUp)
	cgEventRightMouseDown = uint32(coregraphics.KCGEventRightMouseDown)
	cgEventRightMouseUp   = uint32(coregraphics.KCGEventRightMouseUp)
	cgEventMouseMoved     = uint32(coregraphics.KCGEventMouseMoved)
	cgHIDEventTap         = uint32(coregraphics.KCGHIDEventTap)
)

// createMouseEvent creates a mouse event at the given position.
// mouseType is one of the cgEvent* mouse constants; mouseButton is 0 for left, 1 for right.
func createMouseEvent(source uintptr, mouseType uint32, position corefoundation.CGPoint, mouseButton uint32) (corefoundation.CFTypeRef, error) {
	ev := coregraphics.CGEventCreateMouseEvent(
		coregraphics.CGEventSourceRef(source),
		coregraphics.CGEventType(mouseType),
		position,
		coregraphics.CGMouseButton(mouseButton),
	)
	return cfTypeRef(uintptr(ev)), nil
}

// createKeyboardEvent creates a keyboard event. virtualKey is the macOS
// virtual key code (e.g. 36=Return, 48=Tab).
func createKeyboardEvent(source uintptr, virtualKey uint16, keyDown bool) (corefoundation.CFTypeRef, error) {
	ev := coregraphics.CGEventCreateKeyboardEvent(
		coregraphics.CGEventSourceRef(source),
		coregraphics.CGKeyCode(virtualKey),
		keyDown,
	)
	return cfTypeRef(uintptr(ev)), nil
}

// postEvent posts an event to the given HID event tap location.
func postEvent(tap uint32, event corefoundation.CFTypeRef) error {
	coregraphics.CGEventPost(coregraphics.CGEventTapLocation(tap), coregraphics.CGEventRef(event))
	return nil
}

// setEventFlags sets the modifier flags (shift, control, etc.) on an event.
func setEventFlags(event corefoundation.CFTypeRef, flags uint64) error {
	coregraphics.CGEventSetFlags(coregraphics.CGEventRef(event), coregraphics.CGEventFlags(flags))
	return nil
}

// setEventUnicodeString sets the Unicode string on a keyboard event,
// enabling arbitrary characters that don't have a direct keycode.
func setEventUnicodeString(event corefoundation.CFTypeRef, s string) error {
	if len(s) == 0 {
		return nil
	}
	runes := []rune(s)
	utf16 := make([]uint16, len(runes))
	for i, r := range runes {
		utf16[i] = uint16(r)
	}
	coregraphics.CGEventKeyboardSetUnicodeString(coregraphics.CGEventRef(event), uint(len(utf16)), &utf16[0])
	return nil
}
