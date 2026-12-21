package controlserver

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	vz "github.com/tmc/apple/virtualization"
	agentstate "github.com/tmc/cove/internal/agent"
)

type windowsFakeAgentHost struct {
	vmDir         string
	state         vz.VZVirtualMachineState
	dialErr       error
	daemonFactory atomic.Int32
	userFactory   atomic.Int32
	disconnects   atomic.Int32
}

func (h *windowsFakeAgentHost) VMDir() string                                      { return h.vmDir }
func (h *windowsFakeAgentHost) VMState() (vz.VZVirtualMachineState, error)         { return h.state, nil }
func (h *windowsFakeAgentHost) Linux() bool                                        { return false }
func (h *windowsFakeAgentHost) Windows() bool                                      { return true }
func (h *windowsFakeAgentHost) Now() time.Time                                     { return time.Now() }
func (h *windowsFakeAgentHost) LifecycleContext() context.Context                  { return context.Background() }
func (h *windowsFakeAgentHost) Running() bool                                      { return true }
func (h *windowsFakeAgentHost) LaunchAgentArtifact() (string, string)              { return "", "" }
func (h *windowsFakeAgentHost) OnAgentDisconnect()                                 { h.disconnects.Add(1) }
func (h *windowsFakeAgentHost) MaybeAutoUpgradeAgent(string, func()) bool          { return false }
func (h *windowsFakeAgentHost) TimeoutContext(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}
func (h *windowsFakeAgentHost) ProbeGUISession(context.Context, *agentstate.AgentClient) (GUISession, bool, error) {
	return GUISession{}, false, nil
}
func (h *windowsFakeAgentHost) DialAgent(_ context.Context, _ uint32) (net.Conn, error) {
	if h.dialErr != nil {
		return nil, h.dialErr
	}
	return nil, errors.New("connection refused")
}
func (h *windowsFakeAgentHost) NewDaemonAgentClient(dial func(context.Context) (net.Conn, error)) (*agentstate.AgentClient, error) {
	h.daemonFactory.Add(1)
	return agentstate.NewAgentClientWithBearerToken(dial, strings.Repeat("a", 64))
}
func (h *windowsFakeAgentHost) NewUserAgentClient(dial func(context.Context) (net.Conn, error)) (*agentstate.UserAgentClient, error) {
	h.userFactory.Add(1)
	return agentstate.NewUserAgentClientWithBearerToken(dial, strings.Repeat("b", 64))
}

func TestAgentBridgeWindowsUsesFactoryAndSkipsMacOSBootstrap(t *testing.T) {
	host := &windowsFakeAgentHost{
		vmDir:   t.TempDir(),
		state:   vz.VZVirtualMachineStateRunning,
		dialErr: errors.New("no route to host"),
	}
	b := NewAgentBridge(host)

	if _, err := b.GetAgentContext(context.Background()); err == nil {
		t.Fatal("GetAgentContext succeeded, want dial error")
	}
	if got := host.daemonFactory.Load(); got != 1 {
		t.Fatalf("NewDaemonAgentClient calls = %d, want 1", got)
	}

	_, err := b.GetUserAgentContext(context.Background())
	if err == nil {
		t.Fatal("GetUserAgentContext succeeded, want error")
	}
	if !strings.Contains(err.Error(), "interactive user logon session") {
		t.Fatalf("GetUserAgentContext err = %v, want interactive user logon session message", err)
	}
	if strings.Contains(err.Error(), "bootstrap user agent") {
		t.Fatalf("GetUserAgentContext unexpectedly attempted macOS bootstrap: %v", err)
	}
	if got := host.userFactory.Load(); got != 1 {
		t.Fatalf("NewUserAgentClient calls = %d, want 1", got)
	}

	_ = b.ForceReconnect()
	if got := host.disconnects.Load(); got != 1 {
		t.Fatalf("OnAgentDisconnect calls = %d, want 1", got)
	}
}

func TestAgentBridgeWindowsUserProbeArgs(t *testing.T) {
	host := &windowsFakeAgentHost{vmDir: t.TempDir(), state: vz.VZVirtualMachineStateRunning}
	b := NewAgentBridge(host)
	args := b.userAgentProbeArgs()
	want := []string{"cmd.exe", "/d", "/c", "exit", "0"}
	if len(args) != len(want) {
		t.Fatalf("userAgentProbeArgs() = %v, want %v", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("userAgentProbeArgs()[%d] = %q, want %q", i, args[i], want[i])
		}
	}
}
