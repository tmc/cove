// authorization.go — Native macOS privilege escalation via AuthorizationServices.
//
// This uses the Security framework to obtain an authorization reference and
// then launches a privileged tool with AuthorizationExecuteWithPrivileges.
// It avoids collecting the raw host admin password in app code.

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/tmc/apple/security"
	"golang.org/x/term"
)

var (
	authCreate      func(rights *security.AuthorizationRights, environment *security.AuthorizationEnvironment, flags uint32, authRef *uintptr) int32
	authExecute     func(authRef uintptr, pathToTool *byte, options uint32, arguments **byte, communicationsPipe *uintptr) int32
	authFree        func(authRef uintptr, flags uint32) int32
	authInitialized bool

	libcFread  func(buf uintptr, size uintptr, n uintptr, fp uintptr) uintptr
	libcFclose func(fp uintptr) int32
)

var (
	authCreateNoUITimeout      = 90 * time.Second
	authCreatePromptTimeout    = 15 * time.Minute
	authCreatePollInterval     = 500 * time.Millisecond
	authorizationPromptVisible = defaultAuthorizationPromptVisible
	authorizationStdinIsTTY    = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
)

func initAuthorizationServices() {
	if authInitialized {
		return
	}
	authInitialized = true

	authCreate = func(rights *security.AuthorizationRights, environment *security.AuthorizationEnvironment, flags uint32, authRef *uintptr) int32 {
		var ref security.AuthorizationRef
		status := security.AuthorizationCreate(
			rights,
			environment,
			security.AuthorizationFlags(flags),
			&ref,
		)
		if authRef != nil {
			*authRef = uintptr(ref)
		}
		return status
	}
	authFree = func(authRef uintptr, flags uint32) int32 {
		return security.AuthorizationFree(security.AuthorizationRef(authRef), security.AuthorizationFlags(flags))
	}

	// AuthorizationExecuteWithPrivileges is deprecated in the macOS SDK and
	// omitted from generated security bindings; resolve it from the already-
	// loaded Security.framework symbol table via RTLD_DEFAULT.
	if sym, err := purego.Dlsym(purego.RTLD_DEFAULT, "AuthorizationExecuteWithPrivileges"); err == nil && sym != 0 {
		purego.RegisterFunc(&authExecute, sym)
	}
	if sym, err := purego.Dlsym(purego.RTLD_DEFAULT, "fread"); err == nil && sym != 0 {
		purego.RegisterFunc(&libcFread, sym)
	}
	if sym, err := purego.Dlsym(purego.RTLD_DEFAULT, "fclose"); err == nil && sym != 0 {
		purego.RegisterFunc(&libcFclose, sym)
	}
}

const (
	kAuthorizationFlagDefaults           uint32  = uint32(security.KAuthorizationFlagDefaults)
	kAuthorizationFlagInteractionAllowed uint32  = uint32(security.KAuthorizationFlagInteractionAllowed)
	kAuthorizationFlagExtendRights       uint32  = uint32(security.KAuthorizationFlagExtendRights)
	kAuthorizationFlagPreAuthorize       uint32  = uint32(security.KAuthorizationFlagPreAuthorize)
	kAuthorizationFlagDestroyRights      uint32  = uint32(security.KAuthorizationFlagDestroyRights)
	kAuthorizationEmptyEnvironment       uintptr = 0
	errAuthorizationCanceled             int32   = -60006
	kAuthorizationRightExecute                   = "system.privilege.admin"
	kAuthorizationEnvironmentPrompt              = "prompt"
)

// PreWarm obtains the admin authorization right early so later provisioning
// work can reuse the OS credential cache.
func PreWarm() error {
	return preWarmAuthorization(elevationPrompt("Prepare to provision the VM disk."))
}

func preWarmAuthorization(prompt string) error {
	return runOffUIThread(func() error {
		authRef, err := createAuthorization(prompt)
		if err != nil {
			return err
		}
		authFree(authRef, kAuthorizationFlagDestroyRights)
		return nil
	})
}

// runElevatedManifestNative shows the native macOS authorization dialog and
// then re-execs cove with __elevated-op, which becomes root via setuid(0) and
// runs the typed manifest. The manifest content is hashed by the parent;
// the elevated child verifies the file still matches that hash before acting,
// closing the TOCTOU window where an attacker could swap manifest contents
// between staging and execution.
//
// The prompt argument is shown to the user inside the dialog body, after the
// SecurityAgent's own "<app> wants to make changes" line. Keep it short and
// action-oriented (one sentence). Name the affected VM when relevant so the
// user can tell what they are approving.
// ErrAuthorizationNoTTY is returned by runElevatedManifestNative when
// stdin is not a terminal. Callers can branch on this with errors.Is
// to fall back to sudo or surface a "run from a TTY" message without
// matching the literal error string.
var ErrAuthorizationNoTTY = errors.New("native authorization requires an interactive terminal")

