package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func installVZExport(ctx context.Context, root *os.Root, name string, src io.Reader, size int64, digest string) error {
	if !filepath.IsLocal(name) || filepath.Clean(name) == "." {
		return fmt.Errorf("invalid export name")
	}
	if size < 0 || size > vzMaxFileTransfer {
		return fmt.Errorf("invalid export size")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return fmt.Errorf("create export directory: %w", err)
	}
	dir, err := root.OpenRoot(filepath.Dir(name))
	if err != nil {
		return fmt.Errorf("open export directory: %w", err)
	}
	defer dir.Close()
	temp := ".cove-pull-" + rand.Text()
	f, err := dir.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create export temporary file: %w", err)
	}
	defer dir.Remove(temp)
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(vzExportReader{ctx, src}, size+1))
	if err != nil {
		return fmt.Errorf("copy export: %w", err)
	}
	if n != size || fmt.Sprintf("%x", h.Sum(nil)) != digest {
		return fmt.Errorf("export size or digest mismatch")
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync export: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close export: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := dir.Rename(temp, filepath.Base(name)); err != nil {
		return fmt.Errorf("install export: %w", err)
	}
	return nil
}

type vzExportReader struct {
	ctx context.Context
	src io.Reader
}

func (r vzExportReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}
