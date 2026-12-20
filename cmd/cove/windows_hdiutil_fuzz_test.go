package main

import (
	"errors"
	"strings"
	"testing"
)

func FuzzParseHdiutilAttachOutput(f *testing.F) {
	seeds := []string{
		"",
		"\n\t\n",
		"garbage line\n",
		"/dev/disk7          \tGUID_partition_scheme        \t\n/dev/disk7s1        \tEFI                          \t/Volumes/EFI\n/dev/disk7s2        \tWindows_FAT_32               \t/Volumes/MYUSB\n",
		"/dev/disk9          \tGUID_partition_scheme        \t\n/dev/disk9s1        \tWindows_FAT_32               \t\n",
		"/dev/disk5          \tGUID_partition_scheme        \t\n/dev/disk5s2        \tWindows_FAT_32               \t/private/somewhere\n",
		"/dev/disk4\t\t/Volumes/CCCOMA_X64FRE_EN-US_DV9\n",
		"/dev/disk\t\t/Volumes/A\n",
		"/dev/disk12s1\tApple_HFS\t/Volumes/OnlySlice\n",
		"/dev/disk12\tGUID_partition_scheme\t/Volumes/With Spaces 1\t/Volumes/ExtraTab\n",
		"hdiutil: attach failed - image not recognized\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, output string) {
		dev, mount, err := parseHdiutilAttachOutput(output)
		if err != nil {
			if !errors.Is(err, ErrHdiutilNoDevice) && !errors.Is(err, ErrHdiutilNoMountPoint) {
				t.Fatalf("unexpected error type %v for output %q", err, output)
			}
			if dev != "" || mount != "" {
				t.Fatalf("non-empty return (%q, %q) with err %v", dev, mount, err)
			}
			return
		}
		if !strings.HasPrefix(dev, "/dev/disk") {
			t.Fatalf("accepted non-disk device %q", dev)
		}
		if strings.Contains(dev[len("/dev/disk"):], "s") {
			t.Fatalf("returned partition slice %q instead of whole disk", dev)
		}
		if !strings.HasPrefix(mount, "/Volumes/") {
			t.Fatalf("accepted non-/Volumes mount %q", mount)
		}
	})
}