// ErrAuthorizationOnUIThread is returned by runElevatedManifestNative
// when invoked from the AppKit main thread. The Security framework
// blocks waiting for the SecurityAgent dialog and would deadlock the
// UI; callers must dispatch to a worker goroutine.
var ErrAuthorizationOnUIThread = errors.New("native authorization on app UI thread")

func runElevatedManifestNative(manifestPath, sha256Hex, prompt string) error {
	if !authorizationStdinIsTTY() {
		return fmt.Errorf("%w; re-run the provisioning command with sudo", ErrAuthorizationNoTTY)
	}
	if onUIThread() {
		return fmt.Errorf("%w; run provisioning from a worker goroutine", ErrAuthorizationOnUIThread)
	}
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate cove binary for elevated exec: %w", err)
	}
	toolPath, err := syscall.BytePtrFromString(exePath)
	if err != nil {
		return fmt.Errorf("authorization tool path: %w", err)
	}
	subcmdArg, err := syscall.BytePtrFromString(elevatedOpArg)
	if err != nil {
		return fmt.Errorf("authorization subcmd arg: %w", err)
	}
	manifestArg, err := syscall.BytePtrFromString(manifestPath)
	if err != nil {
		return fmt.Errorf("authorization manifest path: %w", err)
	}
	hashArg, err := syscall.BytePtrFromString(sha256Hex)
	if err != nil {
		return fmt.Errorf("authorization manifest hash: %w", err)
	}

	argv := []*byte{subcmdArg, manifestArg, hashArg, nil}
	authRef, err := createAuthorization(prompt)
	if err != nil {
		return err
	}
	return executeAuthorizedTool(authRef, toolPath, argv)
}

// executeAuthorizedTool owns authRef even if the caller stops waiting.
func executeAuthorizedTool(authRef uintptr, toolPath *byte, argv []*byte) error {
	type executeResult struct {
		status int32
	}
	done := make(chan executeResult, 1)
	go func() {
		var commPipe uintptr
		status := authExecute(authRef, toolPath, 0, &argv[0], &commPipe)
		runtime.KeepAlive(toolPath)
		runtime.KeepAlive(argv)
		if commPipe != 0 && libcFread != nil {
			var buf [4096]byte
			for {
				n := libcFread(uintptr(unsafe.Pointer(&buf[0])), 1, uintptr(len(buf)), commPipe)
				if n == 0 {
					break
				}
				os.Stdout.Write(buf[:n])
			}
			if libcFclose != nil {
				libcFclose(commPipe)
			}
		}
		authFree(authRef, kAuthorizationFlagDestroyRights)
		done <- executeResult{status: status}
	}()

	ticker := time.NewTicker(authCreatePollInterval)
	defer ticker.Stop()
	start := time.Now()
	promptSeenAt := time.Time{}
	waitingForApprovalLogged := false
	for {
		select {
		case result := <-done:
			if result.status == errAuthorizationCanceled {
				return fmt.Errorf("interrupted: user cancelled authorization")
			}
			if result.status != 0 {
				return fmt.Errorf("AuthorizationExecuteWithPrivileges: status %d", result.status)
			}
			return nil
		case <-ticker.C:
			if authorizationPromptVisible() {
				if promptSeenAt.IsZero() {
					promptSeenAt = time.Now()
				}
				if !waitingForApprovalLogged {
					fmt.Fprintln(os.Stderr, "Waiting for macOS admin-password dialog approval...")
					waitingForApprovalLogged = true
				}
				if time.Since(promptSeenAt) > authCreatePromptTimeout {
					return fmt.Errorf("authorization execute dialog still pending after %s; approve or cancel the macOS prompt and retry", authCreatePromptTimeout)
				}
				continue
			}
			if time.Since(start) > authCreateNoUITimeout {
				return fmt.Errorf("AuthorizationExecuteWithPrivileges wedged after %s (likely authd/SecurityAgent unresponsive); try logging out and back in, or run the script manually as root", authCreateNoUITimeout)
			}
		}
	}
}

