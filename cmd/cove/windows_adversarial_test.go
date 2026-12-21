package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rsc.io/script"
	"rsc.io/script/scripttest"
)

func TestScript(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "cove")
	buildCmd := exec.Command("go", "build", "-o", bin, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build cove binary for script tests: %v\n%s", err, out)
	}

	sign := exec.Command("codesign", "-s", "-", "-f", "--entitlements", "vz.entitlements", bin)
	if out, err := sign.CombinedOutput(); err != nil {
		t.Fatalf("sign cove for script tests: %v\n%s", err, out)
	}

	cmds := script.DefaultCmds()
	cmds["cove"] = script.Program(bin, nil, 15*time.Second)
	cmds["cove-any-exit"] = script.Command(script.CmdUsage{
		Summary: "run cove and ignore non-zero exit status",
		Args:    "[args...]",
	}, func(s *script.State, args ...string) (script.WaitFunc, error) {
		return func(s *script.State) (string, string, error) {
			ctx, cancel := context.WithTimeout(s.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, args...)
			cmd.Dir = s.Getwd()
			cmd.Env = s.Environ()
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			if err != nil {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					return stdout.String(), stderr.String(), err
				}
			}
			return stdout.String(), stderr.String(), nil
		}, nil
	})
	cmds["cove-exit"] = script.Command(script.CmdUsage{
		Summary: "run cove and assert an exact exit code",
		Args:    "<want-code> [args...]",
	}, func(s *script.State, args ...string) (script.WaitFunc, error) {
		if len(args) < 1 {
			return nil, fmt.Errorf("usage: cove-exit <want-code> [args...]")
		}
		wantCode, err := strconv.Atoi(args[0])
		if err != nil {
			return nil, fmt.Errorf("invalid exit code %q: %w", args[0], err)
		}
		cmdArgs := args[1:]
		return func(s *script.State) (string, string, error) {
			ctx, cancel := context.WithTimeout(s.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, cmdArgs...)
			cmd.Dir = s.Getwd()
			cmd.Env = s.Environ()
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			gotCode := 0
			if err != nil {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					return stdout.String(), stderr.String(), err
				}
				gotCode = exitErr.ExitCode()
			}
			if gotCode != wantCode {
				return stdout.String(), stderr.String(), fmt.Errorf("exit code = %d, want %d", gotCode, wantCode)
			}
			return stdout.String(), stderr.String(), nil
		}, nil
	})
	cmds["check-doctor-json"] = script.Command(script.CmdUsage{
		Summary: "validate doctor JSON report from last stdout",
		Args:    "<required-check>...",
	}, func(s *script.State, args ...string) (script.WaitFunc, error) {
		return func(s *script.State) (string, string, error) {
			raw := strings.TrimSpace(s.Stdout())
			if raw == "" {
				return "", "", fmt.Errorf("empty stdout")
			}
			var report struct {
				OK     *bool  `json:"ok"`
				Status string `json:"status"`
				Checks []struct {
					Name   string `json:"name"`
					Status string `json:"status"`
				} `json:"checks"`
			}
			if err := json.Unmarshal([]byte(raw), &report); err != nil {
				return "", "", fmt.Errorf("invalid doctor JSON: %w\nraw:\n%s", err, raw)
			}
			if report.OK == nil {
				return "", "", fmt.Errorf("doctor JSON missing ok field")
			}
			if report.Status == "" {
				return "", "", fmt.Errorf("doctor JSON missing status field")
			}
			seen := make(map[string]bool, len(report.Checks))
			for _, c := range report.Checks {
				if c.Name != "" {
					seen[c.Name] = true
				}
			}
			for _, want := range args {
				if !seen[want] {
					return "", "", fmt.Errorf("doctor JSON missing check %q (have %v)", want, seen)
				}
			}
			return "", "", nil
		}, nil
	})

	engine := &script.Engine{
		Cmds:  cmds,
		Conds: script.DefaultConds(),
	}
	scripttest.Test(t, context.Background(), engine, nil, "testdata/script/windows_*.txt")
}

