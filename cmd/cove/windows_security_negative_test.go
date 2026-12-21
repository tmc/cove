package main

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmc/cove/internal/vmconfig"
	"github.com/tmc/cove/internal/vmrun"
	winsetup "github.com/tmc/cove/internal/windows"
	"github.com/tmc/cove/internal/wintransport"
)

func TestWindowsSecurityCloneIsolationAndSimultaneousUseGuard(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	parentDir := vmconfig.Path("win-parent")
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"windows-disk.img":   "parent-disk",
		"windows-machine.id": "parent-id",
		"efi.nvram":          "parent-efi",
		"config.json":        "{}\n",
		"control.token":      "parent-control-token-0123456789abcdef",
	} {
		if err := os.WriteFile(filepath.Join(parentDir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	parentEP, _, _, err := wintransport.EnsureDisplayEndpoint(parentDir, "https://192.168.64.1:49191")
	if err != nil {
		t.Fatal(err)
	}
	parentAgent, err := wintransport.EnsureAgentCredentials(parentDir)
	if err != nil {
		t.Fatal(err)
	}
	parentPW, err := winsetup.EnsureProvisionPassword(parentDir)
	if err != nil {
		t.Fatal(err)
	}

	if err := ForkVM("win-parent", "win-child"); err != nil {
		t.Fatalf("ForkVM: %v", err)
	}
	childDir := vmconfig.Path("win-child")

	// Parent control.token must never be copied to the child.
	if _, err := os.Stat(filepath.Join(childDir, "control.token")); !os.IsNotExist(err) {
		t.Fatalf("child inherited parent control.token: %v", err)
	}

	// Child must have rotated display endpoint, agent credentials, and password.
	childEP, err := wintransport.ReadEndpointConfig(wintransport.DisplayEndpointPath(childDir))
	if err != nil {
		t.Fatalf("ReadEndpointConfig(child): %v", err)
	}
	if childEP.Token == parentEP.Token || childEP.CertSHA256 == parentEP.CertSHA256 {
		t.Fatal("child shares parent display token or TLS pin")
	}
	childDaemonPin, err := wintransport.ReadAgentPin(childDir, wintransport.AgentRoleDaemon)
	if err != nil {
		t.Fatalf("ReadAgentPin(child daemon): %v", err)
	}
	childUserPin, err := wintransport.ReadAgentPin(childDir, wintransport.AgentRoleUser)
	if err != nil {
		t.Fatalf("ReadAgentPin(child user): %v", err)
	}
	if childDaemonPin == parentAgent.Daemon.CertSHA256 || childUserPin == parentAgent.User.CertSHA256 {
		t.Fatal("child shares parent agent TLS pin")
	}
	childPW, err := winsetup.ReadProvisionPassword(childDir)
	if err != nil || childPW == parentPW {
		t.Fatalf("child password = %q, %v; must differ from parent", childPW, err)
	}

	// Rotation-required marker must be present.
	rot, err := wintransport.ReadRotationRequired(childDir)
	if err != nil || rot == nil || rot.ParentVM != "win-parent" {
		t.Fatalf("ReadRotationRequired = %+v, %v", rot, err)
	}

	// When parent is stopped, child passes the simultaneous-use check.
	if err := checkWindowsCloneCredentialsReady(childDir); err != nil {
		t.Fatalf("checkWindowsCloneCredentialsReady with stopped parent: %v", err)
	}

	// When parent holds run.lock, simultaneous use with unrotated guest credentials is rejected.
	lock, err := AcquireRunLock(parentDir)
	if err != nil {
		t.Fatalf("AcquireRunLock(parent): %v", err)
	}
	defer lock.Release()
	if err := checkWindowsCloneCredentialsReady(childDir); err == nil {
		t.Fatal("expected simultaneous use of unrotated clone while parent is running to fail closed")
	}

	// Once guest credentials are rotated and marker cleared, simultaneous use is allowed.
	if err := wintransport.ClearRotationRequired(childDir); err != nil {
		t.Fatal(err)
	}
	if err := checkWindowsCloneCredentialsReady(childDir); err != nil {
		t.Fatalf("checkWindowsCloneCredentialsReady after rotation cleared: %v", err)
	}
}

func TestWindowsSecurityNegativeTransportAndCredentials(t *testing.T) {
	vmDir := t.TempDir()
	ep1, cert1, key1, err := wintransport.EnsureDisplayEndpoint(vmDir, "https://127.0.0.1:49191")
	if err != nil {
		t.Fatal(err)
	}
	srvTLS, err := wintransport.ServerTLSConfig(cert1, key1)
	if err != nil {
		t.Fatal(err)
	}
	s := newVZDisplayServer(ep1.Token)
	defer s.close()
	s.session = "guest-1"
	s.frameTime = time.Now()

	srv := httptest.NewUnstartedServer(s.handler())
	srv.TLS = srvTLS
	srv.StartTLS()
	defer srv.Close()

	ep1.URL = srv.URL

	// 1. Valid pinned client succeeds.
	client1, err := ep1.NewHTTPClient(nil)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, ep1.BaseURL()+"/control", nil)
	req.Header.Set("X-Session", "guest-1")
	resp, err := client1.Do(req)
	if err != nil {
		t.Fatalf("valid pinned request failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid request status = %d, want 200", resp.StatusCode)
	}
	if resp.TLS == nil || resp.TLS.Version != tls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3, got %+v", resp.TLS)
	}

	// 2. Wrong TLS certificate pin fails closed.
	wrongPinEP := ep1
	wrongPinEP.CertSHA256 = strings.Repeat("e", wintransport.CertPinHexLen)
	if wrongPinEP.CertSHA256 == ep1.CertSHA256 {
		wrongPinEP.CertSHA256 = strings.Repeat("d", wintransport.CertPinHexLen)
	}
	wrongPinClient, err := wrongPinEP.NewHTTPClient(nil)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := wrongPinClient.Get(ep1.BaseURL() + "/control"); err == nil {
		r.Body.Close()
		t.Fatal("expected wrong TLS pin to fail")
	}

	// 3. Stale token after rotation is rejected with 401.
	ep2, _, _, err := wintransport.RotateDisplayEndpoint(vmDir, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	staleEP := ep1
	staleEP.Token = ep2.Token // different token against server still holding ep1.Token
	staleClient, err := staleEP.NewHTTPClient(nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err = staleClient.Get(ep1.BaseURL() + "/control")
	if err != nil {
		t.Fatalf("stale token request transport error: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stale token status = %d, want 401", resp.StatusCode)
	}

	// 4. Token in URL query is rejected with 400.
	resp, err = client1.Get(ep1.BaseURL() + "/control?token=" + ep1.Token)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("token in query status = %d, want 400", resp.StatusCode)
	}

	// 5. Token in URL path is rejected with 404.
	resp, err = client1.Get(ep1.BaseURL() + "/" + ep1.Token + "/control")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("token in path status = %d, want 404", resp.StatusCode)
	}

	// 6. Clipboard is opt-in (disabled by default -> 403).
	resp, err = client1.Get(ep1.BaseURL() + "/clipboard")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("default clipboard GET status = %d, want 403", resp.StatusCode)
	}

	// 7. Display server has no exec: command handler in /input.
	reqExec, _ := http.NewRequest(http.MethodPost, ep1.BaseURL()+"/input", strings.NewReader("exec:calc.exe\n"))
	resp, err = client1.Do(reqExec)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("exec: input command status = %d, want 400", resp.StatusCode)
	}
}

