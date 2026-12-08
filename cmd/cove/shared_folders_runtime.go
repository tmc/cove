package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmc/apple/dispatch"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
	"github.com/tmc/apple/objectivec"
	vz "github.com/tmc/apple/virtualization"

	"github.com/tmc/cove/internal/controlclient"
	"github.com/tmc/cove/internal/vmstate"
	controlpb "github.com/tmc/cove/proto/controlpb"
)

type sharedFolderRuntimeApplier struct {
	vm     vz.VZVirtualMachine
	queue  dispatch.Queue
	policy SandboxPolicy
}

type sharedFoldersRuntimeStatus = controlclient.SharedFoldersRuntimeStatus

func sharedFoldersDeviceMissingMessage() string {
	return "shared folders device not found (restart VM with the current cove runtime, using cove run -no-resume if needed, to pick up the shared-folders VirtioFS device)"
}

// newSharedFolderRuntimeApplier returns an applier for a running VM.
// It refuses to change shares when policy does not allow shared
// folders, whichever caller (socket, GUI toolbar, auto-mount) asks.
func newSharedFolderRuntimeApplier(vm vz.VZVirtualMachine, queue dispatch.Queue, policy SandboxPolicy) sharedFolderRuntimeApplier {
	return sharedFolderRuntimeApplier{vm: vm, queue: queue, policy: policy}
}

func (s *ControlServer) handleSharedFoldersRuntimeStatus() *controlpb.ControlResponse {
	status := s.sharedFoldersRuntimeStatus()
	data, _ := json.Marshal(status)
	return &controlpb.ControlResponse{
		Success: true,
		Data:    string(data),
		Result:  &controlpb.ControlResponse_Message{Message: &controlpb.MessageResponse{Message: status.Message}},
	}
}

func (s *ControlServer) sharedFoldersRuntimeStatus() sharedFoldersRuntimeStatus {
	s.mu.Lock()
	applier := newSharedFolderRuntimeApplier(s.vm, s.vmQueue, s.controlPolicy().sandbox)
	targetDir := s.effectiveVMDir()
	s.mu.Unlock()
	status := applier.Status()
	for _, f := range LoadSharedFolders(targetDir) {
		if _, err := os.Stat(f.Path); err != nil {
			status.AbsentPaths = append(status.AbsentPaths, f.Path)
		}
	}
	if len(status.AbsentPaths) > 0 && status.VirtioFS {
		status.Message += fmt.Sprintf(" (%d host path(s) temporarily absent)", len(status.AbsentPaths))
	}
	return status
}

func (s *ControlServer) handleSharedFoldersApply() *controlpb.ControlResponse {
	return s.handleSharedFoldersApplyMode(true)
}

func (s *ControlServer) handleSharedFoldersApplyMode(reconcileGuest bool) *controlpb.ControlResponse {
	folders := LoadSharedFolders(s.effectiveVMDir())
	applied, absent, changed, err := s.applySharedFoldersToRunningVMWithChanges(folders)
	if err != nil {
		return &controlpb.ControlResponse{Error: err.Error()}
	}

	mountRoot := defaultSharedFoldersMountRoot(s.effectiveVMDir())
	remountMsg := reconcileAppliedSharedFolders(reconcileGuest, changed, func(force bool) (bool, error) {
		return refreshSharedFoldersInGuest(s.effectiveVMDir(), mountRoot, defaultSharedFolderMountTimeouts(), force)
	})

	var msg string
	if len(absent) > 0 {
		absentDescs := make([]string, 0, len(absent))
		for _, f := range absent {
			absentDescs = append(absentDescs, fmt.Sprintf("%s (%s)", f.Tag, f.Path))
		}
		msg = fmt.Sprintf("applied %d shared folder(s) (%d temporarily absent: %s)%s", applied, len(absent), strings.Join(absentDescs, ", "), remountMsg)
	} else {
		msg = fmt.Sprintf("applied %d shared folder(s)%s", applied, remountMsg)
	}

	return &controlpb.ControlResponse{
		Success: true,
		Data:    msg,
		Result:  &controlpb.ControlResponse_Message{Message: &controlpb.MessageResponse{Message: msg}},
	}
}

