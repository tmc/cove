package main

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"

	"connectrpc.com/connect"

	pb "github.com/tmc/cove/proto/agentpb"
)

type terminalProcess interface {
	writeInput([]byte) (int, error)
	closeInput() error
	readOutput([]byte) (int, error)
	closeOutput() error
	resize(rows, cols uint32) error
	terminate() error
	closeConsole()
	wait() (int32, error)
	close()
}

type terminalOutputReader struct {
	p terminalProcess
}

func (r terminalOutputReader) Read(p []byte) (int, error) {
	return r.p.readOutput(p)
}

func validateTerminalSize(rows, cols uint32) error {
	if rows == 0 || cols == 0 || rows > 32767 || cols > 32767 {
		return errors.New("terminal dimensions must be between 1 and 32767")
	}
	return nil
}

func runTerminalSession(ctx context.Context, p terminalProcess, initialStdin []byte, send func([]byte) error, receive func() (*pb.ExecAttachRequest, error)) (int32, error) {
	defer p.close()

	stopped := make(chan struct{})
	var stopOnce sync.Once
	stop := func() { stopOnce.Do(func() { close(stopped) }) }

	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-ctx.Done():
			_ = p.terminate()
			_ = p.closeInput()
			_ = p.closeOutput()
		case <-stopped:
		}
	}()
	defer func() {
		stop()
		<-watcherDone
	}()

	outputDone := make(chan error, 1)
	go func() {
		err := sendTerminalOutput(terminalOutputReader{p: p}, send)
		_ = p.closeOutput()
		if err != nil {
			_ = p.terminate()
		}
		outputDone <- err
	}()

	controlDone := make(chan error, 1)
	go func() {
		if len(initialStdin) != 0 {
			if _, err := p.writeInput(initialStdin); err != nil {
				controlDone <- err
				_ = p.terminate()
				_ = p.closeInput()
				return
			}
		}
		if receive == nil {
			controlDone <- nil
			return
		}
		err := receiveTerminalInput(p, receive, stopped)
		controlDone <- err
		if err != nil {
			_ = p.terminate()
			_ = p.closeInput()
		}
	}()

	code, waitErr := p.wait()
	stop()
	// Descendants must not keep the console alive after the foreground command exits.
	_ = p.terminate()
	_ = p.closeInput()
	p.closeConsole()

	outputErr := <-outputDone
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	if waitErr != nil {
		return -1, waitErr
	}
	if outputErr != nil {
		return -1, outputErr
	}
	if receive == nil {
		if err := <-controlDone; err != nil && !errors.Is(err, os.ErrClosed) {
			return -1, err
		}
		return code, nil
	}
	// If receive() is blocked waiting on client frames, do not deadlock waiting for it;
	// returning from the RPC handler unblocks the stream and the goroutine exits cleanly.
	select {
	case err := <-controlDone:
		if err != nil && !errors.Is(err, os.ErrClosed) {
			return -1, err
		}
	default:
	}
	return code, nil
}

func sendTerminalOutput(src io.Reader, send func([]byte) error) error {
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if err := send(append([]byte(nil), buf[:n]...)); err != nil {
				return err
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) {
				return nil
			}
			return err
		}
	}
}

func receiveTerminalInput(p terminalProcess, receive func() (*pb.ExecAttachRequest, error), stopped <-chan struct{}) error {
	for {
		frame, err := receive()
		select {
		case <-stopped:
			return nil
		default:
		}
		if errors.Is(err, io.EOF) {
			_ = p.closeInput()
			return nil
		}
		if err != nil {
			return err
		}
		switch req := frame.GetRequest().(type) {
		case *pb.ExecAttachRequest_Stdin:
			if _, err := p.writeInput(req.Stdin.GetData()); err != nil {
				return err
			}
		case *pb.ExecAttachRequest_Resize:
			if err := validateTerminalSize(req.Resize.GetRows(), req.Resize.GetCols()); err != nil {
				return connect.NewError(connect.CodeInvalidArgument, err)
			}
			if err := p.resize(req.Resize.GetRows(), req.Resize.GetCols()); err != nil {
				return err
			}
		case *pb.ExecAttachRequest_Signal:
			if req.Signal.GetSignal() != 9 {
				return connect.NewError(connect.CodeInvalidArgument, errors.New("unsupported terminal signal; send ctrl+c as input"))
			}
			_ = p.terminate()
			return nil
		case *pb.ExecAttachRequest_CloseStdin:
			_ = p.closeInput()
		default:
			return connect.NewError(connect.CodeInvalidArgument, errors.New("unexpected terminal control frame"))
		}
	}
}
