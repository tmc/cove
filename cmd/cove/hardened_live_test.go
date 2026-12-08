package main

// Support for TestHardenedLive (hardened_live_integration_test.go): a
// private cove state directory holding covetest-* copies of a stopped
// macOS VM, and the rsc.io/script commands that drive a -hardened run of
// them. The scripts live in testdata/script/live.
//
// The live test does not use a short HOME. cove reads VM directories
// from COVE_STATE_DIR (internal/vmconfig/paths.go), so every cove
// command the test runs gets COVE_STATE_DIR set to a private directory
// that holds only covetest-* VMs. The real ~/.vz/vms is invisible to
// that binary, and HOME stays real so codesign, TCC and the guest-tools
// cache behave as they do for users.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/tools/txtar"
	"rsc.io/script"

	"github.com/tmc/cove/internal/vmconfig"
)

const (
	// hliveSourceEnv names the stopped macOS VM the live test copies.
	hliveSourceEnv = "COVE_LIVE_SOURCE_VM"
	// hliveStateRootEnv overrides the parent of the private state
	// directory. It must be on the same APFS volume as the source VM.
	hliveStateRootEnv = "COVE_LIVE_STATE_ROOT"
	// hlivePrefix starts every VM name the live test creates or touches.
	hlivePrefix = "covetest-"
	// hliveMarker marks a private state directory as one the test made.
	hliveMarker = ".covetest-lab"
)

var hliveNameRE = regexp.MustCompile(`^covetest-[A-Za-z0-9][A-Za-z0-9._-]*$`)

// hliveCheckName reports whether name is a VM the live test may act on.
func hliveCheckName(name string) error {
	if !hliveNameRE.MatchString(name) {
		return fmt.Errorf("refusing vm %q: live test only acts on %s* names", name, hlivePrefix)
	}
	return nil
}

// hliveCheckArgs rejects cove arguments that name a VM without the
// covetest- prefix: the value of every -vm flag and the VM operand of
// exec. The private COVE_STATE_DIR already hides every other VM; this
// makes a script that names one fail loudly instead of with "not found".
func hliveCheckArgs(args []string) error {
	for i, a := range args {
		switch {
		case a == "-vm" || a == "--vm":
			if i+1 >= len(args) {
				return fmt.Errorf("%s needs a value", a)
			}
			if err := hliveCheckName(args[i+1]); err != nil {
				return err
			}
		case strings.HasPrefix(a, "-vm=") || strings.HasPrefix(a, "--vm="):
			_, v, _ := strings.Cut(a, "=")
			if err := hliveCheckName(v); err != nil {
				return err
			}
		}
	}
	if len(args) > 0 && args[0] == "exec" {
		if len(args) < 2 {
			return errors.New("exec needs a vm")
		}
		if err := hliveCheckName(args[1]); err != nil {
			return err
		}
	}
	return nil
}

// hliveLockSource refuses a source VM that is running and holds it
// stopped. It fails if the source's run.lock is held or its control
// socket answers. It never writes to the source: run.lock is opened
// read-only, and a missing run.lock means nothing holds it. The
// returned release drops the lock; until then cove cannot run the
// source.
func hliveLockSource(dir string) (release func(), err error) {
	release = func() {}
	f, err := os.Open(filepath.Join(dir, runLockFile))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("open source run.lock: %w", err)
	default:
		if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			f.Close()
			if errors.Is(err, unix.EWOULDBLOCK) {
				return nil, fmt.Errorf("source %s is running: run.lock held", dir)
			}
			return nil, fmt.Errorf("lock source run.lock: %w", err)
		}
		release = func() { f.Close() }
	}
	sock := GetControlSocketPathForVM(dir)
	if c, err := net.DialTimeout("unix", sock, time.Second); err == nil {
		c.Close()
		release()
		return nil, fmt.Errorf("source %s is running: control socket %s answers", dir, sock)
	}
	return release, nil
}

