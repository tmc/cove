package main

import (
	"reflect"
	"testing"

	"github.com/tmc/apple/appkit"
)

func TestVZDisplayKeyboard(t *testing.T) {
	for _, tt := range []struct {
		name string
		run  func(*vzDisplayInput)
		want []string
	}{
		{"control select all", func(i *vzDisplayInput) {
			i.modifiers(59, appkit.NSEventModifierFlagControl)
			i.key(0, "a", true)
			i.key(0, "", false)
			i.modifiers(59, 0)
		}, []string{"kbd:162,1", "kbd:65,1", "kbd:65,0", "kbd:162,0"}},
		{"windows run", func(i *vzDisplayInput) {
			i.modifiers(55, appkit.NSEventModifierFlagCommand)
			i.key(15, "r", true)
			i.key(15, "", false)
			i.modifiers(55, 0)
		}, []string{"kbd:91,1", "kbd:82,1", "kbd:82,0", "kbd:91,0"}},
		{"alt tab", func(i *vzDisplayInput) {
			i.modifiers(58, appkit.NSEventModifierFlagOption)
			i.key(48, "", true)
			i.key(48, "", false)
			i.modifiers(58, 0)
		}, []string{"kbd:164,1", "kbd:9,1", "kbd:9,0", "kbd:164,0"}},
		{"repeat and focus loss", func(i *vzDisplayInput) {
			i.key(0, "a", true)
			i.key(0, "a", true)
			i.release()
			i.key(0, "", false)
		}, []string{"kbd:65,1", "kbd:65,1", "release"}},
		{"both shifts", func(i *vzDisplayInput) {
			i.modifiers(56, appkit.NSEventModifierFlagShift)
			i.modifiers(60, appkit.NSEventModifierFlagShift)
			i.modifiers(56, appkit.NSEventModifierFlagShift)
			i.modifiers(60, 0)
		}, []string{"kbd:160,1", "kbd:161,1", "kbd:160,0", "kbd:161,0"}},
		{"unmapped text", func(i *vzDisplayInput) {
			i.key(255, "こんにちは🙂", true)
			i.key(255, "", false)
		}, []string{"text:こんにちは🙂"}},
		{"international accented dead key", func(i *vzDisplayInput) {
			i.keyWithModifiers(14, "é", appkit.NSEventModifierFlagOption, true)
			i.keyWithModifiers(14, "", appkit.NSEventModifierFlagOption, false)
		}, []string{"text:é"}},
		{"german umlaut on physical key", func(i *vzDisplayInput) {
			i.keyWithModifiers(33, "ü", 0, true)
			i.keyWithModifiers(33, "", 0, false)
		}, []string{"text:ü"}},
		{"iso and jis physical keys", func(i *vzDisplayInput) {
			i.key(10, "", true)
			i.key(10, "", false)
			i.key(93, "", true)
			i.key(93, "", false)
			i.key(104, "", true)
			i.key(104, "", false)
		}, []string{"kbd:226,1", "kbd:226,0", "kbd:220,1", "kbd:220,0", "kbd:21,1", "kbd:21,0"}},
		{"ime composition and commit", func(i *vzDisplayInput) {
			i.setMarkedText("にほん")
			if !i.hasMarkedText() {
				t.Error("expected marked text during composition")
			}
			i.insertText("日本語")
			if i.hasMarkedText() {
				t.Error("marked text not cleared after commit")
			}
			i.insertText("한글")
			i.insertText("中文")
		}, []string{"text:日本語", "text:한글", "text:中文"}},
		{"shortcut ignores non-ascii text", func(i *vzDisplayInput) {
			i.modifiers(59, appkit.NSEventModifierFlagControl)
			i.keyWithModifiers(8, "ç", appkit.NSEventModifierFlagControl, true)
			i.keyWithModifiers(8, "", appkit.NSEventModifierFlagControl, false)
			i.modifiers(59, 0)
		}, []string{"kbd:162,1", "kbd:67,1", "kbd:67,0", "kbd:162,0"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newVZDisplayServer("tok")
			if err := s.ingestFrame("s", vzTestFrame(t, 8, 8)); err != nil {
				t.Fatal(err)
			}
			i := &vzDisplayInput{server: s}
			tt.run(i)
			if got := s.drainControl("s"); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("commands = %q, want %q", got, tt.want)
			}
			for code, down := range i.pressed {
				if down {
					t.Errorf("key %d remains held", code)
				}
			}
		})
	}
}
