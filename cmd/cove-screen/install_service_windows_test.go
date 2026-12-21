package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type serviceTestReceipt struct {
	PID     uint32
	Session uint32
	SID     string
}

func writeServiceTestReceipt(dir, name string) error {
	r := serviceTestReceipt{PID: windows.GetCurrentProcessId()}
	if err := windows.ProcessIdToSessionId(r.PID, &r.Session); err != nil {
		return err
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	r.SID = u.User.Sid.String()
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), data, 0o600)
}

func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "--stop-event" {
		if _, err := os.Stat(filepath.Join(os.Args[3], "service-capture-probe")); err == nil {
			if err := writeServiceTestReceipt(os.Args[3], "service-child.json"); err != nil {
				os.Exit(5)
			}
			main()
			if err := os.WriteFile(filepath.Join(os.Args[3], "service-child-stopped"), []byte("stopped"), 0o600); err != nil {
				os.Exit(6)
			}
			os.Exit(0)
		}
	}
	runStopTestChild()
	if len(os.Args) == 3 && os.Args[1] == "--service" {
		if err := writeServiceTestReceipt(os.Args[2], "service-owner.json"); err != nil {
			os.Exit(5)
		}
		os.Exit(runCaptureService(os.Args[2:]))
	}
	os.Exit(m.Run())
}

