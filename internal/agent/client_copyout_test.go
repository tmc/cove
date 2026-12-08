package agent

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	pb "github.com/tmc/cove/proto/agentpb"
	"github.com/tmc/cove/proto/agentpbconnect"
)

// hostileCopyOutHandler plays a guest agent that sends whatever
// CopyOut stream the test asks for.
type hostileCopyOutHandler struct {
	agentpbconnect.UnimplementedAgentHandler
	chunks  []*pb.CopyOutChunk
	forever bool // after chunks, send data until the client goes away
}

func (h *hostileCopyOutHandler) CopyOut(ctx context.Context, _ *connect.Request[pb.CopyOutRequest], stream *connect.ServerStream[pb.CopyOutChunk]) error {
	for _, c := range h.chunks {
		if err := stream.Send(c); err != nil {
			return err
		}
	}
	data := make([]byte, 32<<10)
	for h.forever {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := stream.Send(dataChunk(data)); err != nil {
			return err
		}
	}
	return nil
}

func initChunk(mode uint32, size uint64) *pb.CopyOutChunk {
	return &pb.CopyOutChunk{Content: &pb.CopyOutChunk_Init{Init: &pb.CopyOutInit{Mode: mode, TotalSize: size}}}
}

func dataChunk(data []byte) *pb.CopyOutChunk {
	return &pb.CopyOutChunk{Content: &pb.CopyOutChunk_Data{Data: data}}
}

const specialModeBits = os.ModeSetuid | os.ModeSetgid | os.ModeSticky

