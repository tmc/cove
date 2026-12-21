package main

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

const vzAgentArtifactLimit = 64 << 20

type vzAgentManifest struct {
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Size    int    `json:"size"`
	SHA256  string `json:"sha256"`
}

type vzAgentArtifact struct {
	manifest vzAgentManifest
	data     []byte
}

func loadVZAgentArtifact(path, version, digest string) (*vzAgentArtifact, error) {
	if version == "" || len(version) > 128 || strings.ContainsAny(version, "\r\n\x00") {
		return nil, fmt.Errorf("agent version must be a nonempty label of at most 128 bytes")
	}
	want, err := hex.DecodeString(digest)
	if err != nil || len(want) != sha256.Size {
		return nil, fmt.Errorf("agent sha256 must contain 64 hexadecimal digits")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open agent artifact: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat agent artifact: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > vzAgentArtifactLimit {
		return nil, fmt.Errorf("agent artifact must be a regular file of at most %d bytes", vzAgentArtifactLimit)
	}
	data, err := io.ReadAll(io.LimitReader(f, vzAgentArtifactLimit+1))
	if err != nil {
		return nil, fmt.Errorf("read agent artifact: %w", err)
	}
	if len(data) > vzAgentArtifactLimit {
		return nil, fmt.Errorf("agent artifact exceeds size limit")
	}
	sum := sha256.Sum256(data)
	if !bytes.Equal(sum[:], want) {
		return nil, fmt.Errorf("agent artifact sha256 mismatch")
	}
	exe, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("parse agent executable: %w", err)
	}
	defer exe.Close()
	if exe.Machine != pe.IMAGE_FILE_MACHINE_ARM64 || exe.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 || exe.Characteristics&pe.IMAGE_FILE_DLL != 0 {
		return nil, fmt.Errorf("agent artifact must be a Windows ARM64 executable")
	}
	if _, ok := exe.OptionalHeader.(*pe.OptionalHeader64); !ok {
		return nil, fmt.Errorf("agent artifact requires a PE32+ header")
	}
	return &vzAgentArtifact{
		manifest: vzAgentManifest{Version: version, OS: "windows", Arch: "arm64", Size: len(data), SHA256: hex.EncodeToString(sum[:])},
		data:     data,
	}, nil
}

func (s *vzDisplayServer) requireAgentArtifact(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return false
	}
	if s.agentArtifact == nil {
		http.Error(w, "no agent artifact configured", http.StatusNotFound)
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	return true
}

func (s *vzDisplayServer) handleAgentManifest(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgentArtifact(w, r) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet {
		json.NewEncoder(w).Encode(s.agentArtifact.manifest)
	}
}