func TestWindowsAdversarialFileTransferConcurrency(t *testing.T) {
	t.Run("timeout cancel and duplicate POST race", func(t *testing.T) {
		s := newVZDisplayServer(testVZDisplayToken)
		defer s.close()
		stagingDir := t.TempDir()
		s.stagingDir = stagingDir
		s.session = "sess-1"
		s.maxConcurrentTransfers = 16

		const workers = 10
		payload := bytes.Repeat([]byte("A"), 4096)
		sum := sha256.Sum256(payload)
		sumHex := hex.EncodeToString(sum[:])

		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
				defer cancel()
				req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/file/pull?path=C:\\Cove\\files\\f%d.bin", idx), nil).WithContext(ctx)
				req.RemoteAddr = "127.0.0.1:12345"
				req.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
				rr := httptest.NewRecorder()
				s.handler().ServeHTTP(rr, req)
			}(i)
		}

		// Race duplicate guest POSTs against active and cancelling pull transfers.
		var postWG sync.WaitGroup
		var okCount, conflictCount atomic.Int64
		deadline := time.Now().Add(80 * time.Millisecond)
		for time.Now().Before(deadline) {
			s.transfersMu.Lock()
			ids := make([]string, 0, len(s.transfers))
			for id := range s.transfers {
				ids = append(ids, id)
			}
			s.transfersMu.Unlock()

			for _, id := range ids {
				for dup := 0; dup < 3; dup++ {
					postWG.Add(1)
					go func(tid string) {
						defer postWG.Done()
						req := httptest.NewRequest(http.MethodPost, "/file/data?id="+tid, bytes.NewReader(payload))
						req.RemoteAddr = "192.168.64.2:22222"
						req.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
						req.Header.Set("X-Session", "sess-1")
						req.Header.Set("X-File-SHA256", sumHex)
						rr := httptest.NewRecorder()
						s.handler().ServeHTTP(rr, req)
						switch rr.Code {
						case http.StatusOK:
							okCount.Add(1)
						case http.StatusConflict:
							conflictCount.Add(1)
						}
					}(id)
				}
			}
			time.Sleep(2 * time.Millisecond)
		}

		wg.Wait()
		postWG.Wait()

		s.transfersMu.Lock()
		staged := s.stagedBytes
		active := s.activeTransfers
		remaining := len(s.transfers)
		s.transfersMu.Unlock()

		if staged != 0 || active != 0 || remaining != 0 {
			t.Fatalf("post-race state leaked: stagedBytes=%d activeTransfers=%d remaining=%d", staged, active, remaining)
		}
		entries, err := os.ReadDir(stagingDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("leaked %d staging files after concurrent timeout/duplicate POST", len(entries))
		}
		t.Logf("duplicate POST race: ok=%d conflict=%d", okCount.Load(), conflictCount.Load())
	})

	t.Run("aggregate staging cap under concurrent pushes", func(t *testing.T) {
		s := newVZDisplayServer(testVZDisplayToken)
		defer s.close()
		stagingDir := t.TempDir()
		s.stagingDir = stagingDir
		s.session = "sess-cap"
		s.maxConcurrentTransfers = 16
		s.maxStagingBytes = 4096

		payload := bytes.Repeat([]byte("B"), 2048)
		var wg sync.WaitGroup
		var capHits atomic.Int64

		for i := 0; i < 12; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
				defer cancel()
				req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/file/push?path=C:\\Cove\\files\\cap%d.bin", idx), bytes.NewReader(payload)).WithContext(ctx)
				req.RemoteAddr = "127.0.0.1:12345"
				req.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
				rr := httptest.NewRecorder()
				s.handler().ServeHTTP(rr, req)
				if rr.Code == http.StatusInsufficientStorage {
					capHits.Add(1)
				}
			}(i)
		}
		wg.Wait()

		if capHits.Load() == 0 {
			t.Fatalf("expected at least one 507 Insufficient Storage under 4096B aggregate cap")
		}
		s.transfersMu.Lock()
		staged := s.stagedBytes
		active := s.activeTransfers
		remaining := len(s.transfers)
		s.transfersMu.Unlock()
		if staged != 0 || active != 0 || remaining != 0 {
			t.Fatalf("post-cap state leaked: stagedBytes=%d activeTransfers=%d remaining=%d", staged, active, remaining)
		}
		entries, err := os.ReadDir(stagingDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("leaked %d staging files after aggregate cap enforcement", len(entries))
		}
	})
}

