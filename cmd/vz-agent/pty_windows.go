package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

	"connectrpc.com/connect"

	pb "github.com/tmc/cove/proto/agentpb"
)

func (p *conPTY) writeInput(data []byte) (int, error) { return p.input.Write(data) }
func (p *conPTY) closeInput() error                  { return p.input.Close() }
func (p *conPTY) readOutput(data []byte) (int, error) { return p.output.Read(data) }
func (p *conPTY) closeOutput() error                 { return p.output.Close() }

func (s *agentServer) execStreamPTY(ctx context.Context, r *pb.ExecRequest, cmd *exec.Cmd, stream *connect.ServerStream[pb.ExecOutput]) error {
	code, err := s.runConPTY(ctx, r, cmd, func(data []byte) error {
		return stream.Send(&pb.ExecOutput{Stream: pb.ExecOutput_STDOUT, Data: data})
	}, nil)
	if err != nil {
		return terminalError(err)
	}
	return stream.Send(&pb.ExecOutput{ExitCode: &code})
}

func (s *agentServer) execAttachPTY(ctx context.Context, r *pb.ExecRequest, cmd *exec.Cmd, stream *connect.BidiStream[pb.ExecAttachRequest, pb.ExecAttachOutput]) error {
	code, err := s.runConPTY(ctx, r, cmd, func(data []byte) error {
		return stream.Send(&pb.ExecAttachOutput{Output: &pb.ExecAttachOutput_Stdout{Stdout: &pb.StdoutChunk{Data: data}}})
	}, stream.Receive)
	if err != nil {
		return terminalError(err)
	}
	return stream.Send(&pb.ExecAttachOutput{Output: &pb.ExecAttachOutput_ExitStatus{ExitStatus: &pb.ExitStatus{ExitCode: code}}})
}

func terminalError(err error) error {
	code := connect.CodeInternal
	switch {
	case errors.Is(err, errConPTYUnsupported):
		code = connect.CodeUnimplemented
	case errors.Is(err, context.Canceled):
		code = connect.CodeCanceled
	case errors.Is(err, context.DeadlineExceeded):
		code = connect.CodeDeadlineExceeded
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return err
	}
	return connect.NewError(code, err)
}

func runConPTY(ctx context.Context, r *pb.ExecRequest, cmd *exec.Cmd, send func([]byte) error, receive func() (*pb.ExecAttachRequest, error)) (int32, error) {
	return newAgentServer().runConPTY(ctx, r, cmd, send, receive)
}

func (s *agentServer) runConPTY(ctx context.Context, r *pb.ExecRequest, cmd *exec.Cmd, send func([]byte) error, receive func() (*pb.ExecAttachRequest, error)) (int32, error) {
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	var entry *activeExec
	id := r.GetExecId()
	if id != "" {
		entry = &activeExec{ttyFD: -1}
		s.mu.Lock()
		_, exists := s.execs[id]
		if !exists {
			s.execs[id] = entry
		}
		s.mu.Unlock()
		if exists {
			return -1, connect.NewError(connect.CodeAlreadyExists, errors.New("exec id already active"))
		}
		defer func() {
			s.mu.Lock()
			if s.execs[id] == entry {
				delete(s.execs, id)
			}
			s.mu.Unlock()
		}()
	}
	p, err := startConPTY(cmd, 24, 80)
	if err != nil {
		return -1, fmt.Errorf("start terminal: %w", err)
	}
	entry = &activeExec{pid: p.pid, tty: true, ttyFD: -1, resize: func(rows, cols uint32) error {
		if _, err := conPTYSize(rows, cols); err != nil {
			return connect.NewError(connect.CodeInvalidArgument, err)
		}
		return p.resize(rows, cols)
	}, signal: func(sig int32) error {
		if sig != 9 {
			return errors.New("unsupported terminal signal")
		}
		return p.terminate()
	}}
	if id != "" {
		s.mu.Lock()
		s.execs[id] = entry
		s.mu.Unlock()
	}
	return runTerminalSession(ctx, p, r.Stdin, send, receive)
}
