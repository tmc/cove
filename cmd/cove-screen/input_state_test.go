package main

import "testing"

func TestMouseReleaseTransitions(t *testing.T) {
	for _, tt := range []struct {
		name  string
		input []uint32
		want  uint32
	}{
		{"no input", nil, 0},
		{"pointer motion", []uint32{0x8001}, 0},
		{"completed click", []uint32{2, 4}, 0},
		{"left held", []uint32{2}, 4},
		{"right held", []uint32{8}, 16},
		{"middle held", []uint32{32}, 64},
		{"left released while right held", []uint32{2, 8, 4}, 16},
		{"both held", []uint32{2, 8}, 20},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var state mouseButtonState
			for _, flags := range tt.input {
				state.applied(flags)
			}
			if got := state.releases(); got != tt.want {
				t.Fatalf("release events = %#x, want %#x", got, tt.want)
			}
			state.applied(state.releases())
			if state.releases() != 0 {
				t.Fatal("release is not idempotent")
			}
		})
	}
}