func TestWindowsAdversarialInputQueueFlood(t *testing.T) {
	s := newVZDisplayServer(testVZDisplayToken)
	defer s.close()
	s.session = "sess-flood"
	s.frameTime = time.Now()
	s.controlTime = time.Now()

	wantReliable := make(map[string]bool)
	for i := 0; i < 16; i++ {
		fCmd := fmt.Sprintf("file:get:id-%d:C:\\Cove\\file-%d.bin", i, i)
		cCmd := fmt.Sprintf("clip:payload-%d", i)
		wantReliable[fCmd] = true
		wantReliable[cCmd] = true
	}

	var stopFlood atomic.Bool
	var floodWG sync.WaitGroup
	for g := 0; g < 6; g++ {
		floodWG.Add(1)
		go func(worker int) {
			defer floodWG.Done()
			i := 0
			for !stopFlood.Load() {
				req := httptest.NewRequest(http.MethodPost, "/input", strings.NewReader(fmt.Sprintf("pointer:%d,%d,1\nkbd:%d,1\nkbd:%d,0\n", i%1000, worker, 65+(i%26), 65+(i%26))))
				req.RemoteAddr = "127.0.0.1:12345"
				req.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
				rr := httptest.NewRecorder()
				s.handler().ServeHTTP(rr, req)
				i++
			}
		}(g)
	}

	// Enqueue all reliable file & clipboard RPCs during the input flood.
	for cmd := range wantReliable {
		if err := s.enqueueReliable(cmd); err != nil {
			stopFlood.Store(true)
			floodWG.Wait()
			t.Fatalf("enqueueReliable(%q): %v", cmd, err)
		}
	}

	// Let the flood run past multiple queue overflows before draining.
	time.Sleep(30 * time.Millisecond)
	stopFlood.Store(true)
	floodWG.Wait()

	req := httptest.NewRequest(http.MethodGet, "/control", nil)
	req.RemoteAddr = "192.168.64.2:23456"
	req.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
	req.Header.Set("X-Session", "sess-flood")
	rr := httptest.NewRecorder()
	s.handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /control status = %d, want 200", rr.Code)
	}

	var got []string
	if err := json.NewDecoder(rr.Body).Decode(&got); err != nil {
		t.Fatalf("decode control commands: %v", err)
	}
	seen := make(map[string]bool, len(got))
	for _, c := range got {
		seen[c] = true
	}
	for want := range wantReliable {
		if !seen[want] {
			t.Fatalf("input flood evicted reliable RPC %q", want)
		}
	}
}

