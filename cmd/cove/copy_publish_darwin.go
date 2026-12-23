package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	agentstate "github.com/tmc/cove/internal/agent"
	"golang.org/x/sys/unix"
)

func publishCopy(stage, dest string, overwrite bool) error {
	flag := uint32(unix.RENAME_EXCL)
	if overwrite {
		info, err := os.Lstat(stage)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return os.Rename(stage, dest)
		}
		if _, err := os.Lstat(dest); err == nil {
			flag = unix.RENAME_SWAP
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	if err := unix.RenamexNp(stage, dest, flag); err != nil {
		return fmt.Errorf("publish %q: %w", dest, err)
	}
	return nil
}

func copyFileToHost(ctx context.Context, dest string, overwrite bool, copy func(string) error) error {
	f, err := os.CreateTemp(filepath.Dir(dest), ".cove-copy-*")
	if err != nil {
		return err
	}
	stage := f.Name()
	if err := f.Close(); err != nil {
		os.Remove(stage)
		return err
	}
	defer os.RemoveAll(stage)
	if err := copy(stage); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publishCopy(stage, dest, overwrite)
}

// copyDirectoryToHost extracts the uncompressed tar stream that copy writes
// into a staging directory beside dest and publishes it at dest. The
// stream comes from the guest, so it is extracted by agent.ExtractGuestDir,
// which creates only regular files and directories beneath the stage and
// reports the entries it skipped.
//
// copy receives a context that is canceled when extraction fails, so a
// guest that stops writing cannot hold the copy open.
func copyDirectoryToHost(ctx context.Context, dest string, overwrite bool, copy func(context.Context, io.Writer) error) (agentstate.CopyDirSkips, error) {
	var skips agentstate.CopyDirSkips
	copyCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".cove-copy-*")
	if err != nil {
		return skips, fmt.Errorf("stage host directory: %w", err)
	}
	defer os.RemoveAll(stage)
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		var err error
		skips, err = agentstate.ExtractGuestDir(stage, pr)
		if err != nil {
			err = fmt.Errorf("extract directory: %w", err)
		}
		pr.CloseWithError(err)
		if err != nil {
			cancel()
		}
		done <- err
	}()
	copyErr := copy(copyCtx, pw)
	pw.CloseWithError(copyErr)
	extractErr := <-done
	// Each side sees the other's error through the pipe; report the cause.
	if extractErr != nil && !errors.Is(extractErr, copyErr) {
		return skips, extractErr
	}
	if copyErr != nil {
		return skips, fmt.Errorf("stream directory: %w", copyErr)
	}
	if err := ctx.Err(); err != nil {
		return skips, err
	}
	if err := os.Chmod(stage, 0755); err != nil {
		return skips, err
	}
	return skips, publishCopy(stage, dest, overwrite)
}