// hliveCopyVM makes dst a copy of the stopped macOS VM in src. disk.img
// is an APFS clone and must be one: a full copy of a system disk is too
// slow to fall back to. The other files are small and are copied.
func hliveCopyVM(src, dst string) error {
	if err := os.Mkdir(dst, 0755); err != nil {
		return fmt.Errorf("create %s: %w", dst, err)
	}
	for _, f := range cloneRequiredFiles("macOS") {
		from, to := filepath.Join(src, f.name), filepath.Join(dst, f.name)
		if _, err := os.Stat(from); err != nil {
			if f.required {
				return fmt.Errorf("source lacks %s: %w", f.name, err)
			}
			continue
		}
		var err error
		if f.useClone {
			err = cloneFile(from, to)
		} else {
			err = copyFile(from, to)
		}
		if err != nil {
			return fmt.Errorf("copy %s: %w", f.name, err)
		}
	}
	for _, name := range cloneOptionalFiles("macOS") {
		from := filepath.Join(src, name)
		if _, err := os.Stat(from); err != nil {
			continue
		}
		if err := copyFile(from, filepath.Join(dst, name)); err != nil {
			return fmt.Errorf("copy %s: %w", name, err)
		}
	}
	return nil
}

// hliveHash returns "<sha256>  <name>" lines for the named files in dir.
func hliveHash(dir string, names ...string) (string, error) {
	var b strings.Builder
	for _, name := range names {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return "", err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return "", fmt.Errorf("hash %s: %w", name, err)
		}
		fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(h.Sum(nil)), name)
	}
	return b.String(), nil
}

func sameDevice(a, b string) (bool, error) {
	var sa, sb syscall.Stat_t
	if err := syscall.Stat(a, &sa); err != nil {
		return false, fmt.Errorf("stat %s: %w", a, err)
	}
	if err := syscall.Stat(b, &sb); err != nil {
		return false, fmt.Errorf("stat %s: %w", b, err)
	}
	return sa.Dev == sb.Dev, nil
}

// hliveLab is a private cove state directory holding one covetest-*
// copy of a stopped source VM, plus at most one cove run of it.
type hliveLab struct {
	tb      testing.TB
	bin     string // signed cove binary
	srcDir  string // real source VM directory; never written
	root    string // private COVE_STATE_DIR, created by newHLiveLab
	vm      string // covetest-<random>
	vmDir   string
	initial string // hliveHash of disk.img and aux.img right after the copy

	releaseSource func()
	watchdog      *exec.Cmd
	stopWait      time.Duration // how long cleanup waits after ctl stop

	mu  sync.Mutex
	run *hliveRun
}

// hliveRun is one cove run -hardened process.
type hliveRun struct {
	cmd      *exec.Cmd
	log      string // path of the combined stdout and stderr
	done     chan struct{}
	err      error // valid after done is closed
	clone    string
	cloneDir string
	sock     string
}

// newHLiveLab locks the source VM in srcDir stopped, creates a private
// state directory and makes a covetest-* copy of the source in it. Its
// cleanup, registered with tb.Cleanup, stops any run and removes the
// state directory, failures included. A watchdog process does the same
// if the test binary dies first, for example on a -timeout panic.
func newHLiveLab(tb testing.TB, bin, srcDir string) *hliveLab {
	tb.Helper()
	srcDir, err := filepath.EvalSymlinks(srcDir)
	if err != nil {
		tb.Fatalf("resolve source: %v", err)
	}
	for _, name := range []string{"disk.img", "aux.img", "hw.model"} {
		if _, err := os.Stat(filepath.Join(srcDir, name)); err != nil {
			tb.Fatalf("source %s is not a macOS VM: %v", srcDir, err)
		}
	}
	release, err := hliveLockSource(srcDir)
	if err != nil {
		tb.Fatal(err)
	}
	lab := &hliveLab{tb: tb, bin: bin, srcDir: srcDir, releaseSource: release, stopWait: 3 * time.Minute}
	tb.Cleanup(lab.cleanup)

	parent := os.Getenv(hliveStateRootEnv)
	if parent == "" {
		// Short, for unix socket paths, and on the system volume
		// with the home directory on a standard install.
		parent = "/tmp"
	}
	root, err := os.MkdirTemp(parent, "cvt")
	if err != nil {
		tb.Fatalf("create state dir: %v", err)
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		os.Remove(root)
		tb.Fatalf("resolve state dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, hliveMarker), nil, 0644); err != nil {
		os.Remove(root)
		tb.Fatalf("mark state dir: %v", err)
	}
	lab.root = root
	state, _ := filepath.EvalSymlinks(vmconfig.StateDir())
	if state != "" && (state == root || vmconfig.IsSubdir(root, state) || vmconfig.IsSubdir(state, root)) {
		tb.Fatalf("state dir %s overlaps the real cove state %s", root, state)
	}
	if ok, err := sameDevice(srcDir, root); err != nil {
		tb.Fatal(err)
	} else if !ok {
		tb.Fatalf("%s is not on the volume of %s; set %s to a directory on that volume", root, srcDir, hliveStateRootEnv)
	}
	lab.startWatchdog()

	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		tb.Fatal(err)
	}
	lab.vm = hlivePrefix + hex.EncodeToString(rnd[:])
	if err := hliveCheckName(lab.vm); err != nil {
		tb.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "vms"), 0755); err != nil {
		tb.Fatal(err)
	}
	lab.vmDir = filepath.Join(root, "vms", vmconfig.PackageName(lab.vm))
	if err := hliveCopyVM(srcDir, lab.vmDir); err != nil {
		tb.Fatalf("copy source: %v", err)
	}
	if lab.initial, err = hliveHash(lab.vmDir, "disk.img", "aux.img"); err != nil {
		tb.Fatal(err)
	}
	tb.Logf("source %s copied to %s (%s)", srcDir, lab.vm, lab.vmDir)
	return lab
}