func reconcileAppliedSharedFolders(enabled, changed bool, refresh func(bool) (bool, error)) string {
	if !enabled {
		return ""
	}
	return refreshAppliedSharedFolders(changed, refresh)
}

func refreshAppliedSharedFolders(changed bool, refresh func(bool) (bool, error)) string {
	mounted, err := refresh(changed)
	if err != nil {
		if strings.Contains(err.Error(), "guest agent unavailable") {
			return ""
		}
		return fmt.Sprintf("; guest remount warning: %v", err)
	}
	if mounted {
		return "; remounted in guest"
	}
	return ""
}

func (s *ControlServer) applySharedFoldersToRunningVM(folders []SharedFolderEntry) (int, error) {
	applied, _, err := s.applySharedFoldersToRunningVMWithAbsent(folders)
	return applied, err
}

func (s *ControlServer) applySharedFoldersToRunningVMWithAbsent(folders []SharedFolderEntry) (int, []SharedFolderEntry, error) {
	applied, absent, _, err := s.applySharedFoldersToRunningVMWithChanges(folders)
	return applied, absent, err
}

func (s *ControlServer) applySharedFoldersToRunningVMWithChanges(folders []SharedFolderEntry) (int, []SharedFolderEntry, bool, error) {
	s.mu.Lock()
	applier := newSharedFolderRuntimeApplier(s.vm, s.vmQueue, s.controlPolicy().sandbox)
	s.mu.Unlock()
	return applier.ApplyWithChanges(folders)
}

func (a sharedFolderRuntimeApplier) Apply(folders []SharedFolderEntry) (int, error) {
	applied, _, err := a.ApplyWithAbsent(folders)
	return applied, err
}

func (a sharedFolderRuntimeApplier) ApplyWithAbsent(folders []SharedFolderEntry) (int, []SharedFolderEntry, error) {
	applied, absent, _, err := a.ApplyWithChanges(folders)
	return applied, absent, err
}

func (a sharedFolderRuntimeApplier) ApplyWithChanges(folders []SharedFolderEntry) (int, []SharedFolderEntry, bool, error) {
	if !a.policy.AllowsSharedFolders() {
		return 0, nil, false, fmt.Errorf("shared folders not permitted under -sandbox-level %s", a.policy.Level)
	}
	if a.vm.ID == 0 {
		return 0, nil, false, fmt.Errorf("vm not initialized")
	}
	if a.queue.Handle() == 0 {
		return 0, nil, false, fmt.Errorf("vm queue not initialized")
	}

	var (
		applied       int
		absentFolders []SharedFolderEntry
		applyErr      error
		changed       bool
	)

	DispatchSync(uintptr(a.queue.Handle()), func() {
		state := vz.VZVirtualMachineState(a.vm.State())
		if state != vz.VZVirtualMachineStateRunning && state != vz.VZVirtualMachineStatePaused {
			applyErr = fmt.Errorf("vm not running (state=%s)", vmstate.Label(state))
			return
		}

		devices := a.vm.DirectorySharingDevices()
		if len(devices) == 0 {
			applyErr = fmt.Errorf("no directory sharing devices configured")
			return
		}

		var device vz.VZVirtioFileSystemDevice
		for _, d := range devices {
			dev := vz.VZVirtioFileSystemDeviceFromID(d.ID)
			if dev.Tag() == SharedFoldersVirtioFSTag {
				device = dev
				break
			}
		}
		if device.ID == 0 {
			applyErr = fmt.Errorf("%s", sharedFoldersDeviceMissingMessage())
			return
		}

		present := make([]SharedFolderEntry, 0, len(folders))
		for _, f := range folders {
			if _, err := os.Stat(f.Path); err != nil {
				absentFolders = append(absentFolders, f)
				continue
			}
			present = append(present, f)
		}
		if sharedFolderNativeShareMatches(device.Share(), present) {
			applied = len(present)
			return
		}

		keys := make([]objectivec.IObject, 0, len(present))
		values := make([]objectivec.IObject, 0, len(present))
		for _, f := range present {
			url := foundation.NewURLFileURLWithPath(f.Path)
			url.Retain()
			sharedDir := vz.NewSharedDirectoryWithURLReadOnly(url, f.ReadOnly)
			objc.Send[objc.ID](sharedDir.ID, objc.Sel("retain"))

			nsKey := objc.String(f.Tag)
			keys = append(keys, objectivec.ObjectFromID(nsKey))
			values = append(values, objectivec.ObjectFromID(sharedDir.ID))
		}

		if len(keys) == 0 {
			emptyDict := foundation.NewNSDictionary()
			emptyShare := vz.NewMultipleDirectoryShareWithDirectories(&emptyDict)
			device.SetShare(&emptyShare.VZDirectoryShare)
			changed = true
			applied = 0
			return
		}

		dict := newDictFromSlices(values, keys)
		share := vz.NewMultipleDirectoryShareWithDirectories(&dict)
		device.SetShare(&share.VZDirectoryShare)
		changed = true
		applied = len(keys)
	})

	if applyErr != nil {
		return 0, nil, false, applyErr
	}
	return applied, absentFolders, changed, nil
}

