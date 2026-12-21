package windows

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	ToolsDirEnvVar    = "COVE_WINDOWS_TOOLS_DIR"
	ScreenToolEnvVar  = "COVE_WINDOWS_SCREEN"
	AgentToolEnvVar   = "COVE_WINDOWS_AGENT"
	AudioToolEnvVar   = "COVE_WINDOWS_AUDIO"
	GOPShimToolEnvVar = "COVE_WINDOWS_GOP_SHIM"
)

type ToolResolveOptions struct {
	ToolsDir       string
	ExecutablePath string
	CacheDir       string
	StateDir       string
	ScreenPath     string
	AgentPath      string
	AudioPath      string
	ShimPath       string
}

type ResolvedTools struct {
	SourceDir string
	Manifest  *ToolsManifest
	Screen    string
	Agent     string
	Audio     string
	Shim      string
}

func ResolveTools(opts ToolResolveOptions) (ResolvedTools, error) {
	var res ResolvedTools

	searchDirs := candidateToolDirs(opts)
	for _, dir := range searchDirs {
		if dir == "" {
			continue
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		manifestPath := filepath.Join(dir, ToolsManifestFileName)
		if _, err := os.Stat(manifestPath); err == nil {
			m, err := VerifyManifestDir(dir)
			if err != nil {
				return ResolvedTools{}, fmt.Errorf("verify windows tools in %s: %w", dir, err)
			}
			res.Manifest = m
			res.SourceDir = dir
			fillFromDir(&res, dir)
			break
		}
		fillFromDir(&res, dir)
		if res.SourceDir == "" && (res.Screen != "" || res.Agent != "" || res.Audio != "" || res.Shim != "") {
			res.SourceDir = dir
		}
	}

	applyOverride := func(target *string, explicit, envKey string) error {
		v := strings.TrimSpace(explicit)
		if v == "" {
			v = strings.TrimSpace(os.Getenv(envKey))
		}
		if v == "" {
			return nil
		}
		if err := validateExistingFile(v); err != nil {
			return fmt.Errorf("%s=%q: %w", envKey, v, err)
		}
		*target = v
		return nil
	}

	if err := applyOverride(&res.Screen, opts.ScreenPath, ScreenToolEnvVar); err != nil {
		return ResolvedTools{}, err
	}
	if err := applyOverride(&res.Agent, opts.AgentPath, AgentToolEnvVar); err != nil {
		return ResolvedTools{}, err
	}
	if err := applyOverride(&res.Audio, opts.AudioPath, AudioToolEnvVar); err != nil {
		return ResolvedTools{}, err
	}
	if err := applyOverride(&res.Shim, opts.ShimPath, GOPShimToolEnvVar); err != nil {
		return ResolvedTools{}, err
	}

	return res, nil
}

func candidateToolDirs(opts ToolResolveOptions) []string {
	var dirs []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		for _, existing := range dirs {
			if existing == d {
				return
			}
		}
		dirs = append(dirs, d)
	}

	add(opts.ToolsDir)
	add(os.Getenv(ToolsDirEnvVar))
	if opts.ExecutablePath != "" {
		exeDir := filepath.Dir(opts.ExecutablePath)
		add(filepath.Join(exeDir, "windows-tools"))
		add(filepath.Join(exeDir, "..", "share", "cove", "windows-tools"))
	}
	if opts.CacheDir != "" {
		add(filepath.Join(opts.CacheDir, "windows-tools"))
		add(opts.CacheDir)
	}
	if opts.StateDir != "" {
		add(filepath.Join(opts.StateDir, "windows-tools"))
	}
	return dirs
}

func fillFromDir(res *ResolvedTools, dir string) {
	pick := func(target *string, names ...string) {
		if *target != "" {
			return
		}
		for _, name := range names {
			p := filepath.Join(dir, name)
			if err := validateExistingFile(p); err == nil {
				*target = p
				return
			}
		}
	}
	pick(&res.Screen, "cove-screen.exe", "screen.exe")
	pick(&res.Agent, "vz-agent.exe", "vz-agent-windows-arm64.exe")
	pick(&res.Audio, "cove-audio.exe")
	pick(&res.Shim, "INSTALLED.EFI", "SHIM.EFI")
}

func validateExistingFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("is a directory")
	}
	if info.Size() == 0 {
		return fmt.Errorf("file is empty")
	}
	return nil
}
