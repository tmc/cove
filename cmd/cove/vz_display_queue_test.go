package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestVZDisplayCoalescesOnlyPointerMotion(t *testing.T) {
	s := newVZDisplayServer("tok")
	for i := 0; i < 1000; i++ {
		s.enqueueCommand(vzPointerCommand(i, i, vzPointerMove), true)
	}
	if q := s.queuedCommands(); len(q) != 1 || q[0] != vzPointerCommand(999, 999, vzPointerMove) {
		t.Fatalf("motion queue = %q", q)
	}
	s.enqueue(vzPointerCommand(999, 999, vzPointerLeftDown))
	s.enqueueCommand(vzPointerCommand(1000, 1000, vzPointerMove), false)
	s.enqueueCommand(vzPointerCommand(1001, 1001, vzPointerMove), false)
	s.enqueue(vzPointerCommand(1001, 1001, vzPointerLeftUp))
	s.enqueueCommand(vzPointerCommand(1002, 1002, vzPointerMove), true)
	s.enqueueCommand(vzPointerCommand(1003, 1003, vzPointerMove), true)
	want := []string{
		"pointer:999,999,1", "pointer:999,999,2", "pointer:1000,1000,1",
		"pointer:1001,1001,1", "pointer:1001,1001,4", "pointer:1003,1003,1",
	}
	if got := s.queuedCommands(); !reflect.DeepEqual(got, want) {
		t.Fatalf("queue = %q, want %q", got, want)
	}
}

func TestVZDisplayReliableQueuePreservesOrderAndSurvivesInputBurst(t *testing.T) {
	s := newVZDisplayServer("tok")
	if err := s.ingestFrame("s", vzTestFrame(t, 8, 8)); err != nil {
		t.Fatal(err)
	}

	// Preserve exact causal order across key transitions, paste, clipboard, and pointer motion.
	s.enqueue("kbd:162,1")
	s.enqueue("kbd:65,1")
	s.enqueue("kbd:65,0")
	s.enqueue("kbd:162,0")
	if err := s.enqueueReliable("paste:1"); err != nil {
		t.Fatal(err)
	}
	s.enqueue("kbd:13,1")
	s.enqueue("kbd:13,0")
	if err := s.enqueueReliable("file:get:id1:C:\\Cove\\a.txt"); err != nil {
		t.Fatal(err)
	}
	s.enqueueCommand("pointer:10,20,1", true)
	s.enqueueCommand("pointer:30,40,1", true)

	want := []string{
		"kbd:162,1", "kbd:65,1", "kbd:65,0", "kbd:162,0",
		"paste:1",
		"kbd:13,1", "kbd:13,0",
		"file:get:id1:C:\\Cove\\a.txt",
		"pointer:30,40,1",
	}
	if got := s.drainControl("s"); !reflect.DeepEqual(got, want) {
		t.Fatalf("ordered drain = %q, want %q", got, want)
	}

	// Input burst overflow must never evict reliable control/file/clipboard commands.
	if err := s.enqueueReliable("clip:aGVsbG8="); err != nil {
		t.Fatal(err)
	}
	if err := s.enqueueReliable("file:put:id2:C:\\Cove\\b.txt"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < vzDisplayQueueMax*3; i++ {
		s.enqueue(vzKeyCommand(i))
	}
	cmds := s.drainControl("s")
	foundClip, foundFile := false, false
	for _, c := range cmds {
		if c == "clip:aGVsbG8=" {
			foundClip = true
		}
		if c == "file:put:id2:C:\\Cove\\b.txt" {
			foundFile = true
		}
	}
	if !foundClip || !foundFile {
		t.Fatalf("input burst evicted reliable commands: %q", cmds)
	}
}

func TestVZDisplayReliableQueueOverflowRejectsExplicitly(t *testing.T) {
	s := newVZDisplayServer(testVZDisplayToken)
	s.allowClipboard = true
	s.session = "guest"
	s.getHostClipboard = func() (string, error) { return "hello", nil }

	for i := 0; i < vzDisplayReliableQueueMax; i++ {
		if err := s.enqueueReliable("file:get:id:C:\\Cove\\f.txt"); err != nil {
			t.Fatalf("enqueueReliable %d: %v", i, err)
		}
	}
	if err := s.enqueueReliable("file:get:overflow:C:\\Cove\\f.txt"); !errors.Is(err, errVZControlQueueFull) {
		t.Fatalf("overflow error = %v, want %v", err, errVZControlQueueFull)
	}

	// pasteHostClipboard must fail without mutating clipboard state.
	if err := s.pasteHostClipboard(); !errors.Is(err, errVZControlQueueFull) {
		t.Fatalf("pasteHostClipboard overflow = %v, want %v", err, errVZControlQueueFull)
	}
	if s.clipboardSeq != 0 || s.clipboardText != "" {
		t.Fatalf("failed paste mutated clipboard state: seq=%d text=%q", s.clipboardSeq, s.clipboardText)
	}

	// Loopback POST /clipboard must return 503 without mutating clipboard state.
	req := httptest.NewRequest(http.MethodPost, "/clipboard", strings.NewReader("new-clip"))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
	rr := httptest.NewRecorder()
	s.handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /clipboard overflow code = %d, want 503", rr.Code)
	}
	if s.clipboardSeq != 0 || s.clipboardText != "" {
		t.Fatalf("failed POST /clipboard mutated clipboard state: seq=%d text=%q", s.clipboardSeq, s.clipboardText)
	}
}

func (s *vzDisplayServer) queuedCommands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := vzDisplayServer{inputQueue: slices.Clone(s.inputQueue), reliableQueue: slices.Clone(s.reliableQueue), pendingMove: s.pendingMove}
	return q.takeCommandsLocked(q.queuedCountLocked())
}

func TestVZDisplayInlineControl(t *testing.T) {
	s := newVZDisplayServer("tok")
	if err := s.ingestFrame("s", vzTestFrame(t, 8, 8)); err != nil {
		t.Fatal(err)
	}
	s.enqueue("key:1")
	if err := s.enqueueReliable("paste:2"); err != nil {
		t.Fatal(err)
	}
	s.enqueue("key:3")
	if got := s.takeControl("s", 1); !slices.Equal(got, []string{"key:1"}) {
		t.Fatalf("inline = %q", got)
	}
	if got := s.drainControl("s"); !slices.Equal(got, []string{"paste:2", "key:3"}) {
		t.Fatalf("remaining = %q", got)
	}
}

func TestVZDisplayClipboardBatchLimit(t *testing.T) {
	s := newVZDisplayServer("tok")
	command := "clip:" + strings.Repeat("A", (vzMaxClipboard+2)/3*4)
	if err := s.enqueueReliable(command); err != nil {
		t.Fatal(err)
	}
	if err := s.enqueueReliable(command); !errors.Is(err, errVZControlQueueFull) {
		t.Fatalf("second large clipboard item: %v", err)
	}
}