func sharedFolderNativeShareMatches(share vz.IVZDirectoryShare, folders []SharedFolderEntry) bool {
	if share == nil || share.GetID() == 0 || !objc.Send[bool](share.GetID(), objc.Sel("isKindOfClass:"), objc.GetClass("VZMultipleDirectoryShare")) {
		return false
	}
	dirs := vz.VZMultipleDirectoryShareFromID(share.GetID()).Directories()
	if dirs.Count() != uint(len(folders)) {
		return false
	}
	seen := make(map[string]bool, len(folders))
	for _, f := range folders {
		if seen[f.Tag] {
			return false
		}
		seen[f.Tag] = true
		entry := dirs.ObjectForKey(objectivec.ObjectFromID(objc.String(f.Tag)))
		if entry == nil || entry.GetID() == 0 {
			return false
		}
		dir := vz.VZSharedDirectoryFromID(entry.GetID())
		if dir.IsReadOnly() != f.ReadOnly || !sharedFolderSameHostPath(dir.URL().Path(), f.Path) {
			return false
		}
	}
	return true
}

func sharedFolderSameHostPath(a, b string) bool {
	canonical := func(path string) (string, error) {
		path, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(path)
	}
	a, err := canonical(a)
	if err != nil {
		return false
	}
	b, err = canonical(b)
	return err == nil && a == b
}

func (a sharedFolderRuntimeApplier) Status() sharedFoldersRuntimeStatus {
	if a.vm.ID == 0 {
		return sharedFoldersRuntimeStatus{Message: "no live VM connected"}
	}
	if a.queue.Handle() == 0 {
		return sharedFoldersRuntimeStatus{Message: "vm queue not initialized"}
	}

	status := sharedFoldersRuntimeStatus{}
	DispatchSync(uintptr(a.queue.Handle()), func() {
		state := vz.VZVirtualMachineState(a.vm.State())
		status.State = vmstate.Label(state)
		status.Running = state == vz.VZVirtualMachineStateRunning || state == vz.VZVirtualMachineStatePaused
		if !status.Running {
			status.Message = fmt.Sprintf("vm not running (state=%s)", status.State)
			return
		}

		devices := a.vm.DirectorySharingDevices()
		if len(devices) == 0 {
			status.Message = "no directory sharing devices configured"
			return
		}
		for _, d := range devices {
			dev := vz.VZVirtioFileSystemDeviceFromID(d.ID)
			if dev.Tag() == SharedFoldersVirtioFSTag {
				status.VirtioFS = true
				status.Message = "shared folders VirtioFS device present"
				return
			}
		}
		status.Message = sharedFoldersDeviceMissingMessage()
	})
	return status
}
