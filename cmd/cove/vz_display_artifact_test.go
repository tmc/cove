package main

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testVZAgentPE(t *testing.T, machine uint16) []byte {
	t.Helper()
	var b bytes.Buffer
	dos := make([]byte, 64)
	copy(dos, "MZ")
	binary.LittleEndian.PutUint32(dos[60:], 64)
	b.Write(dos)
	b.WriteString("PE\x00\x00")
	for _, v := range []any{
		pe.FileHeader{Machine: machine, SizeOfOptionalHeader: uint16(binary.Size(pe.OptionalHeader64{})), Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE},
		pe.OptionalHeader64{Magic: 0x20b, NumberOfRvaAndSizes: 16},
	} {
		if err := binary.Write(&b, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	return b.Bytes()
}

func TestVZAgentArtifactValidation(t *testing.T) {
	valid := testVZAgentPE(t, pe.IMAGE_FILE_MACHINE_ARM64)
	for _, tt := range []struct {
		name, version, digest, want string
		data                        []byte
	}{
		{name: "valid", version: "test-1", data: valid},
		{name: "version missing", data: valid, want: "version"},
		{name: "version newline", version: "a\nb", data: valid, want: "version"},
		{name: "wrong hash", version: "test", data: valid, digest: strings.Repeat("0", 64), want: "mismatch"},
		{name: "invalid hash", version: "test", data: valid, digest: "xyz", want: "hexadecimal"},
		{name: "not executable", version: "test", data: []byte("not PE"), want: "parse"},
		{name: "wrong architecture", version: "test", data: testVZAgentPE(t, pe.IMAGE_FILE_MACHINE_AMD64), want: "ARM64"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "agent.exe")
			if err := os.WriteFile(path, tt.data, 0o600); err != nil {
				t.Fatal(err)
			}
			digest := tt.digest
			if digest == "" {
				sum := sha256.Sum256(tt.data)
				digest = hex.EncodeToString(sum[:])
			}
			artifact, err := loadVZAgentArtifact(path, tt.version, digest)
			if tt.want != "" {
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("error = %v, want %q", err, tt.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if artifact.manifest.SHA256 != digest || !bytes.Equal(artifact.data, tt.data) {
				t.Fatal("artifact does not match input")
			}
			if err := os.WriteFile(path, []byte("replacement"), 0o600); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(artifact.data, tt.data) {
				t.Fatal("source replacement changed pinned artifact")
			}
		})
	}
}

const testVZDisplayToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestVZAgentArtifactHTTP(t *testing.T) {
	data := testVZAgentPE(t, pe.IMAGE_FILE_MACHINE_ARM64)
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	s := newVZDisplayServer(testVZDisplayToken)
	s.agentArtifact = &vzAgentArtifact{manifest: vzAgentManifest{Version: "test", OS: "windows", Arch: "arm64", Size: len(data), SHA256: digest}, data: data}
	for _, tt := range []struct {
		name, method, path, token string
		status                    int
	}{
		{"binary", "GET", "/screen.exe", testVZDisplayToken, 200},
		{"manifest", "GET", "/agent.json", testVZDisplayToken, 200},
		{"head", "HEAD", "/screen.exe", testVZDisplayToken, 200},
		{"manifest head", "HEAD", "/agent.json", testVZDisplayToken, 200},
		{"post", "POST", "/screen.exe", testVZDisplayToken, 405},
		{"manifest post", "POST", "/agent.json", testVZDisplayToken, 405},
		{"wrong token", "GET", "/screen.exe", "wrong", 401},
		{"token in url path rejected", "GET", "/" + testVZDisplayToken + "/screen.exe", testVZDisplayToken, 404},
		{"unsafe updater removed", "GET", "/update.cmd", testVZDisplayToken, 404},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(tt.method, tt.path, nil)
			r.RemoteAddr = "192.168.64.2:1234"
			if tt.token != "" {
				r.Header.Set("Authorization", "Bearer "+tt.token)
			}
			s.handler().ServeHTTP(w, r)
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d", w.Code, tt.status)
			}
			if tt.status != http.StatusOK {
				return
			}
			if tt.method == "HEAD" {
				if w.Body.Len() != 0 {
					t.Fatal("HEAD returned body")
				}
				return
			}
			if tt.name == "binary" {
				if !bytes.Equal(w.Body.Bytes(), data) || w.Header().Get("X-File-SHA256") != digest {
					t.Fatal("binary mismatch")
				}
			} else {
				var manifest vzAgentManifest
				if err := json.Unmarshal(w.Body.Bytes(), &manifest); err != nil {
					t.Fatal(err)
				}
				if manifest != s.agentArtifact.manifest {
					t.Fatal("manifest mismatch")
				}
			}
		})
	}
	s.agentArtifact = nil
	for _, path := range []string{"/screen.exe", "/agent.json"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", path, nil)
		r.RemoteAddr = "192.168.64.2:1234"
		r.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		s.handler().ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("unconfigured artifact status = %d", w.Code)
		}
	}
}

func TestVZAgentArtifactFiles(t *testing.T) {
	for _, tt := range []struct{ name, want string }{
		{"missing", "open agent"},
		{"directory", "regular file"},
		{"oversized", "regular file"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "agent")
			switch tt.name {
			case "directory":
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			case "oversized":
				f, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Truncate(vzAgentArtifactLimit + 1); err != nil {
					f.Close()
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			}
			_, err := loadVZAgentArtifact(path, "test", strings.Repeat("0", 64))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}
