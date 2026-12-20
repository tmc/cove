package main

import (
	"reflect"
	"testing"
)

func TestDrainScreenInputOrder(t *testing.T) {
	commands := make(chan string, 4)
	want := []string{"kbd:162,1", "key:65", "kbd:162,0", "release"}
	for _, command := range want {
		commands <- command
	}
	var got []string
	apply := func(command string) { got = append(got, command) }
	drainScreenInput(commands, 2, apply)
	if len(got) != 2 || len(commands) != 2 {
		t.Fatalf("processed %d, remaining %d", len(got), len(commands))
	}
	drainScreenInput(commands, 32, apply)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	close(commands)
	drainScreenInput(commands, 32, apply)
	if len(got) != 4 {
		t.Fatal("closed channel produced input")
	}
}

func TestDrainScreenInputContinuousProducer(t *testing.T) {
	commands := make(chan string, 1)
	commands <- "key:65"
	count := 0
	drainScreenInput(commands, 32, func(command string) { count++; commands <- command })
	if count != 32 || len(commands) != 1 {
		t.Fatalf("processed %d, remaining %d", count, len(commands))
	}
}
