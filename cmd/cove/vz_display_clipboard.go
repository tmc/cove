package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

func (s *vzDisplayServer) pasteHostClipboard() error {
	if !s.allowClipboard {
		return fmt.Errorf("enable -clipboard to share clipboard with Windows")
	}
	if s.getHostClipboard == nil {
		return fmt.Errorf("host clipboard unavailable")
	}
	text, err := s.getHostClipboard()
	if err != nil {
		return fmt.Errorf("read host clipboard: %w", err)
	}
	if len(text) > vzMaxClipboard {
		return fmt.Errorf("clipboard exceeds %d bytes", vzMaxClipboard)
	}
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return fmt.Errorf("clipboard is not valid Windows Unicode text")
	}
	s.mu.Lock()
	if s.session == "" {
		s.mu.Unlock()
		return fmt.Errorf("no connected guest")
	}
	seq := s.clipboardSeq + 1
	if err := s.enqueueReliableLocked("paste:" + strconv.FormatUint(seq, 10)); err != nil {
		s.mu.Unlock()
		return err
	}
	s.clipboardText = text
	s.clipboardSeq = seq
	s.mu.Unlock()
	s.notifyControl()
	return nil
}

func (s *vzDisplayServer) copyGuestClipboard() error {
	if !s.allowClipboard || !s.allowGuestClipboardHost {
		return fmt.Errorf("enable -clipboard and -clipboard-guest-to-host to copy Windows text to Mac")
	}
	s.mu.Lock()
	if s.session == "" {
		s.mu.Unlock()
		return fmt.Errorf("no connected guest")
	}
	if err := s.enqueueReliableLocked("clipboard:copy"); err != nil {
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	s.notifyControl()
	return nil
}
