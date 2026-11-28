package checkpoint

import (
	"github.com/tmc/apple/x/apfs"
	"golang.org/x/sys/unix"
)

func cloneFile(src, dst string) error { return apfs.CloneFile(src, dst) }
func publish(src, dst string) error   { return unix.RenamexNp(src, dst, unix.RENAME_EXCL) }
