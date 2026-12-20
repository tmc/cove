package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestUsageIsNormalUserFirst(t *testing.T) {
	var buf bytes.Buffer
	usage(&buf)
	out := buf.String()
	for _, want := range []string{
		"cove [global flags] <command> [arguments]",
		"first-run",
		"doctor host",
		"up -user <name>",
		"run",
		"list",
		"status",
		"exec",
		"logs",
		"snapshot",
		"support bundle",
		`cove help <command>`,
		"help advanced",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("usage missing %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"softreset", "GDB debug stub", "advanced VM aliases"} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("normal usage includes %q:\n%s", unwanted, out)
		}
	}
}

func TestHelpAdvancedIncludesFullInventory(t *testing.T) {
	var buf bytes.Buffer
	usageAdvanced(&buf)
	out := buf.String()
	for _, want := range []string{
		"softreset", "run -gdb :1234", "first-run", "help advanced",
		"storage", "pin", "pins", "unpin", "helper", "vnc", "vz-display", "doctor", "9p", "secret", "support-bundle",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("advanced usage missing %q:\n%s", want, out)
		}
	}
}

func TestFirstRunHelp(t *testing.T) {
	var buf bytes.Buffer
	printFirstRunUsage(&buf)
	for _, want := range []string{"cove doctor host", "cove up -user <name>", "prompts for the guest account password", "COVE_TCC_PATH_UNREADABLE", "cove doctor tcc-fda", "cove support bundle"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("first-run help missing %q:\n%s", want, buf.String())
		}
	}
}

func TestProvisionHelpPasswordPrompt(t *testing.T) {
	fs, _, _, _, _, _, _, _, _, _, _, _, _, _, _, _, _, _, _, _ := newInjectFlagSet()

	var buf bytes.Buffer
	fs.SetOutput(&buf)
	printInjectUsage(&buf, fs, "cove provision")
	out := buf.String()
	if !strings.Contains(out, "Password for the provisioned user (prompts if empty)") {
		t.Fatalf("provision help missing password prompt text:\n%s", out)
	}
	if strings.Contains(out, "Password for the provisioned user (required)") {
		t.Fatalf("provision help still says password is required:\n%s", out)
	}
}

func TestInstallHelpProvisionPasswordPrompt(t *testing.T) {
	var buf bytes.Buffer
	printInstallUsage(&buf)
	out := buf.String()
	if !strings.Contains(out, "-provision-password <p> password for provisioned user (prompts if empty)") {
		t.Fatalf("install help missing provision-password prompt text:\n%s", out)
	}
}

func TestUpHelpLinuxCredentialCaution(t *testing.T) {
	fs, _, _ := newUpFlagSet(commandTestEnv().Stderr)

	var buf bytes.Buffer
	printUpUsage(&buf, fs)
	out := buf.String()
	if !strings.Contains(out, "Linux username/password defaults are for disposable local VMs") {
		t.Fatalf("up help missing linux credential caution:\n%s", out)
	}
}

func TestVNCHelpRequiresPasswordInUsage(t *testing.T) {
	var buf bytes.Buffer
	printVNCUsage(&buf)
	out := buf.String()
	if !strings.Contains(out, "cove run -vnc :5901 -vnc-password <password> [flags]") {
		t.Fatalf("vnc help usage missing password:\n%s", out)
	}
	if strings.Contains(out, "Usage: cove run -vnc :5901 [flags]") {
		t.Fatalf("vnc help still has bare vnc usage:\n%s", out)
	}
	if !strings.Contains(out, "cove vnc -vm win open") {
		t.Fatalf("vnc help missing qemu open example:\n%s", out)
	}
}

func TestAdvancedHelpVNCExampleRequiresPassword(t *testing.T) {
	var buf bytes.Buffer
	usageAdvanced(&buf)
	out := buf.String()
	if !strings.Contains(out, "run -headless -vnc :5901 -vnc-password <password>") {
		t.Fatalf("advanced help missing passworded vnc example:\n%s", out)
	}
	if strings.Contains(out, "run -headless -vnc :5901            Expose a private VNC console") {
		t.Fatalf("advanced help still has bare vnc example:\n%s", out)
	}
}

func TestRunHelpVNCFlagMentionsPassword(t *testing.T) {
	var buf bytes.Buffer
	printRunUsage(&buf)
	out := buf.String()
	if !strings.Contains(out, "-vnc <port>             start private VNC server; pass -vnc-password") {
		t.Fatalf("run help vnc flag does not mention password:\n%s", out)
	}
	if strings.Contains(out, "-vnc <port>             start private VNC server (e.g. :5901)") {
		t.Fatalf("run help still has bare vnc flag text:\n%s", out)
	}
}