// startWatchdog starts a shell, in its own process group, that waits
// for the test process to exit and then kills the runs whose pids are
// in root/.pids and removes root. cleanup kills it on a normal exit.
func (lab *hliveLab) startWatchdog() {
	const sh = `
while kill -0 "$1" 2>/dev/null; do sleep 2; done
[ -f "$2/` + hliveMarker + `" ] || exit 1
pids=$(cat "$2/.pids" 2>/dev/null)
for p in $pids; do kill -TERM -"$p" 2>/dev/null; done
[ -z "$pids" ] || sleep 20
for p in $pids; do kill -KILL -"$p" 2>/dev/null; done
rm -rf "$2"
`
	cmd := exec.Command("/bin/sh", "-c", sh, "hlive-watchdog", strconv.Itoa(os.Getpid()), lab.root)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		lab.tb.Fatalf("start watchdog: %v", err)
	}
	lab.watchdog = cmd
}

// cleanup stops any run, then removes the private state directory. It
// removes only lab.root, the directory newHLiveLab created and marked.
func (lab *hliveLab) cleanup() {
	tb := lab.tb
	lab.mu.Lock()
	r := lab.run
	lab.mu.Unlock()
	if r != nil {
		if err := lab.stop(r, lab.stopWait); err != nil {
			tb.Errorf("cleanup: %v", err)
		}
		if tb.Failed() {
			if data, err := os.ReadFile(r.log); err == nil {
				tb.Logf("cove run log:\n%s", data)
			}
		}
	}
	if lab.watchdog != nil {
		lab.watchdog.Process.Kill()
		lab.watchdog.Wait()
	}
	if lab.root != "" {
		if _, err := os.Stat(filepath.Join(lab.root, hliveMarker)); err != nil {
			tb.Errorf("cleanup: %s lacks %s; not removing it", lab.root, hliveMarker)
		} else {
			lab.removeShortSockets()
			if err := os.RemoveAll(lab.root); err != nil {
				tb.Errorf("cleanup: %v", err)
			}
		}
	}
	if lab.releaseSource != nil {
		lab.releaseSource()
	}
}

// removeShortSockets removes the /tmp-style control socket directories
// that cove uses when a VM path is too long for a unix socket. A run
// that was killed leaves them behind.
func (lab *hliveLab) removeShortSockets() {
	entries, _ := os.ReadDir(filepath.Join(lab.root, "vms"))
	for _, e := range entries {
		dir := filepath.Join(lab.root, "vms", e.Name())
		sock := GetControlSocketPathForVM(dir)
		if controlSocketUsesVMDir(dir, sock) {
			continue
		}
		if d := filepath.Dir(sock); strings.HasPrefix(filepath.Base(d), "cv") {
			os.RemoveAll(d)
		}
	}
}

func (lab *hliveLab) env() []string {
	return append(os.Environ(),
		vmconfig.StateDirEnv+"="+lab.root,
		"VZMAC_NO_MACGO=1",
	)
}