func TestWindowsSupportBundleRedactsAllSecrets(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USER", "alice")
	oldRun := supportRunCommand
	oldHostRun := hostDoctorRunCommand
	t.Cleanup(func() {
		supportRunCommand = oldRun
		hostDoctorRunCommand = oldHostRun
	})

	vmDir := vmconfig.Path("win-vz-redact")
	if err := os.MkdirAll(vmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmDir, "windows-disk.img"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	ep, _, keyPEM, err := wintransport.EnsureDisplayEndpoint(vmDir, "https://192.168.64.1:49191")
	if err != nil {
		t.Fatal(err)
	}
	pw, err := winsetup.EnsureProvisionPassword(vmDir)
	if err != nil {
		t.Fatal(err)
	}

	supportRunCommand = func(ctx context.Context, args ...string) supportCommandResult {
		return supportCommandResult{
			ExitCode: 0,
			Stdout: "Authorization: Bearer " + ep.Token + "\n" +
				"url=https://192.168.64.1:49191/" + ep.Token + "\n" +
				"DefaultPassword=" + pw + "\n" +
				string(keyPEM),
		}
	}
	hostDoctorRunCommand = func(name string, args ...string) ([]byte, error) {
		return nil, nil
	}

	out := filepath.Join(t.TempDir(), "win-vz-bundle.tar.gz")
	if _, err := createSupportBundle(supportBundleOptions{VM: "win-vz-redact", Out: out}); err != nil {
		t.Fatalf("createSupportBundle: %v", err)
	}
	files := readSupportBundleFiles(t, out)
	if _, ok := files["vm/windows-vz-security.json"]; !ok {
		t.Fatalf("bundle missing vm/windows-vz-security.json; files=%v", supportBundleMapKeys(files))
	}
	all := strings.Join(mapValues(files), "\n")
	for _, secret := range []string{ep.Token, pw, "BEGIN EC PRIVATE KEY"} {
		if strings.Contains(all, secret) {
			t.Fatalf("support bundle leaked secret %q", secret)
		}
	}
}

func TestWindowsSecurityQEMUAgentClientsFailClosedWithoutTLSPin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	vmDir := vmconfig.Path("win-qemu-failclosed")
	if err := os.MkdirAll(filepath.Join(vmDir, "qemu"), 0o755); err != nil {
		t.Fatal(err)
	}
	daemonTok := strings.Repeat("a", 64)
	userTok := strings.Repeat("b", 64)
	if err := os.WriteFile(filepath.Join(vmDir, "agent-daemon.token"), []byte(daemonTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmDir, "agent-user.token"), []byte(userTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	meta := `{"backend":"qemu-hvf","agentHostAddress":"127.0.0.1","agentHostPort":41024,"agentGuestPort":1024,"userAgentHostAddress":"127.0.0.1","userAgentHostPort":41025,"userAgentGuestPort":1025}`
	if err := os.WriteFile(filepath.Join(vmDir, "qemu", "metadata.json"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}

	if c, err := qemuAgentClientForVMDir(vmDir); err == nil {
		c.Close()
		t.Fatal("qemuAgentClientForVMDir succeeded without TLS pin")
	}
	if c, err := qemuUserAgentClientForVMDir(vmDir); err == nil {
		c.Close()
		t.Fatal("qemuUserAgentClientForVMDir succeeded without TLS pin")
	}
	if c, err := qemuAgentClient("127.0.0.1:41024"); err == nil {
		c.Close()
		t.Fatal("qemuAgentClient succeeded without TLS pin")
	}
	if c, err := qemuUserAgentClient("127.0.0.1:41025"); err == nil {
		c.Close()
		t.Fatal("qemuUserAgentClient succeeded without TLS pin")
	}

	// Provisioning per-VM TLS certs allows pinned client creation.
	if _, err := wintransport.EnsureAgentCredentials(vmDir); err != nil {
		t.Fatal(err)
	}
	for _, fn := range []func() (interface{ Close() }, error){
		func() (interface{ Close() }, error) { return qemuAgentClientForVMDir(vmDir) },
		func() (interface{ Close() }, error) { return qemuUserAgentClientForVMDir(vmDir) },
		func() (interface{ Close() }, error) { return qemuAgentClient("127.0.0.1:41024") },
		func() (interface{ Close() }, error) { return qemuUserAgentClient("127.0.0.1:41025") },
	} {
		c, err := fn()
		if err != nil {
			t.Fatalf("client creation with TLS pin failed: %v", err)
		}
		c.Close()
	}
}

func TestWindowsSecurityRunBlocksUnrotatedCloneWhileParentRunning(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	parentDir := vmconfig.Path("win-run-parent")
	childDir := vmconfig.Path("win-run-child")
	for _, d := range []string{parentDir, childDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "windows-disk.img"), []byte("disk"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := rotateClonedWindowsCredentials(parentDir, childDir, "win-run-parent"); err != nil {
		t.Fatalf("rotateClonedWindowsCredentials: %v", err)
	}

	parentLock, err := acquireRuntimeRunLock(parentDir, defaultRunHooks())
	if err != nil {
		t.Fatalf("acquire parent run.lock: %v", err)
	}
	defer parentLock.Release()

	oldDisposable := windowsDisposable
	windowsDisposable = false
	defer func() { windowsDisposable = oldDisposable }()

	err = runWindowsVMWithConfig(vmrun.RunConfig{WindowsBackendMode: "vz"}, vmrun.HostConfig{VMDir: childDir}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "unrotated guest credentials") {
		t.Fatalf("runWindowsVMWithConfigLocked error = %v, want unrotated guest credentials rejection", err)
	}
}

func TestWindowsSecurityUnknownQEMUAddress(t *testing.T) {
	const address = "unregistered.invalid:1024"
	if c, err := qemuAgentClient(address); err == nil {
		c.Close()
		t.Fatal("daemon client accepted unknown address")
	}
	if c, err := qemuUserAgentClient(address); err == nil {
		c.Close()
		t.Fatal("user client accepted unknown address")
	}
}
