package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/tmc/cove/proto/agentpb"
)

type fakeTerminalProcess struct {
	mu              sync.Mutex
	inR, inW        *io.PipeReader
	inWriter        *io.PipeWriter
	outR            *io.PipeReader
	outW            *io.PipeWriter
	inputClosed     atomic.Bool
	terminated      atomic.Bool
	terminateBefore atomic.Bool
	done            chan struct{}
	exitCode        int32
	waitErr         error
	writeErr        error
	resizes         [][2]uint32
	closed          atomic.Bool
	closeOnce       sync.Once
}

func newFakeTerminalProcess() *fakeTerminalProcess {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	return &fakeTerminalProcess{
		inR:      inR,
		inWriter: inW,
		outR:     outR,
		outW:     outW,
		done:     make(chan struct{}),
	}
}

func (f *fakeTerminalProcess) writeInput(p []byte) (int, error) {
	f.mu.Lock()
	werr := f.writeErr
	f.mu.Unlock()
	if werr != nil {
		return 0, werr
	}
	if f.inputClosed.Load() {
		return 0, os.ErrClosed
	}
	return f.inWriter.Write(p)
}

func (f *fakeTerminalProcess) closeInput() error {
	f.inputClosed.Store(true)
	return f.inWriter.Close()
}

func (f *fakeTerminalProcess) readOutput(p []byte) (int, error) {
	return f.outR.Read(p)
}

func (f *fakeTerminalProcess) closeOutput() error {
	return f.outR.Close()
}

func (f *fakeTerminalProcess) resize(rows, cols uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resizes = append(f.resizes, [2]uint32{rows, cols})
	return nil
}

func (f *fakeTerminalProcess) terminate() error {
	f.terminated.Store(true)
	select {
	case <-f.done:
	default:
		f.terminateBefore.Store(true)
		f.finish(137, nil)
	}
	return nil
}

func (f *fakeTerminalProcess) closeConsole() {
	_ = f.outW.Close()
}

func (f *fakeTerminalProcess) wait() (int32, error) {
	<-f.done
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exitCode, f.waitErr
}

func (f *fakeTerminalProcess) close() {
	f.closeOnce.Do(func() {
		f.closed.Store(true)
		_ = f.inWriter.Close()
		_ = f.inR.Close()
		_ = f.outW.Close()
		_ = f.outR.Close()
	})
}

func (f *fakeTerminalProcess) finish(code int32, err error) {
	f.mu.Lock()
	select {
	case <-f.done:
		f.mu.Unlock()
		return
	default:
		f.exitCode = code
		f.waitErr = err
		close(f.done)
	}
	f.mu.Unlock()
}

func TestRunTerminalSessionCloseStdinAndEOFDoNotTerminate(t *testing.T) {
	for _, tt := range []struct {
		name      string
		sendFrame bool
	}{
		{name: "CloseStdin frame", sendFrame: true},
		{name: "EOF half-close", sendFrame: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := newFakeTerminalProcess()
			go func() {
				got, _ := io.ReadAll(p.inR)
				_, _ = p.outW.Write(append([]byte("echo:"), got...))
				p.finish(5, nil)
			}()

			frames := []*pb.ExecAttachRequest{
				{Request: &pb.ExecAttachRequest_Stdin{Stdin: &pb.StdinChunk{Data: []byte("hello")}}},
			}
			if tt.sendFrame {
				frames = append(frames, &pb.ExecAttachRequest{Request: &pb.ExecAttachRequest_CloseStdin{CloseStdin: &pb.CloseStdinRequest{}}})
			}
			idx := 0
			receive := func() (*pb.ExecAttachRequest, error) {
				if idx >= len(frames) {
					return nil, io.EOF
				}
				f := frames[idx]
				idx++
				return f, nil
			}

			var out bytes.Buffer
			code, err := runTerminalSession(context.Background(), p, nil, func(b []byte) error {
				_, err := out.Write(b)
				return err
			}, receive)
			if err != nil {
				t.Fatalf("runTerminalSession: %v", err)
			}
			if code != 5 {
				t.Fatalf("exit code = %d, want 5", code)
			}
			if p.terminateBefore.Load() {
				t.Fatal("process was terminated before natural exit")
			}
			if out.String() != "echo:hello" {
				t.Fatalf("output = %q, want %q", out.String(), "echo:hello")
			}
		})
	}
}