// cove runs the binary against the private state directory.
func (lab *hliveLab) cove(ctx context.Context, args ...string) (stdout, stderr string, err error) {
	if err := hliveCheckArgs(args); err != nil {
		return "", "", err
	}
	var o, e bytes.Buffer
	cmd := exec.CommandContext(ctx, lab.bin, args...)
	cmd.Env = lab.env()
	cmd.Stdout = &o
	cmd.Stderr = &e
	err = cmd.Run()
	if err != nil {
		err = fmt.Errorf("cove %s: %w", strings.Join(args, " "), err)
	}
	return o.String(), e.String(), err
}

func (lab *hliveLab) current() (*hliveRun, error) {
	lab.mu.Lock()
	defer lab.mu.Unlock()
	if lab.run == nil {
		return nil, errors.New("no cove run in progress")
	}
	return lab.run, nil
}

func (r *hliveRun) exited() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

var hliveCloneRE = regexp.MustCompile(`(?m)^(?:Disposable|Rollback) clone: (\S+)$`)
var hlivePathRE = regexp.MustCompile(`(?m)^(?:Disposable|Rollback) path: (.+)$`)
var hliveSockRE = regexp.MustCompile(`(?m)^Control socket: (.+)$`)

// start starts cove run -vm <lab.vm> -hardened -headless plus extra
// and waits until it prints its control socket.
func (lab *hliveLab) start(ctx context.Context, logPath string, timeout time.Duration, extra ...string) (*hliveRun, string, error) {
	lab.mu.Lock()
	defer lab.mu.Unlock()
	if lab.run != nil {
		return nil, "", errors.New("a cove run is already in progress")
	}
	args := append([]string{"run", "-vm", lab.vm, "-hardened", "-headless"}, extra...)
	if err := hliveCheckArgs(args); err != nil {
		return nil, "", err
	}
	logf, err := os.Create(logPath)
	if err != nil {
		return nil, "", err
	}
	cmd := exec.Command(lab.bin, args...)
	cmd.Env = lab.env()
	cmd.Stdout = logf
	cmd.Stderr = logf
	// Its own process group: a ^C to go test must not kill cove run
	// before the watchdog or cleanup can stop it and remove the clone.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		logf.Close()
		return nil, "", fmt.Errorf("start cove %s: %w", strings.Join(args, " "), err)
	}
	logf.Close()
	r := &hliveRun{cmd: cmd, log: logPath, done: make(chan struct{})}
	go func() {
		r.err = cmd.Wait()
		close(r.done)
	}()
	lab.run = r
	if err := os.WriteFile(filepath.Join(lab.root, ".pids"), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0644); err != nil {
		return r, "", err
	}

	deadline := time.Now().Add(timeout)
	var out string
	for {
		data, _ := os.ReadFile(logPath)
		out = string(data)
		if m := hliveSockRE.FindStringSubmatch(out); m != nil {
			r.sock = strings.TrimSpace(m[1])
			break
		}
		if r.exited() {
			return r, out, fmt.Errorf("cove run exited before its control socket came up: %v", r.err)
		}
		if time.Now().After(deadline) {
			return r, out, fmt.Errorf("no control socket after %v", timeout)
		}
		select {
		case <-ctx.Done():
			return r, out, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	m := hliveCloneRE.FindStringSubmatch(out)
	p := hlivePathRE.FindStringSubmatch(out)
	if m == nil || p == nil {
		return r, out, errors.New("cove run printed no clone and path lines")
	}
	r.clone, r.cloneDir = m[1], strings.TrimSpace(p[1])
	if err := hliveCheckName(r.clone); err != nil {
		return r, out, err
	}
	if d, err := filepath.EvalSymlinks(r.cloneDir); err != nil || filepath.Dir(d) != filepath.Join(lab.root, "vms") {
		return r, out, fmt.Errorf("clone dir %s is not in %s", r.cloneDir, filepath.Join(lab.root, "vms"))
	}
	return r, out, nil
}

// stop asks r's VM to stop, waits for cove run to exit and escalates to
// SIGTERM and SIGKILL. It returns an error if a signal was needed.
func (lab *hliveLab) stop(r *hliveRun, timeout time.Duration) error {
	defer func() {
		lab.mu.Lock()
		if lab.run == r {
			lab.run = nil
		}
		lab.mu.Unlock()
	}()
	if r.exited() {
		return nil
	}
	if r.clone != "" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		lab.cove(ctx, "ctl", "-vm", r.clone, "stop")
		cancel()
	}
	select {
	case <-r.done:
		return nil
	case <-time.After(timeout):
	}
	pgid := -r.cmd.Process.Pid
	syscall.Kill(pgid, syscall.SIGTERM)
	select {
	case <-r.done:
		return fmt.Errorf("cove run did not exit %v after stop; sent SIGTERM", timeout)
	case <-time.After(30 * time.Second):
	}
	syscall.Kill(pgid, syscall.SIGKILL)
	<-r.done
	return fmt.Errorf("cove run did not exit after stop and SIGTERM; sent SIGKILL")
}

