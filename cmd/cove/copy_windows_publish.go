package main

import (
	"fmt"
	"strings"
)

const windowsCopyExistsExitCode = 17

func windowsCopyPublishScript(stage, dest string, overwrite bool) string {
	publish := "try { [IO.File]::Move($src,$dst) } catch { if ([IO.File]::Exists($dst) -or [IO.Directory]::Exists($dst)) { exit 17 }; throw }"
	if overwrite {
		publish = "if ([IO.File]::Exists($dst)) { [IO.File]::Replace($src,$dst,$null) } else { try { [IO.File]::Move($src,$dst) } catch { if ([IO.File]::Exists($dst)) { [IO.File]::Replace($src,$dst,$null) } else { throw } } }"
	}
	return fmt.Sprintf("$ErrorActionPreference='Stop'; $src='%s'; $dst='%s'; %s", psSingleQuote(stage), psSingleQuote(dest), publish)
}

func windowsCopyPublishError(guestPath string, overwrite bool, exitCode int, stderr []byte) error {
	if exitCode == 0 {
		return nil
	}
	if !overwrite && exitCode == windowsCopyExistsExitCode {
		return fmt.Errorf("destination %q already exists (use -f to overwrite)", guestPath)
	}
	return fmt.Errorf("cp publish: %s", strings.TrimSpace(string(stderr)))
}