func TestRunTerminalSessionCloseStdinAllowsSubsequentResize(t *testing.T) {
	p := newFakeTerminalProcess()
	go func() {
		_, _ = io.ReadAll(p.inR)
		time.Sleep(20 * time.Millisecond)
		p.finish(0, nil)
	}()

	frames := make(chan *pb.ExecAttachRequest, 2)
	frames <- &pb.ExecAttachRequest{Request: &pb.ExecAttachRequest_CloseStdin{CloseStdin: &pb.CloseStdinRequest{}}}
	frames <- &pb.ExecAttachRequest{Request: &pb.ExecAttachRequest_Resize{Resize: &pb.ResizeRequest{Rows: 40, Cols: 120}}}
	close(frames)

	code, err := runTerminalSession(context.Background(), p, nil, func([]byte) error { return nil }, func() (*pb.ExecAttachRequest, error) {
		f, ok := <-frames
		if !ok {
			return nil, io.EOF
		}
		return f, nil
	})
	if err != nil {
		t.Fatalf("runTerminalSession: %v", err)
	}
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if p.terminateBefore.Load() {
		t.Fatal("CloseStdin triggered terminate before process exited")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.resizes) != 1 || p.resizes[0] != [2]uint32{40, 120} {
		t.Fatalf("resizes = %v, want [[40 120]]", p.resizes)
	}
}

func TestRunTerminalSessionKillAndCancel(t *testing.T) {
	t.Run("signal 9 kills process", func(t *testing.T) {
		p := newFakeTerminalProcess()
		sent := false
		receive := func() (*pb.ExecAttachRequest, error) {
			if !sent {
				sent = true
				return &pb.ExecAttachRequest{Request: &pb.ExecAttachRequest_Signal{Signal: &pb.SignalRequest{Signal: 9}}}, nil
			}
			return nil, io.EOF
		}
		code, err := runTerminalSession(context.Background(), p, nil, func([]byte) error { return nil }, receive)
		if err != nil {
			t.Fatalf("runTerminalSession: %v", err)
		}
		if code != 137 {
			t.Fatalf("exit code = %d, want 137", code)
		}
		if !p.terminateBefore.Load() {
			t.Fatal("signal 9 did not terminate process")
		}
	})

	t.Run("context cancel kills process", func(t *testing.T) {
		p := newFakeTerminalProcess()
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(10 * time.Millisecond)
			cancel()
		}()
		_, err := runTerminalSession(ctx, p, nil, func([]byte) error { return nil }, func() (*pb.ExecAttachRequest, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if !p.terminateBefore.Load() {
			t.Fatal("cancel did not terminate process")
		}
	})
}

func TestRunTerminalSessionControlErrorsPropagate(t *testing.T) {
	tests := []struct {
		name  string
		frame *pb.ExecAttachRequest
		code  connect.Code
	}{
		{
			name:  "unsupported signal",
			frame: &pb.ExecAttachRequest{Request: &pb.ExecAttachRequest_Signal{Signal: &pb.SignalRequest{Signal: 15}}},
			code:  connect.CodeInvalidArgument,
		},
		{
			name:  "invalid resize",
			frame: &pb.ExecAttachRequest{Request: &pb.ExecAttachRequest_Resize{Resize: &pb.ResizeRequest{Rows: 0, Cols: 80}}},
			code:  connect.CodeInvalidArgument,
		},
		{
			name:  "unexpected control frame",
			frame: &pb.ExecAttachRequest{},
			code:  connect.CodeInvalidArgument,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newFakeTerminalProcess()
			sent := false
			receive := func() (*pb.ExecAttachRequest, error) {
				if !sent {
					sent = true
					return tt.frame, nil
				}
				return nil, io.EOF
			}
			_, err := runTerminalSession(context.Background(), p, nil, func([]byte) error { return nil }, receive)
			if connect.CodeOf(err) != tt.code {
				t.Fatalf("error = %v (code %v), want %v", err, connect.CodeOf(err), tt.code)
			}
		})
	}
}

func TestRunTerminalSessionInitialStdinErrorNotDropped(t *testing.T) {
	p := newFakeTerminalProcess()
	wantErr := errors.New("stdin write boom")
	p.writeErr = wantErr

	_, err := runTerminalSession(context.Background(), p, []byte("abc"), func([]byte) error { return nil }, nil)
	if !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want %v", err, wantErr)
	}
}

func TestRunTerminalSessionBlockedReceiveDoesNotDeadlock(t *testing.T) {
	p := newFakeTerminalProcess()
	unblock := make(chan struct{})
	receiveReturned := make(chan struct{})

	go func() {
		time.Sleep(10 * time.Millisecond)
		p.finish(0, nil)
	}()

	done := make(chan error, 1)
	go func() {
		code, err := runTerminalSession(context.Background(), p, nil, func([]byte) error { return nil }, func() (*pb.ExecAttachRequest, error) {
			<-unblock
			close(receiveReturned)
			return nil, io.EOF
		})
		if err == nil && code != 0 {
			err = errors.New("unexpected exit code")
		}
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runTerminalSession: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(unblock)
		t.Fatal("runTerminalSession deadlocked waiting on blocked receive()")
	}

	// Simulate the RPC handler returning and closing the stream, unblocking receive().
	close(unblock)
	select {
	case <-receiveReturned:
	case <-time.After(2 * time.Second):
		t.Fatal("receive goroutine did not exit after unblock")
	}
}