// hliveDurationEnv returns the duration in env var name, or def.
func hliveDurationEnv(name string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(os.Getenv(name)); err == nil && d > 0 {
		return d
	}
	return def
}

// scriptEnv returns the environment for a live script: SRC and SRC_DIR
// name the covetest copy, STATE is the private state directory, and
// CLONE and CLONE_DIR name the clone of the current run, if any.
func (lab *hliveLab) scriptEnv(work string) []string {
	env := []string{
		"WORK=" + work,
		"SRC=" + lab.vm,
		"SRC_DIR=" + lab.vmDir,
		"STATE=" + lab.root,
	}
	lab.mu.Lock()
	if r := lab.run; r != nil {
		env = append(env, "CLONE="+r.clone, "CLONE_DIR="+r.cloneDir)
	}
	lab.mu.Unlock()
	return env
}

// engine returns the script engine for the live scripts.
func (lab *hliveLab) engine() *script.Engine {
	cmds := script.DefaultCmds()
	cmd := func(summary, args string, run func(s *script.State, args ...string) (string, string, error)) script.Cmd {
		return script.Command(script.CmdUsage{Summary: summary, Args: args},
			func(s *script.State, args ...string) (script.WaitFunc, error) {
				return func(s *script.State) (string, string, error) { return run(s, args...) }, nil
			})
	}

	cmds["cove"] = cmd("run the cove binary against the private state directory", "args...",
		func(s *script.State, args ...string) (string, string, error) {
			return lab.cove(s.Context(), args...)
		})

	cmds["source-hash"] = cmd("print sha256 of the covetest VM's disk.img, aux.img and disk snapshots", "",
		func(s *script.State, args ...string) (string, string, error) {
			if len(args) != 0 {
				return "", "", script.ErrUsage
			}
			names := []string{"disk.img", "aux.img"}
			snaps, _ := filepath.Glob(filepath.Join(lab.vmDir, "disk-snapshots", "*", "disk.img"))
			sort.Strings(snaps)
			for _, p := range snaps {
				rel, _ := filepath.Rel(lab.vmDir, p)
				names = append(names, rel)
			}
			out, err := hliveHash(lab.vmDir, names...)
			return out, "", err
		})

	cmds["hardened-run"] = cmd("start cove run -hardened -headless on the covetest VM and wait for its control socket",
		"[-from-disk-snapshot name]",
		func(s *script.State, args ...string) (string, string, error) {
			if len(args) != 0 && (len(args) != 2 || args[0] != "-from-disk-snapshot") {
				return "", "", script.ErrUsage
			}
			timeout := hliveDurationEnv("COVE_LIVE_BOOT_TIMEOUT", 10*time.Minute)
			r, out, err := lab.start(s.Context(), s.Path("run.log"), timeout, args...)
			if err != nil {
				return out, "", err
			}
			s.Setenv("CLONE", r.clone)
			s.Setenv("CLONE_DIR", r.cloneDir)
			return out, "", nil
		})

	cmds["wait-exec"] = cmd("wait until cove exec works in the clone", "",
		func(s *script.State, args ...string) (string, string, error) {
			r, err := lab.current()
			if err != nil {
				return "", "", err
			}
			timeout := hliveDurationEnv("COVE_LIVE_AGENT_TIMEOUT", 10*time.Minute)
			nonce := fmt.Sprintf("hlive-%d", time.Now().UnixNano())
			deadline := time.Now().Add(timeout)
			for {
				ctx, cancel := context.WithTimeout(s.Context(), 30*time.Second)
				out, _, err := lab.cove(ctx, "exec", r.clone, "--", "/bin/echo", nonce)
				cancel()
				if err == nil && strings.TrimSpace(out) == nonce {
					return "cove exec " + r.clone + " ok\n", "", nil
				}
				if r.exited() {
					return "", "", errors.New("cove run exited while waiting for the guest agent")
				}
				if time.Now().After(deadline) {
					return "", "", fmt.Errorf("guest agent not answering after %v: %v", timeout, err)
				}
				time.Sleep(3 * time.Second)
			}
		})

	cmds["guest-sh"] = cmd("run a script file with /bin/sh in the clone through cove exec", "file",
		func(s *script.State, args ...string) (string, string, error) {
			if len(args) != 1 {
				return "", "", script.ErrUsage
			}
			r, err := lab.current()
			if err != nil {
				return "", "", err
			}
			body, err := os.ReadFile(s.Path(args[0]))
			if err != nil {
				return "", "", err
			}
			ctx, cancel := context.WithTimeout(s.Context(), 2*time.Minute)
			defer cancel()
			return lab.cove(ctx, "exec", r.clone, "--", "/bin/sh", "-c", string(body))
		})

	cmds["host-listeners"] = cmd("print host TCP LISTEN sockets of the cove run process and its children", "",
		func(s *script.State, args ...string) (string, string, error) {
			r, err := lab.current()
			if err != nil {
				return "", "", err
			}
			if r.exited() {
				return "", "", errors.New("cove run is not running")
			}
			pid := r.cmd.Process.Pid
			pids := []string{strconv.Itoa(pid)}
			if kids, err := exec.Command("pgrep", "-P", strconv.Itoa(pid)).Output(); err == nil {
				pids = append(pids, strings.Fields(string(kids))...)
			}
			cmd := exec.CommandContext(s.Context(), "lsof", "-nP", "-a", "-p", strings.Join(pids, ","), "-iTCP", "-sTCP:LISTEN")
			out, err := cmd.Output()
			// lsof exits 1 when it finds nothing.
			var ee *exec.ExitError
			if errors.As(err, &ee) && ee.ExitCode() == 1 && len(out) == 0 {
				err = nil
			}
			if r.exited() {
				return "", "", errors.New("cove run exited during lsof")
			}
			return string(out), "pids " + strings.Join(pids, ",") + "\n", err
		})

	cmds["mkimage"] = cmd("create a zero-filled raw disk image", "file MiB",
		func(s *script.State, args ...string) (string, string, error) {
			if len(args) != 2 {
				return "", "", script.ErrUsage
			}
			mib, err := strconv.Atoi(args[1])
			if err != nil || mib <= 0 {
				return "", "", fmt.Errorf("bad size %q", args[1])
			}
			f, err := os.Create(s.Path(args[0]))
			if err != nil {
				return "", "", err
			}
			err = f.Truncate(int64(mib) << 20)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			return "", "", err
		})

	cmds["control"] = cmd("send a JSON request file, with $VAR expanded, to the clone's control socket and print success:, error: and response: lines", "file",
		func(s *script.State, args ...string) (string, string, error) {
			if len(args) != 1 {
				return "", "", script.ErrUsage
			}
			r, err := lab.current()
			if err != nil {
				return "", "", err
			}
			body, err := os.ReadFile(s.Path(args[0]))
			if err != nil {
				return "", "", err
			}
			var req map[string]any
			if err := json.Unmarshal([]byte(s.ExpandEnv(string(body), false)), &req); err != nil {
				return "", "", fmt.Errorf("parse %s: %w", args[0], err)
			}
			token, err := LoadControlTokenFromPath(GetControlTokenPathForVM(r.cloneDir))
			if err != nil {
				return "", "", err
			}
			req["auth_token"] = token
			line, err := hliveControl(r.sock, req)
			if err != nil {
				return "", "", err
			}
			// protojson varies its spacing; print fixed lines to match.
			var resp struct {
				Success bool   `json:"success"`
				Error   string `json:"error"`
			}
			if err := json.Unmarshal([]byte(line), &resp); err != nil {
				return "", "", fmt.Errorf("parse response %q: %w", line, err)
			}
			return fmt.Sprintf("success: %v\nerror: %s\nresponse: %s", resp.Success, resp.Error, line), "", nil
		})

	cmds["stop-run"] = cmd("stop the clone with cove ctl stop and print the cove run log", "",
		func(s *script.State, args ...string) (string, string, error) {
			r, err := lab.current()
			if err != nil {
				return "", "", err
			}
			err = lab.stop(r, hliveDurationEnv("COVE_LIVE_STOP_TIMEOUT", 5*time.Minute))
			data, _ := os.ReadFile(r.log)
			code := -1
			if r.cmd.ProcessState != nil {
				code = r.cmd.ProcessState.ExitCode()
			}
			return fmt.Sprintf("%scove-run-exit=%d\n", data, code), "", err
		})

	return &script.Engine{Cmds: cmds, Conds: script.DefaultConds()}
}