func TestWindowsAdversarialPeerBodyAndSessionSecurity(t *testing.T) {
	t.Run("non-subnet peer rejection and loopback management isolation", func(t *testing.T) {
		s := newVZDisplayServer(testVZDisplayToken)
		defer s.close()
		s.session = "sess-peer"
		s.frameTime = time.Now()

		for _, tt := range []struct {
			name string
			addr string
			want int
		}{
			{"wan ipv4", "8.8.8.8:44321", http.StatusForbidden},
			{"lan ipv4", "192.168.1.50:12345", http.StatusForbidden},
			{"rfc1918 10/8", "10.0.0.42:12345", http.StatusForbidden},
			{"wan ipv6", "[2001:db8::1]:12345", http.StatusForbidden},
			{"empty peer", "", http.StatusForbidden},
			{"malformed peer", "not-an-ip", http.StatusForbidden},
			{"vz nat guest", "192.168.64.2:54321", http.StatusOK},
			{"loopback ipv4", "127.0.0.1:54321", http.StatusOK},
			{"loopback ipv6", "[::1]:54321", http.StatusOK},
		} {
			t.Run(tt.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/control", nil)
				req.RemoteAddr = tt.addr
				req.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
				req.Header.Set("X-Session", "sess-peer")
				rr := httptest.NewRecorder()
				s.handler().ServeHTTP(rr, req)
				if rr.Code != tt.want {
					t.Fatalf("peer %q status = %d, want %d", tt.addr, rr.Code, tt.want)
				}
			})
		}

		// Guest NAT peer must never access loopback-only management endpoints.
		for _, ep := range []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/status"},
			{http.MethodGet, "/frame"},
			{http.MethodPost, "/input"},
			{http.MethodPost, "/file/push?path=C:\\Cove\\files\\x.txt"},
			{http.MethodGet, "/file/pull?path=C:\\Cove\\files\\x.txt"},
		} {
			req := httptest.NewRequest(ep.method, ep.path, strings.NewReader("kbd:65,1"))
			req.RemoteAddr = "192.168.64.2:54321"
			req.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
			rr := httptest.NewRecorder()
			s.handler().ServeHTTP(rr, req)
			if rr.Code != http.StatusForbidden {
				t.Fatalf("guest NAT %s %s status = %d, want 403", ep.method, ep.path, rr.Code)
			}
		}
	})

	t.Run("body size limit enforcement", func(t *testing.T) {
		s := newVZDisplayServer(testVZDisplayToken)
		defer s.close()
		s.allowClipboard = true
		s.stagingDir = t.TempDir()
		s.session = "sess-body"

		// /input > 1024 bytes -> 400
		reqInput := httptest.NewRequest(http.MethodPost, "/input", strings.NewReader(strings.Repeat("a", 1025)))
		reqInput.RemoteAddr = "127.0.0.1:12345"
		reqInput.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		rrInput := httptest.NewRecorder()
		s.handler().ServeHTTP(rrInput, reqInput)
		if rrInput.Code != http.StatusBadRequest {
			t.Fatalf("oversized /input status = %d, want 400", rrInput.Code)
		}

		// /clipboard > vzMaxClipboard -> 413
		reqClip := httptest.NewRequest(http.MethodPost, "/clipboard", strings.NewReader(strings.Repeat("c", vzMaxClipboard+1)))
		reqClip.RemoteAddr = "127.0.0.1:12345"
		reqClip.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		rrClip := httptest.NewRecorder()
		s.handler().ServeHTTP(rrClip, reqClip)
		if rrClip.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized /clipboard status = %d, want 413", rrClip.Code)
		}

		// / frame > vzDisplayMaxFrame -> 400
		reqFrame := httptest.NewRequest(http.MethodPost, "/", io.LimitReader(zeroReader{}, vzDisplayMaxFrame+1))
		reqFrame.RemoteAddr = "192.168.64.2:12345"
		reqFrame.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		reqFrame.Header.Set("X-Session", "sess-body")
		rrFrame := httptest.NewRecorder()
		s.handler().ServeHTTP(rrFrame, reqFrame)
		if rrFrame.Code != http.StatusBadRequest {
			t.Fatalf("oversized frame status = %d, want 400", rrFrame.Code)
		}

		// /file/push with ContentLength > vzMaxFileTransfer -> 413
		reqPush := httptest.NewRequest(http.MethodPost, "/file/push?path=C:\\Cove\\files\\big.bin", strings.NewReader("x"))
		reqPush.ContentLength = vzMaxFileTransfer + 1
		reqPush.RemoteAddr = "127.0.0.1:12345"
		reqPush.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		rrPush := httptest.NewRecorder()
		s.handler().ServeHTTP(rrPush, reqPush)
		if rrPush.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized /file/push status = %d, want 413", rrPush.Code)
		}

		// /file/data pull upload with ContentLength > vzMaxFileTransfer -> 413
		s.transfersMu.Lock()
		s.transfers["pull-big"] = &vzFileTransfer{
			id:      "pull-big",
			mode:    "pull",
			session: "sess-body",
			state:   vzTransferPending,
			done:    make(chan error, 1),
		}
		s.transfersMu.Unlock()
		reqData := httptest.NewRequest(http.MethodPost, "/file/data?id=pull-big", strings.NewReader("x"))
		reqData.ContentLength = vzMaxFileTransfer + 1
		reqData.RemoteAddr = "192.168.64.2:12345"
		reqData.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		reqData.Header.Set("X-Session", "sess-body")
		rrData := httptest.NewRecorder()
		s.handler().ServeHTTP(rrData, reqData)
		if rrData.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized /file/data status = %d, want 413", rrData.Code)
		}
	})

	t.Run("session hijack protection", func(t *testing.T) {
		s := newVZDisplayServer(testVZDisplayToken)
		defer s.close()
		s.stagingDir = t.TempDir()
		s.session = "legit-session"
		s.frameTime = time.Now()
		s.controlTime = time.Now()

		// Hijacker polling /control while legit session is fresh -> 403.
		reqCtrl := httptest.NewRequest(http.MethodGet, "/control", nil)
		reqCtrl.RemoteAddr = "192.168.64.2:12345"
		reqCtrl.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		reqCtrl.Header.Set("X-Session", "attacker-session")
		rrCtrl := httptest.NewRecorder()
		s.handler().ServeHTTP(rrCtrl, reqCtrl)
		if rrCtrl.Code != http.StatusForbidden {
			t.Fatalf("hijacked /control status = %d, want 403", rrCtrl.Code)
		}

		// Missing X-Session on /control -> 400.
		reqNoSess := httptest.NewRequest(http.MethodGet, "/control", nil)
		reqNoSess.RemoteAddr = "192.168.64.2:12345"
		reqNoSess.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		rrNoSess := httptest.NewRecorder()
		s.handler().ServeHTTP(rrNoSess, reqNoSess)
		if rrNoSess.Code != http.StatusBadRequest {
			t.Fatalf("missing session /control status = %d, want 400", rrNoSess.Code)
		}

		// Seed a pending push transfer and a pending pull transfer owned by legit-session.
		tmpPath := filepath.Join(s.stagingDir, "cove-file-push-legit")
		payload := []byte("secret-payload")
		if err := os.WriteFile(tmpPath, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(payload)
		sumHex := hex.EncodeToString(sum[:])

		pushT := &vzFileTransfer{
			id:       "push-1",
			mode:     "push",
			session:  "legit-session",
			state:    vzTransferPending,
			tempPath: tmpPath,
			size:     int64(len(payload)),
			sha256:   sumHex,
			done:     make(chan error, 1),
		}
		pullT := &vzFileTransfer{
			id:      "pull-1",
			mode:    "pull",
			session: "legit-session",
			state:   vzTransferPending,
			done:    make(chan error, 1),
		}
		s.transfersMu.Lock()
		s.transfers[pushT.id] = pushT
		s.transfers[pullT.id] = pullT
		s.transfersMu.Unlock()
		defer s.closeTransfer(pushT)
		defer s.closeTransfer(pullT)

		// Attacker attempting GET /file/data on push transfer -> 403.
		reqHijackGet := httptest.NewRequest(http.MethodGet, "/file/data?id=push-1", nil)
		reqHijackGet.RemoteAddr = "192.168.64.2:12345"
		reqHijackGet.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		reqHijackGet.Header.Set("X-Session", "attacker-session")
		rrHijackGet := httptest.NewRecorder()
		s.handler().ServeHTTP(rrHijackGet, reqHijackGet)
		if rrHijackGet.Code != http.StatusForbidden {
			t.Fatalf("hijacked GET /file/data status = %d, want 403", rrHijackGet.Code)
		}

		// Attacker attempting POST /file/data on pull transfer -> 403.
		reqHijackPost := httptest.NewRequest(http.MethodPost, "/file/data?id=pull-1", bytes.NewReader(payload))
		reqHijackPost.RemoteAddr = "192.168.64.2:12345"
		reqHijackPost.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		reqHijackPost.Header.Set("X-Session", "attacker-session")
		reqHijackPost.Header.Set("X-File-SHA256", sumHex)
		rrHijackPost := httptest.NewRecorder()
		s.handler().ServeHTTP(rrHijackPost, reqHijackPost)
		if rrHijackPost.Code != http.StatusForbidden {
			t.Fatalf("hijacked POST /file/data status = %d, want 403", rrHijackPost.Code)
		}

		// Attacker attempting POST /file/status on push transfer -> 403.
		reqHijackStatus := httptest.NewRequest(http.MethodPost, "/file/status?id=push-1&status=ok&sha256="+sumHex, nil)
		reqHijackStatus.RemoteAddr = "192.168.64.2:12345"
		reqHijackStatus.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		reqHijackStatus.Header.Set("X-Session", "attacker-session")
		rrHijackStatus := httptest.NewRecorder()
		s.handler().ServeHTTP(rrHijackStatus, reqHijackStatus)
		if rrHijackStatus.Code != http.StatusForbidden {
			t.Fatalf("hijacked POST /file/status status = %d, want 403", rrHijackStatus.Code)
		}

		// Legitimate session can still download and complete the push transfer.
		reqLegitGet := httptest.NewRequest(http.MethodGet, "/file/data?id=push-1", nil)
		reqLegitGet.RemoteAddr = "192.168.64.2:12345"
		reqLegitGet.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		reqLegitGet.Header.Set("X-Session", "legit-session")
		rrLegitGet := httptest.NewRecorder()
		s.handler().ServeHTTP(rrLegitGet, reqLegitGet)
		if rrLegitGet.Code != http.StatusOK || !bytes.Equal(rrLegitGet.Body.Bytes(), payload) {
			t.Fatalf("legit GET /file/data code=%d body=%q", rrLegitGet.Code, rrLegitGet.Body.String())
		}
	})
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