func createAuthorization(prompt string) (uintptr, error) {
	initAuthorizationServices()
	if authCreate == nil || authExecute == nil {
		return 0, fmt.Errorf("authorization services not available")
	}

	exePath, err := os.Executable()
	if err != nil {
		return 0, fmt.Errorf("locate cove binary for elevated exec: %w", err)
	}
	toolPath, err := syscall.BytePtrFromString(exePath)
	if err != nil {
		return 0, fmt.Errorf("authorization tool path: %w", err)
	}

	// authorizationItem.name is a C string (NUL-terminated): Security.framework
	// calls strlen() on it. A bare []byte conversion is NOT NUL-terminated and
	// causes SIGBUS when strlen walks past the buffer into unmapped pages.
	rightName, err := syscall.BytePtrFromString(kAuthorizationRightExecute)
	if err != nil {
		return 0, fmt.Errorf("authorization right name: %w", err)
	}
	envKey, err := syscall.BytePtrFromString(kAuthorizationEnvironmentPrompt)
	if err != nil {
		return 0, fmt.Errorf("authorization env key: %w", err)
	}

	// Build rights for the privileged tool itself.
	rightItem := security.AuthorizationItem{
		Name:        security.AuthorizationString(unsafe.Pointer(rightName)),
		ValueLength: uintptr(len(exePath)),
		Value:       unsafe.Pointer(toolPath),
	}
	rights := security.AuthorizationRights{Count: 1, Items: &rightItem}

	// Build environment with prompt text. The prompt value is a UTF-8 string
	// whose length excludes any terminator, per Security.framework docs.
	// Use BytePtrFromString to guarantee NUL-termination — Security.framework
	// has been observed calling strlen() on the value, which SIGBUSes when a
	// bare []byte runs up against an unmapped page.
	promptPtr, err := syscall.BytePtrFromString(prompt)
	if err != nil {
		return 0, fmt.Errorf("authorization prompt: %w", err)
	}
	promptItem := security.AuthorizationItem{
		Name:        security.AuthorizationString(unsafe.Pointer(envKey)),
		ValueLength: uintptr(len(prompt)),
		Value:       unsafe.Pointer(promptPtr),
	}
	env := security.AuthorizationEnvironment{Count: 1, Items: &promptItem}

	// AuthorizationCreate can wedge inside its XPC call to authd in some
	// states (observed: setItemSet → xpc_dictionary_set_data hanging
	// indefinitely with no SecurityAgent ever spawning). Watchdog the call
	// so a stuck authd does not freeze cove forever — surface a clear error
	// instead and let the caller fall back to a different elevation path.
	var authRef uintptr
	var status int32
	done := make(chan struct{})
	abandoned := make(chan struct{})
	defer close(abandoned)
	free := authFree
	go func() {
		status = authCreate(
			&rights,
			&env,
			kAuthorizationFlagInteractionAllowed|kAuthorizationFlagExtendRights|kAuthorizationFlagPreAuthorize,
			&authRef,
		)
		runtime.KeepAlive(&rights)
		runtime.KeepAlive(&env)
		runtime.KeepAlive(rightName)
		runtime.KeepAlive(envKey)
		select {
		case done <- struct{}{}:
		case <-abandoned:
			if status == 0 && authRef != 0 {
				free(authRef, kAuthorizationFlagDestroyRights)
			}
		}
	}()
	ticker := time.NewTicker(authCreatePollInterval)
	defer ticker.Stop()
	start := time.Now()
	promptSeenAt := time.Time{}
	waitingForApprovalLogged := false
	for {
		select {
		case <-done:
			goto authCreateDone
		case <-ticker.C:
			if authorizationPromptVisible() {
				if promptSeenAt.IsZero() {
					promptSeenAt = time.Now()
				}
				if !waitingForApprovalLogged {
					fmt.Fprintln(os.Stderr, "Waiting for macOS admin-password dialog approval...")
					waitingForApprovalLogged = true
				}
				if time.Since(promptSeenAt) > authCreatePromptTimeout {
					return 0, fmt.Errorf("authorization dialog still pending after %s; approve or cancel the macOS prompt and retry", authCreatePromptTimeout)
				}
				continue
			}
			if time.Since(start) > authCreateNoUITimeout {
				return 0, fmt.Errorf("AuthorizationCreate wedged after %s (likely authd/SecurityAgent unresponsive); try logging out and back in, or run the script manually as root", authCreateNoUITimeout)
			}
		}
	}
authCreateDone:
	if status == errAuthorizationCanceled {
		return 0, fmt.Errorf("interrupted: user cancelled authorization")
	}
	if status != 0 {
		return 0, fmt.Errorf("AuthorizationCreate: status %d", status)
	}
	return authRef, nil
}

func defaultAuthorizationPromptVisible() bool {
	for _, name := range []string{"SecurityAgent", "authorizationhost"} {
		if err := exec.Command("pgrep", "-x", name).Run(); err == nil {
			return true
		}
	}
	return false
}