// hliveControl sends one JSON request line to sock and returns the
// response line.
func hliveControl(sock string, req map[string]any) (string, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	c, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		return "", fmt.Errorf("dial control socket: %w", err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Minute))
	if _, err := c.Write(append(data, '\n')); err != nil {
		return "", fmt.Errorf("send control request: %w", err)
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("read control response: %w", err)
	}
	return line, nil
}

// runScript runs testdata/script/live/<name> in work.
func (lab *hliveLab) runScript(t *testing.T, work, name string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "script", "live", name))
	if err != nil {
		t.Fatal(err)
	}
	ar := txtar.Parse(data)
	ctx := context.Background()
	if d, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, d.Add(-time.Minute))
		defer cancel()
	}
	s, err := script.NewState(ctx, work, lab.scriptEnv(work))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ExtractFiles(ar); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	err = lab.engine().Execute(s, name, bufio.NewReader(bytes.NewReader(ar.Comment)), &log)
	if cerr := s.CloseAndWait(&log); err == nil {
		err = cerr
	}
	t.Logf("%s:\n%s", name, log.String())
	if err != nil {
		t.Fatal(err)
	}
}

func TestHLiveCheckName(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{"covetest-1a2b3c4d", true},
		{"covetest-1a2b3c4d-d-20261207-120000", true},
		{"covetest-x.covevm", true},
		{"covetest-", false},
		{"default", false},
		{"cove-test", false},
		{"my-covetest-1", false},
		{"covetest-../default", false},
		{"covetest-a/b", false},
		{"", false},
	}
	for _, tt := range tests {
		if err := hliveCheckName(tt.name); (err == nil) != tt.ok {
			t.Errorf("hliveCheckName(%q) = %v, want ok=%v", tt.name, err, tt.ok)
		}
	}
}

