//go:build integration && darwin && arm64

package main

import (
	"os"
	"testing"

	"github.com/tmc/cove/internal/vmconfig"
)

// TestHardenedLive boots `cove run -hardened` on a copy of a stopped
// macOS VM and checks what the guest and host can see. Run it with
//
//	COVE_LIVE_SOURCE_VM=<stopped vm> go test -tags integration ./cmd/cove/ \
//		-run '^TestHardenedLive$' -v -timeout 60m
//
// The source VM needs the guest agent, so that cove exec works. The
// test never runs the source: it holds the source's run.lock, refuses
// a source whose run.lock is held or whose control socket answers, and
// boots only a covetest-<random> APFS copy kept in a private
// COVE_STATE_DIR (default under /tmp; set COVE_LIVE_STATE_ROOT to a
// directory on the source's volume if /tmp is not). Cleanup stops any
// run and removes that directory, after failures too; a watchdog
// process does it if the test binary dies.
//
// Each variant (a plain disposable run, then a run from a disk
// snapshot) runs four scripts from testdata/script/live, each one a
// subtest: the variant's start script, checks.txtar, refusals.txtar
// and stop.txtar. refusals.txtar fails until runtime control commands
// are refused for hardened runs; run the rest with
//
//	-run '^TestHardenedLive$/[^/]+/(start|checks|stop)$'
//
// COVE_LIVE_BOOT_TIMEOUT, COVE_LIVE_AGENT_TIMEOUT and
// COVE_LIVE_STOP_TIMEOUT override the waits (10m, 10m, 5m).
func TestHardenedLive(t *testing.T) {
	source := os.Getenv(hliveSourceEnv)
	if source == "" {
		t.Skipf("set %s to a stopped macOS VM to run", hliveSourceEnv)
	}
	srcDir, ok := vmconfig.ExistingPath(source)
	if !ok {
		t.Fatalf("no VM %q in %s", source, vmconfig.BaseDir())
	}
	lab := newHLiveLab(t, buildIntegrationBinary(t), srcDir)

	variants := []struct {
		name  string
		start string
	}{
		{"disposable", "start.txtar"},
		{"snapshot", "start_snapshot.txtar"},
	}
	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			work := t.TempDir()
			if !t.Run("start", func(t *testing.T) { lab.runScript(t, work, v.start) }) {
				if _, err := lab.current(); err != nil {
					return
				}
			} else {
				t.Run("checks", func(t *testing.T) { lab.runScript(t, work, "checks.txtar") })
				t.Run("refusals", func(t *testing.T) { lab.runScript(t, work, "refusals.txtar") })
			}
			t.Run("stop", func(t *testing.T) { lab.runScript(t, work, "stop.txtar") })
		})
	}

	after, err := hliveHash(lab.srcDir, "disk.img", "aux.img")
	if err != nil {
		t.Fatal(err)
	}
	if after != lab.initial {
		t.Errorf("source %s changed:\nbefore:\n%safter:\n%s", lab.srcDir, lab.initial, after)
	}
}