func TestFirstRunCommand(t *testing.T) {
	out, err := captureStdoutResult(t, func() error {
		handled, code := handleEarlyCLI([]string{"first-run"})
		if !handled || code != 0 {
			t.Fatalf("handleEarlyCLI(first-run) = %v, %d", handled, code)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "cove doctor host") || !strings.Contains(out, "cove up -user <name>") {
		t.Fatalf("first-run command output:\n%s", out)
	}
}

func TestSupportBundleAliasHelp(t *testing.T) {
	out := captureStdout(t, func() error {
		handled, code := handleEarlyCLI([]string{"support-bundle", "-h"})
		if !handled || code != 0 {
			t.Fatalf("handleEarlyCLI(support-bundle -h) = %v, %d", handled, code)
		}
		return nil
	})
	for _, want := range []string{"Usage: cove support bundle", "-vm NAME", "-out PATH", "-include-screenshot"} {
		if !strings.Contains(out, want) {
			t.Fatalf("support-bundle help missing %q:\n%s", want, out)
		}
	}
}

func TestHelpTopicsForDiscoveryCommands(t *testing.T) {
	tests := []struct {
		topic string
		want  string
	}{
		{"9p", "cove 9p serve"},
		{"exec", "Usage: cove exec"},
		{"pin", "Usage: cove pin"},
		{"pins", "Usage: cove pins"},
		{"unpin", "Usage: cove unpin"},
		{"vz-display", "Usage: cove vz-display"},
	}
	for _, tt := range tests {
		t.Run(tt.topic, func(t *testing.T) {
			out := captureStdout(t, func() error {
				handled, code := handleEarlyCLI([]string{"help", tt.topic})
				if !handled || code != 0 {
					t.Fatalf("handleEarlyCLI(help %s) = %v, %d", tt.topic, handled, code)
				}
				return nil
			})
			if !strings.Contains(out, tt.want) {
				t.Fatalf("help %s missing %q:\n%s", tt.topic, tt.want, out)
			}
		})
	}
}

func TestUnknownCommandGuidance(t *testing.T) {
	var buf bytes.Buffer
	writeUnknownCommand(&buf, "xyzzy")
	for _, want := range []string{`unknown command "xyzzy"`, "cove first-run", "cove help advanced"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("unknown command output missing %q:\n%s", want, buf.String())
		}
	}

	buf.Reset()
	writeUnknownCommand(&buf, "runn")
	for _, want := range []string{`Did you mean "run"?`, "cove run -h"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("unknown command suggestion missing %q:\n%s", want, buf.String())
		}
	}
}

func TestVMNotFoundHint(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, err := requireExistingVMDir("status", "missing")
	if err == nil {
		t.Fatal("requireExistingVMDir succeeded, want error")
	}
	for _, want := range []string{`no VM named "missing"`, "cove list", "cove up -user <name>"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("missing VM error lacks %q:\n%s", want, err)
		}
	}
}

func TestDeleteVMNotFoundHint(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	err := DeleteVMWithOptions("missing", DeleteVMOptions{})
	if !errors.Is(err, ErrVMNotFound) {
		t.Fatalf("DeleteVMWithOptions error = %v, want ErrVMNotFound", err)
	}
	for _, want := range []string{"vm not found: missing", "cove list", "cove up -user <name>"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("delete missing error lacks %q:\n%s", want, err)
		}
	}
}

func TestUpHelpWindowsBackends(t *testing.T) {
	fs, _, _ := newUpFlagSet(commandTestEnv().Stderr)

	var buf bytes.Buffer
	printUpUsage(&buf, fs)
	out := buf.String()
	if strings.Contains(out, "Windows uses the QEMU backend.") {
		t.Fatalf("up help still has stale QEMU-only phrasing:\n%s", out)
	}
	for _, want := range []string{"QEMU/HVF backend (Beta, recommended)", "-windows-backend vz", "cove doctor windows-vz"} {
		if !strings.Contains(out, want) {
			t.Fatalf("up help missing %q:\n%s", want, out)
		}
	}
}

func TestInstallAndRunHelpWindowsFlags(t *testing.T) {
	var installBuf bytes.Buffer
	printInstallUsage(&installBuf)
	for _, want := range []string{"-windows", "-windows-backend", "-iso"} {
		if !strings.Contains(installBuf.String(), want) {
			t.Fatalf("install help missing %q:\n%s", want, installBuf.String())
		}
	}

	var runBuf bytes.Buffer
	printRunUsage(&runBuf)
	for _, want := range []string{"-windows", "-windows-backend"} {
		if !strings.Contains(runBuf.String(), want) {
			t.Fatalf("run help missing %q:\n%s", want, runBuf.String())
		}
	}
}

func TestHelpDoctorWindowsVZ(t *testing.T) {
	out := captureStdout(t, func() error {
		handled, code := handleEarlyCLI([]string{"help", "doctor", "windows-vz"})
		if !handled || code != 0 {
			t.Fatalf("handleEarlyCLI(help doctor windows-vz) = %v, %d", handled, code)
		}
		return nil
	})
	if !strings.Contains(out, "Usage: cove doctor windows-vz [-json]") {
		t.Fatalf("help doctor windows-vz missing usage header:\n%s", out)
	}
}

func TestShellUsageAndAttachErrorHint(t *testing.T) {
	var buf bytes.Buffer
	printShellUsage(&buf)
	for _, want := range []string{"Windows QEMU routing:", "-interactive", "cove agent-upgrade -vm <vm>"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("shell help missing %q:\n%s", want, buf.String())
		}
	}

	err := mapAttachError("win", "exec attach: rpc error: code = Unimplemented")
	if err == nil || !strings.Contains(err.Error(), "cove agent-upgrade -vm win") {
		t.Fatalf("mapAttachError(Unimplemented) = %v, want agent-upgrade hint", err)
	}
}