func TestHLiveCheckArgs(t *testing.T) {
	tests := []struct {
		args []string
		ok   bool
	}{
		{[]string{"run", "-vm", "covetest-1", "-hardened"}, true},
		{[]string{"-vm=covetest-1", "verify"}, true},
		{[]string{"exec", "covetest-1-d-20261207-120000", "--", "/bin/echo"}, true},
		{[]string{"disk-snapshot", "save", "live1", "-vm", "covetest-1"}, true},
		{[]string{"run", "-vm", "default", "-hardened"}, false},
		{[]string{"--vm=default", "verify"}, false},
		{[]string{"exec", "default", "--", "/bin/echo"}, false},
		{[]string{"ctl", "-vm"}, false},
	}
	for _, tt := range tests {
		if err := hliveCheckArgs(tt.args); (err == nil) != tt.ok {
			t.Errorf("hliveCheckArgs(%q) = %v, want ok=%v", tt.args, err, tt.ok)
		}
	}
}

func TestHLiveLockSource(t *testing.T) {
	dir := t.TempDir()
	release, err := hliveLockSource(dir)
	if err != nil {
		t.Fatalf("no run.lock: %v", err)
	}
	release()
	if _, err := os.Stat(filepath.Join(dir, runLockFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("hliveLockSource created run.lock: %v", err)
	}

	lock, err := AcquireRunLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hliveLockSource(dir); err == nil || !strings.Contains(err.Error(), "run.lock held") {
		t.Fatalf("held run.lock: err = %v", err)
	}
	lock.Release()

	release, err = hliveLockSource(dir)
	if err != nil {
		t.Fatalf("released run.lock: %v", err)
	}
	if _, err := AcquireRunLock(dir); err == nil {
		t.Fatal("cove could lock a source that hliveLockSource holds")
	}
	release()

	sock := GetControlSocketPathForVM(dir)
	if err := os.MkdirAll(filepath.Dir(sock), 0700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		l.Close()
		if !controlSocketUsesVMDir(dir, sock) {
			os.RemoveAll(filepath.Dir(sock))
		}
	}()
	if _, err := hliveLockSource(dir); err == nil || !strings.Contains(err.Error(), "control socket") {
		t.Fatalf("answering socket: err = %v", err)
	}
}

// TestHLiveLab checks the lab against a fake source VM: the copy is
// complete, the source is not written, and cleanup removes the state
// directory even when a run is still going.
func TestHLiveLab(t *testing.T) {
	src := t.TempDir()
	for name, data := range map[string]string{
		"disk.img": "disk", "aux.img": "aux", "hw.model": "hw",
		"machine.id": "id", "config.json": "{}", "control.token": "tok",
	} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(hliveStateRootEnv, t.TempDir())
	before, err := hliveHash(src, "disk.img", "aux.img")
	if err != nil {
		t.Fatal(err)
	}

	tb := &hliveTB{TB: t}
	lab := newHLiveLab(tb, "/bin/sleep", src)
	if err := hliveCheckName(lab.vm); err != nil {
		t.Fatal(err)
	}
	if lab.initial != before {
		t.Errorf("copy hash:\n%s\nwant:\n%s", lab.initial, before)
	}
	for _, name := range []string{"disk.img", "aux.img", "hw.model", "machine.id", "config.json", "control.token"} {
		if _, err := os.Stat(filepath.Join(lab.vmDir, name)); err != nil {
			t.Errorf("copy lacks %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(src, runLockFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("source written: %v", err)
	}

	// A run that never prints a control socket, as when boot fails.
	lab.stopWait = time.Second
	cmd := exec.Command("/bin/sleep", "600")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r := &hliveRun{cmd: cmd, log: filepath.Join(t.TempDir(), "run.log"), done: make(chan struct{})}
	go func() { r.err = cmd.Wait(); close(r.done) }()
	lab.run = r

	tb.runCleanups()
	if !r.exited() {
		t.Error("cleanup left the run going")
	}
	if _, err := os.Stat(lab.root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("cleanup left %s: %v", lab.root, err)
	}
	if after, err := hliveHash(src, "disk.img", "aux.img"); err != nil || after != before {
		t.Errorf("source changed: %v\n%s", err, after)
	}
	if _, err := AcquireRunLock(src); err != nil {
		t.Errorf("cleanup did not release the source: %v", err)
	}
}

// hliveTB collects Cleanup functions so a test can run them early. It
// turns the cleanup's expected escalation error into a log line.
type hliveTB struct {
	testing.TB
	cleanups []func()
}

func (tb *hliveTB) Cleanup(f func())                  { tb.cleanups = append(tb.cleanups, f) }
func (tb *hliveTB) Errorf(format string, args ...any) { tb.Logf("Errorf: "+format, args...) }

func (tb *hliveTB) runCleanups() {
	for i := len(tb.cleanups) - 1; i >= 0; i-- {
		tb.cleanups[i]()
	}
	tb.cleanups = nil
}

// TestHLiveScripts checks that the live scripts use only commands and
// conditions the engine defines, so a typo fails here and not after a
// VM boot.
func TestHLiveScripts(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "script", "live", "*.txtar"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no live scripts")
	}
	e := (&hliveLab{}).engine()
	condRE := regexp.MustCompile(`^\[!?([A-Za-z0-9_-]+)(?::[^\]]*)?\]\s*`)
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		ar := txtar.Parse(data)
		names := map[string]bool{}
		for _, f := range ar.Files {
			names[f.Name] = true
		}
		for i, line := range strings.Split(string(ar.Comment), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			for {
				if m := condRE.FindStringSubmatch(line); m != nil {
					if _, ok := e.Conds[m[1]]; !ok {
						t.Errorf("%s:%d: unknown condition %q", file, i+1, m[1])
					}
					line = line[len(m[0]):]
					continue
				}
				if strings.HasPrefix(line, "!") || strings.HasPrefix(line, "?") {
					line = strings.TrimSpace(line[1:])
					continue
				}
				break
			}
			f := strings.Fields(line)
			if _, ok := e.Cmds[f[0]]; !ok {
				t.Errorf("%s:%d: unknown command %q", file, i+1, f[0])
			}
			if (f[0] == "control" || f[0] == "guest-sh") && len(f) == 2 && !names[f[1]] {
				t.Errorf("%s:%d: %s file %q not in archive", file, i+1, f[0], f[1])
			}
		}
		for _, f := range ar.Files {
			if strings.HasSuffix(f.Name, ".json") {
				var v map[string]any
				if err := json.Unmarshal(f.Data, &v); err != nil {
					t.Errorf("%s: %s: %v", file, f.Name, err)
				}
			}
		}
	}
}