func waitServiceStopped(s *mgr.Service) error {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		status, err := s.Query()
		if err != nil {
			return err
		}
		if status.State == svc.Stopped {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errors.New("test service did not stop")
}

func TestCaptureServiceRegistration(t *testing.T) {
	if os.Getenv("COVE_TEST_SERVICE_INSTALL") != "1" {
		t.Skip("set COVE_TEST_SERVICE_INSTALL=1 for temporary SCM registration")
	}
	m, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Disconnect()
	existing, err := m.OpenService("CoveScreen")
	if err == nil {
		existing.Close()
		t.Fatal("CoveScreen already exists; refusing to touch it")
	}
	if !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		t.Fatal(err)
	}
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	parent, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(parent, "CoveScreen-"+digest, "cove-screen.exe")
	dataDir := filepath.Join(t.TempDir(), "agent data")
	if err := os.Mkdir(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := installCaptureService(dataDir, digest); err != nil {
		t.Fatal(err)
	}
	s, err := m.OpenService("CoveScreen")
	if err != nil {
		t.Fatal("test service registered but cannot be opened for cleanup:", err)
	}
	started := false
	defer func() {
		if started {
			s.Control(svc.Stop)
			if err := waitServiceStopped(s); err != nil {
				s.Close()
				t.Error(err)
				return
			}
		}
		status, err := s.Query()
		if err != nil || status.State != svc.Stopped {
			s.Close()
			t.Errorf("test service unexpectedly active or unqueryable; registration and artifact retained: %+v, %v", status, err)
			return
		}
		if err := s.Delete(); err != nil {
			s.Close()
			t.Error("delete test service:", err)
			return
		}
		if err := s.Close(); err != nil {
			t.Error("close deleted test service:", err)
			return
		}
		// SCM reports Stopped before the process finishes unmapping its image.
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := os.RemoveAll(filepath.Dir(installed))
			if err == nil {
				break
			}
			if time.Now().After(deadline) || !(errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)) {
				t.Error("remove test-only protected artifact:", err)
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		left, err := m.OpenService("CoveScreen")
		if err == nil {
			left.Close()
			t.Error("test service remains registered")
		} else if !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			t.Error("verify service cleanup:", err)
		}
	}()
	config, err := s.Config()
	if err != nil {
		t.Fatal(err)
	}
	args, err := windows.DecomposeCommandLine(config.BinaryPathName)
	if err != nil || !reflect.DeepEqual(args, []string{installed, "--service", dataDir}) {
		t.Fatalf("service arguments = %q, %v", args, err)
	}
	if config.StartType != mgr.StartManual || !strings.EqualFold(config.ServiceStartName, "LocalSystem") || config.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS {
		t.Fatalf("unexpected service configuration: %+v", config)
	}
	copyData, err := os.ReadFile(installed)
	if err != nil || sha256.Sum256(copyData) != sum {
		t.Fatalf("installed executable mismatch: %v", err)
	}
	checkProtectedAgentACL(t, filepath.Dir(installed), agentInstallDirectorySDDL)
	checkProtectedAgentACL(t, installed, agentInstallFileSDDL)
	if err := installCaptureService(dataDir, digest); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate registration = %v", err)
	}
	after, err := s.Config()
	if err != nil || !reflect.DeepEqual(after, config) {
		t.Fatalf("duplicate registration changed configuration: %+v, %v", after, err)
	}
	status, err := s.Query()
	if err != nil || status.State != svc.Stopped {
		t.Fatalf("registration started capture: %+v, %v", status, err)
	}
	if os.Getenv("COVE_TEST_SERVICE_START") == "1" {
		var frames <-chan string
		if os.Getenv("COVE_TEST_SERVICE_CAPTURE") == "1" {
			frames = startServiceCaptureReceiver(t, dataDir)
		}
		if err := os.WriteFile(filepath.Join(dataDir, "service-child-probe"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := s.Start(); err != nil {
			t.Fatal("start service fixture:", err)
		}
		started = true
		var child serviceTestReceipt
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			b, err := os.ReadFile(filepath.Join(dataDir, "service-child.json"))
			if err == nil && json.Unmarshal(b, &child) == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if child.PID == 0 {
			t.Fatal("service did not launch its user-session helper")
		}
		if child.Session == 0 || child.Session != windows.WTSGetActiveConsoleSessionId() || child.SID == "S-1-5-18" {
			t.Fatalf("invalid capture helper identity: %+v", child)
		}
		var owner serviceTestReceipt
		b, err := os.ReadFile(filepath.Join(dataDir, "service-owner.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &owner); err != nil {
			t.Fatal(err)
		}
		if owner.Session != 0 || owner.SID != "S-1-5-18" {
			t.Fatalf("invalid service identity: %+v", owner)
		}
		if frames != nil {
			var session string
			for i := 0; i < 3; i++ {
				select {
				case got := <-frames:
					if got == "" || (session != "" && got != session) {
						t.Fatal("capture session missing or changed")
					}
					session = got
				case <-time.After(15 * time.Second):
					t.Fatal("service capture did not deliver three valid frames")
				}
			}
			t.Log("three full JPEG frames decoded inside the guest; image and clipboard payloads not exported")
		}
		if _, err := s.Control(svc.Stop); err != nil {
			t.Fatal(err)
		}
		if err := waitServiceStopped(s); err != nil {
			t.Fatal(err)
		}
		stopped, err := os.ReadFile(filepath.Join(dataDir, "service-child-stopped"))
		if err != nil || string(stopped) != "stopped" {
			t.Fatalf("child did not acknowledge graceful stop: %q, %v", stopped, err)
		}
		t.Logf("LocalSystem service session %d launched user-session helper %d and stopped it gracefully", owner.Session, child.Session)
	}
}

func startServiceCaptureReceiver(t *testing.T, dir string) <-chan string {
	t.Helper()
	frames := make(chan string, 3)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/0123456789abcdef0123456789ABCDEF" && r.Method == http.MethodPost:
			img, err := jpeg.Decode(io.LimitReader(r.Body, 32<<20))
			if err != nil || img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
				http.Error(w, "invalid frame", http.StatusBadRequest)
				return
			}
			select {
			case frames <- r.Header.Get("X-Session"):
			default:
			}
			w.Header().Set("X-Need-Keyframe", "1")
		case r.URL.Path == "/0123456789abcdef0123456789ABCDEF/control" && r.Method == http.MethodGet:
			time.Sleep(100 * time.Millisecond)
			io.WriteString(w, "[]")
		case r.URL.Path == "/0123456789abcdef0123456789ABCDEF/clipboard":
			w.Header().Set("X-Clipboard-Seq", "0")
			io.Copy(io.Discard, io.LimitReader(r.Body, 10<<20))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	if err := os.WriteFile(filepath.Join(dir, "PUSH.URL"), []byte(s.URL+"/0123456789abcdef0123456789ABCDEF"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "service-capture-probe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return frames
}
