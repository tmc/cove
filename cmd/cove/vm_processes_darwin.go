package main

import (
	"context"
	"fmt"
	"time"

	"github.com/tmc/apple/x/libproc"
)

type darwinVMProcessCollector struct{}

func defaultVMProcessCollector() vmProcessCollector {
	return darwinVMProcessCollector{}
}

func ensureLibproc() error {
	_, err := libproc.ListAllPIDs()
	return err
}

// A native query cannot be canceled. Keep its slot until it returns, even if
// the caller has timed out, so retries cannot accumulate blocked workers.
var fileHolderQueries = make(chan struct{}, 1)

func openFileHolderPIDs(path string) ([]int, error) {
	return boundedFileHolders(path, 10*time.Second, fileHolderQueries, darwinFileHolders)
}

func boundedFileHolders(path string, timeout time.Duration, queries chan struct{}, query func(string) ([]int, error)) ([]int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return boundedFileHoldersContext(ctx, path, queries, query)
}

func openFileHolderPIDsContext(ctx context.Context, path string) ([]int, error) {
	return boundedFileHoldersContext(ctx, path, fileHolderQueries, darwinFileHolders)
}

func boundedFileHoldersContext(ctx context.Context, path string, queries chan struct{}, query func(string) ([]int, error)) ([]int, error) {
	if err := contextBudgetErr(ctx); err != nil {
		return nil, fmt.Errorf("file holder observation timed out or canceled; retained: %w", err)
	}
	select {
	case queries <- struct{}{}:
	default:
		return nil, fmt.Errorf("file holder observation is still pending; retained")
	}
	type result struct {
		pids []int
		err  error
	}
	ready := make(chan result, 1)
	go func() {
		if err := contextBudgetErr(ctx); err != nil {
			<-queries
			ready <- result{nil, err}
			return
		}
		pids, err := query(path)
		<-queries
		ready <- result{pids, err}
	}()
	select {
	case r := <-ready:
		if err := contextBudgetErr(ctx); err != nil {
			return nil, fmt.Errorf("file holder observation timed out or canceled; retained: %w", err)
		}
		return r.pids, r.err
	case <-ctx.Done():
		return nil, fmt.Errorf("file holder observation timed out or canceled; retained: %w", contextBudgetErr(ctx))
	}
}

func (darwinVMProcessCollector) CollectVMProcesses(baseDir string, knownVMs []vmProcessVMInfo) ([]vmProcessInfo, error) {
	pids, err := libproc.ListAllPIDs()
	if err != nil {
		return nil, fmt.Errorf("list process IDs: %w", err)
	}
	var procs []vmProcessInfo
	for _, pid := range pids {
		bsd, err := libproc.BSDInfo(pid)
		if err != nil {
			continue
		}
		command := darwinProcessCommand(pid, bsd)
		if !isVirtualizationVMProcess(command) {
			continue
		}
		proc := vmProcessInfo{
			PID:     pid,
			PPID:    int(bsd.PPID),
			Command: command,
		}
		paths, err := darwinOpenVnodePaths(int32(pid), int(bsd.NFiles))
		if err != nil {
			proc.OpenFilesErr = err
		}
		proc.OpenFiles = vmProcessOpenFiles(baseDir, knownVMs, paths)
		proc.VMDirs = vmDirsForOpenFiles(baseDir, knownVMs, proc.OpenFiles)
		if len(proc.VMDirs) > 0 {
			proc.Source = "open-files"
		}
		if len(proc.VMDirs) == 0 {
			if vm := vmProcessVMForOwnerPID(knownVMs, proc.PPID); vm != nil {
				proc.VMDirs = []string{vm.Path}
				proc.Source = "server-info"
			}
		}
		proc.Status = vmProcessStatus(proc.VMDirs)
		procs = append(procs, proc)
	}
	return procs, nil
}

func darwinFileHolders(path string) ([]int, error) {
	pids, err := libproc.ListPIDsByPath(libproc.AllPIDs, 0, path, libproc.ExcludeEvtOnly)
	if err != nil {
		return nil, fmt.Errorf("list file holders for %s: %w", path, err)
	}
	return pids, nil
}

func darwinProcessCommand(pid int, info libproc.ProcBSDInfo) string {
	path, _ := libproc.PIDPath(pid)
	name := info.Name
	if name == "" {
		name = info.Comm
	}
	switch {
	case path != "" && name != "":
		return path + " " + name
	case path != "":
		return path
	default:
		return name
	}
}

func darwinOpenVnodePaths(pid int32, _ int) ([]string, error) {
	fds, err := libproc.ListFDs(int(pid))
	if err != nil {
		return nil, fmt.Errorf("list open files for pid %d: %w", pid, err)
	}
	var paths []string
	for _, fd := range fds {
		if fd.Type != libproc.FDTypeVnode {
			continue
		}
		info, err := libproc.FDVnodePathInfo(int(pid), int(fd.FD))
		if err == nil && info.Path != "" {
			paths = append(paths, info.Path)
		}
	}
	return paths, nil
}