func TestCopyFromGuestHostileMode(t *testing.T) {
	tests := []struct {
		name string
		mode uint32 // as sent by the guest
		want os.FileMode
	}{
		{"regular", 0o644, 0o644},
		{"executable", 0o755, 0o755},
		{"owner only", 0o600, 0o600},
		{"world writable", 0o777, 0o755},
		{"group writable", 0o664, 0o644},
		{"zero", 0, 0o644},
		{"write only by others", 0o022, 0o644},
		{"raw setuid", 0o4755, 0o755},
		{"raw setgid", 0o2755, 0o755},
		{"raw sticky", 0o1777, 0o755},
		{"raw all bits", 0o7777, 0o755},
		{"go setuid", uint32(os.ModeSetuid | 0o755), 0o755},
		{"go setgid sticky", uint32(os.ModeSetgid | os.ModeSticky | 0o777), 0o755},
		{"go directory", uint32(os.ModeDir | 0o700), 0o700},
		{"go symlink", uint32(os.ModeSymlink | 0o777), 0o755},
		{"go device", uint32(os.ModeDevice | os.ModeCharDevice | 0o666), 0o644},
		{"all ones", ^uint32(0), 0o755},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte("#!/bin/sh\n")
			client := newTestAgentClient(t, &hostileCopyOutHandler{chunks: []*pb.CopyOutChunk{
				initChunk(tt.mode, uint64(len(body))),
				dataChunk(body),
			}})
			defer client.Close()

			dest := filepath.Join(t.TempDir(), "out")
			if err := client.CopyFromGuest(context.Background(), "/guest/file", dest); err != nil {
				t.Fatalf("CopyFromGuest: %v", err)
			}
			fi, err := os.Stat(dest)
			if err != nil {
				t.Fatal(err)
			}
			if got := fi.Mode(); got&specialModeBits != 0 || got.Perm() != tt.want || !got.IsRegular() {
				t.Errorf("mode = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCopyFromGuestRejectsHostileStream(t *testing.T) {
	t.Setenv(copyFromGuestLimitEnv, "4096")
	big := make([]byte, 4096)
	tests := []struct {
		name    string
		handler *hostileCopyOutHandler
		wantErr string
	}{
		{
			name:    "declared size over limit",
			handler: &hostileCopyOutHandler{chunks: []*pb.CopyOutChunk{initChunk(0o644, 4097)}},
			wantErr: "copy limit",
		},
		{
			name:    "declared size max uint64",
			handler: &hostileCopyOutHandler{chunks: []*pb.CopyOutChunk{initChunk(0o644, ^uint64(0))}},
			wantErr: "copy limit",
		},
		{
			name:    "more data than declared",
			handler: &hostileCopyOutHandler{chunks: []*pb.CopyOutChunk{initChunk(0o644, 3), dataChunk([]byte("abcd"))}},
			wantErr: "more than its declared 3 bytes",
		},
		{
			name:    "endless stream",
			handler: &hostileCopyOutHandler{chunks: []*pb.CopyOutChunk{initChunk(0o644, 4096)}, forever: true},
			wantErr: "more than its declared 4096 bytes",
		},
		{
			name:    "data after limit-sized chunk",
			handler: &hostileCopyOutHandler{chunks: []*pb.CopyOutChunk{initChunk(0o644, 4096), dataChunk(big), dataChunk([]byte("x"))}},
			wantErr: "more than its declared",
		},
		{
			name:    "second init",
			handler: &hostileCopyOutHandler{chunks: []*pb.CopyOutChunk{initChunk(0o644, 10), initChunk(0o4777, 10)}},
			wantErr: "unexpected second init",
		},
		{
			name:    "data before init",
			handler: &hostileCopyOutHandler{chunks: []*pb.CopyOutChunk{dataChunk([]byte("x"))}},
			wantErr: "expected init message",
		},
		{
			name:    "empty stream",
			handler: &hostileCopyOutHandler{},
			wantErr: "expected init message",
		},
		{
			name:    "empty chunk",
			handler: &hostileCopyOutHandler{chunks: []*pb.CopyOutChunk{{}}},
			wantErr: "expected init message",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newTestAgentClient(t, tt.handler)
			defer client.Close()

			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := client.CopyFromGuest(ctx, "/guest/file", filepath.Join(dir, "out"))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("CopyFromGuest error = %v, want %q", err, tt.wantErr)
			}
			assertEmptyDir(t, dir)
		})
	}
}

func TestCopyFromGuestShortStream(t *testing.T) {
	// A file that shrinks while the guest reads it sends less than it
	// declared. That is not a host safety problem, so the copy succeeds.
	client := newTestAgentClient(t, &hostileCopyOutHandler{chunks: []*pb.CopyOutChunk{
		initChunk(0o644, 100),
		dataChunk([]byte("short")),
	}})
	defer client.Close()

	dest := filepath.Join(t.TempDir(), "out")
	if err := client.CopyFromGuest(context.Background(), "/guest/file", dest); err != nil {
		t.Fatalf("CopyFromGuest: %v", err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "short" {
		t.Errorf("data = %q, want %q", data, "short")
	}
}

func TestCopyFromGuestLimitConfig(t *testing.T) {
	tests := []struct {
		env  string
		want int64
	}{
		{"", defaultCopyFromGuestLimit},
		{"1024", 1024},
		{"0", defaultCopyFromGuestLimit},
		{"-1", defaultCopyFromGuestLimit},
		{"junk", defaultCopyFromGuestLimit},
	}
	for _, tt := range tests {
		t.Setenv(copyFromGuestLimitEnv, tt.env)
		if got := copyFromGuestLimit(); got != tt.want {
			t.Errorf("copyFromGuestLimit() with %q = %d, want %d", tt.env, got, tt.want)
		}
	}
}

func TestAgentClientReadMaxBytes(t *testing.T) {
	if testing.Short() {
		t.Skip("allocates a 256 MiB message")
	}
	client := newTestAgentClient(t, &bigReadFileHandler{size: maxAgentMessageBytes + 1})
	defer client.Close()

	_, err := client.ReadFile(context.Background(), "/guest/file")
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("ReadFile error = %v, want resource exhausted", err)
	}
}

type bigReadFileHandler struct {
	agentpbconnect.UnimplementedAgentHandler
	size int
}

func (h *bigReadFileHandler) ReadFile(context.Context, *connect.Request[pb.ReadFileRequest]) (*connect.Response[pb.ReadFileResponse], error) {
	return connect.NewResponse(&pb.ReadFileResponse{Data: make([]byte, h.size)}), nil
}

func assertEmptyDir(t testing.TB, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("left behind %s after failed copy", e.Name())
	}
}

// rawCopyOutHandler serves CopyOut with a raw gRPC response body, so the
// fuzzer can send truncated and malformed frames that a connect handler
// cannot produce.
type rawCopyOutHandler struct {
	mu   sync.Mutex
	body []byte
}

func (h *rawCopyOutHandler) set(body []byte) {
	h.mu.Lock()
	h.body = body
	h.mu.Unlock()
}

func (h *rawCopyOutHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	io.Copy(io.Discard, r.Body)
	h.mu.Lock()
	body := h.body
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/grpc")
	w.Header().Set("Trailer", "Grpc-Status")
	w.WriteHeader(http.StatusOK)
	w.Write(body)
	w.Header().Set("Grpc-Status", "0")
}

// grpcFrames encodes msgs as uncompressed gRPC length-prefixed frames.
func grpcFrames(tb testing.TB, msgs ...*pb.CopyOutChunk) []byte {
	var out []byte
	for _, m := range msgs {
		b, err := proto.Marshal(m)
		if err != nil {
			tb.Fatal(err)
		}
		out = append(out, 0)
		out = binary.BigEndian.AppendUint32(out, uint32(len(b)))
		out = append(out, b...)
	}
	return out
}

func FuzzCopyFromGuest(f *testing.F) {
	const limit = 4096
	f.Setenv(copyFromGuestLimitEnv, "4096")

	full := grpcFrames(f, initChunk(0o644, 5), dataChunk([]byte("hello")))
	f.Add(full)
	f.Add(full[:len(full)-2]) // truncated frame
	f.Add(grpcFrames(f, initChunk(uint32(os.ModeSetuid|0o777), 1), dataChunk([]byte("x"))))
	f.Add(grpcFrames(f, initChunk(0o7777, 1), dataChunk([]byte("x"))))
	f.Add(grpcFrames(f, initChunk(uint32(os.ModeDir|0o755), 0)))
	f.Add(grpcFrames(f, initChunk(0o644, limit+1)))
	f.Add(grpcFrames(f, initChunk(0o644, 1), dataChunk([]byte("xx"))))
	f.Add(grpcFrames(f, initChunk(0o644, 2), initChunk(0o4755, 2)))
	f.Add(grpcFrames(f, dataChunk([]byte("no init"))))
	f.Add([]byte{0, 0xff, 0xff, 0xff, 0xff})               // huge length prefix, no body
	f.Add([]byte{1, 0, 0, 0, 1, 0})                        // compressed flag without compressor
	f.Add(append([]byte{0, 0, 0, 0, 3}, 0xff, 0xff, 0xff)) // invalid protobuf
	f.Add([]byte{})

	h := &rawCopyOutHandler{}
	addr := startAgentHTTP2Server(f, func(mux *http.ServeMux) {
		mux.Handle(agentpbconnect.AgentCopyOutProcedure, h)
	})
	client, err := NewAgentClientWithDial(func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	})
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(client.Close)

	f.Fuzz(func(t *testing.T, body []byte) {
		h.set(body)
		dir := t.TempDir()
		dest := filepath.Join(dir, "out")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := client.CopyFromGuest(ctx, "/guest/file", dest); err != nil {
			if ctx.Err() != nil {
				t.Fatalf("CopyFromGuest hung: %v", err)
			}
			assertEmptyDir(t, dir)
			return
		}
		fi, err := os.Stat(dest)
		if err != nil {
			t.Fatal(err)
		}
		if m := fi.Mode(); !m.IsRegular() || m&specialModeBits != 0 || m.Perm()&^0o755 != 0 {
			t.Errorf("mode = %v, want regular file within 0755", m)
		}
		if fi.Size() > limit {
			t.Errorf("size = %d, want <= %d", fi.Size(), limit)
		}
	})
}
