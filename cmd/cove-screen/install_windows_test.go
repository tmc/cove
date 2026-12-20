package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func checkProtectedAgentACL(t *testing.T, path, sddl string) {
	t.Helper()
	got, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := got.Owner()
	if err != nil || owner.String() != "S-1-5-32-544" {
		t.Fatalf("owner = %v, %v", owner, err)
	}
	control, _, err := got.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("unprotected DACL: %v, %v", control, err)
	}
	want, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	wantACL, _, err := want.DACL()
	if err != nil {
		t.Fatal(err)
	}
	gotACL, _, err := got.DACL()
	if err != nil || gotACL == nil {
		t.Fatalf("DACL unavailable: %v", err)
	}
	if gotACL.AceCount != wantACL.AceCount {
		t.Fatalf("ACE count = %d, want %d", gotACL.AceCount, wantACL.AceCount)
	}
	for i := uint32(0); i < uint32(wantACL.AceCount); i++ {
		var a, b *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(gotACL, i, &a); err != nil {
			t.Fatal(err)
		}
		if err := windows.GetAce(wantACL, i, &b); err != nil {
			t.Fatal(err)
		}
		as := (*windows.SID)(unsafe.Pointer(&a.SidStart)).String()
		bs := (*windows.SID)(unsafe.Pointer(&b.SidStart)).String()
		if a.Header != b.Header || a.Mask != b.Mask || as != bs {
			t.Fatalf("ACE %d differs: %v %#x %s; want %v %#x %s", i, a.Header, a.Mask, as, b.Header, b.Mask, bs)
		}
	}
}

func TestProtectedAgentCopy(t *testing.T) {
	if os.Getenv("COVE_TEST_PROTECTED_INSTALL") != "1" {
		t.Skip("set COVE_TEST_PROTECTED_INSTALL=1 for protected-file tests")
	}
	parent := t.TempDir()
	source := filepath.Join(t.TempDir(), "source.exe")
	data := []byte("test artifact bytes")
	if err := os.WriteFile(source, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	if _, err := protectedAgentCopy(parent, source, strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong hash accepted")
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed verification changed destination: %v, %v", entries, err)
	}
	dest, err := protectedAgentCopy(parent, source, digest)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(data) {
		t.Fatalf("protected copy = %q, %v", got, err)
	}
	checkProtectedAgentACL(t, filepath.Dir(dest), agentInstallDirectorySDDL)
	checkProtectedAgentACL(t, dest, agentInstallFileSDDL)
	var original windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE|windows.TOKEN_ASSIGN_PRIMARY, &original); err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	disabled := windows.SIDAndAttributes{Sid: admin}
	var primary windows.Token
	ok, _, callErr := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken").Call(uintptr(original), 1, 1, uintptr(unsafe.Pointer(&disabled)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&primary)))
	runtime.KeepAlive(admin)
	if ok == 0 {
		t.Fatal("create restricted access-test token:", callErr)
	}
	defer primary.Close()
	cmd := exec.Command(testExecutable(t), "-test.run=^TestProtectedAgentAccessChild$", "-test.v")
	cmd.Env = append(os.Environ(), "COVE_TEST_PROTECTED_PATH="+dest)
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(primary)}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restricted-token access test: %v\n%s", err, output)
	}
	if _, err := protectedAgentCopy(parent, source, digest); err == nil {
		t.Fatal("existing protected directory reused")
	}
	got, err = os.ReadFile(dest)
	if err != nil || string(got) != string(data) {
		t.Fatalf("existing copy changed: %q, %v", got, err)
	}
}

func TestProtectedAgentAccessChild(t *testing.T) {
	path := os.Getenv("COVE_TEST_PROTECTED_PATH")
	if path == "" {
		t.Skip("subprocess helper")
	}
	groups, err := windows.GetCurrentProcessToken().GetTokenGroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range groups.AllGroups() {
		if group.Sid.String() == "S-1-5-32-544" && group.Attributes&windows.SE_GROUP_ENABLED != 0 {
			t.Fatal("administrator group is still enabled")
		}
	}
	if _, err := os.ReadFile(path); err != nil {
		t.Fatal("ordinary user cannot read agent:", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err == nil {
		f.Close()
		t.Fatal("ordinary user can overwrite service executable")
	}
	if !os.IsPermission(err) {
		t.Fatalf("write failed for an unexpected reason: %v", err)
	}
	if err := os.Remove(path); !os.IsPermission(err) {
		t.Fatalf("delete did not fail with access denied: %v", err)
	}
}
