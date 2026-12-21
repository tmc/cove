package wintransport

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// AgentRole distinguishes the privileged SYSTEM daemon from the limited user agent.
type AgentRole string

const (
	AgentRoleDaemon AgentRole = "daemon"
	AgentRoleUser   AgentRole = "user"

	// RotationRequiredFile records that a cloned or forked VM still has
	// parent credentials baked into its guest disk and must rotate them
	// before simultaneous use.
	RotationRequiredFile = "credentials-rotation-required.json"
)

// AgentCredential holds the per-VM TLS certificate, key, pin, and Bearer token
// for one vz-agent role.
type AgentCredential struct {
	Role       AgentRole
	Token      string
	CertPEM    []byte
	KeyPEM     []byte
	CertSHA256 string
}

// AgentCredentials holds distinct credentials for the daemon and user agents.
type AgentCredentials struct {
	Daemon AgentCredential
	User   AgentCredential
}

// AgentTLSPaths returns the cert and key paths for role under <vmDir>/tls/.
func AgentTLSPaths(vmDir string, role AgentRole) (certPath, keyPath string) {
	tlsDir := filepath.Join(vmDir, "tls")
	prefix := "agent-daemon"
	if role == AgentRoleUser {
		prefix = "agent-user"
	}
	return filepath.Join(tlsDir, prefix+".crt"), filepath.Join(tlsDir, prefix+".key")
}

// AgentTokenPath returns the token path for role under <vmDir>/.
func AgentTokenPath(vmDir string, role AgentRole) string {
	if role == AgentRoleUser {
		return filepath.Join(vmDir, "agent-user.token")
	}
	return filepath.Join(vmDir, "agent-daemon.token")
}

// EnsureAgentCredentials loads or creates distinct daemon and user TLS
// certificates and Bearer tokens in <vmDir>/tls/.
func EnsureAgentCredentials(vmDir string) (*AgentCredentials, error) {
	daemon, err := ensureAgentRole(vmDir, AgentRoleDaemon, false)
	if err != nil {
		return nil, fmt.Errorf("daemon credentials: %w", err)
	}
	user, err := ensureAgentRole(vmDir, AgentRoleUser, false)
	if err != nil {
		return nil, fmt.Errorf("user credentials: %w", err)
	}
	if daemon.Token == user.Token {
		return nil, errors.New("daemon and user agent tokens must be distinct")
	}
	if daemon.CertSHA256 == user.CertSHA256 {
		return nil, errors.New("daemon and user agent certificates must be distinct")
	}
	return &AgentCredentials{Daemon: daemon, User: user}, nil
}

// RotateAgentCredentials mints fresh distinct daemon and user TLS certificates
// and Bearer tokens in <vmDir>/tls/.
func RotateAgentCredentials(vmDir string) (*AgentCredentials, error) {
	daemon, err := ensureAgentRole(vmDir, AgentRoleDaemon, true)
	if err != nil {
		return nil, fmt.Errorf("rotate daemon credentials: %w", err)
	}
	user, err := ensureAgentRole(vmDir, AgentRoleUser, true)
	if err != nil {
		return nil, fmt.Errorf("rotate user credentials: %w", err)
	}
	return &AgentCredentials{Daemon: daemon, User: user}, nil
}

// ReadAgentPin reads the leaf SHA-256 certificate pin for role from <vmDir>/tls/.
func ReadAgentPin(vmDir string, role AgentRole) (string, error) {
	certPath, _ := AgentTLSPaths(vmDir, role)
	data, err := os.ReadFile(certPath)
	if err != nil {
		return "", fmt.Errorf("read %s tls cert: %w", role, err)
	}
	return CertFingerprintSHA256(data)
}

func ensureAgentRole(vmDir string, role AgentRole, rotate bool) (AgentCredential, error) {
	certPath, keyPath := AgentTLSPaths(vmDir, role)
	tokPath := AgentTokenPath(vmDir, role)
	cn := "cove-vz-agent-" + string(role)
	hosts := []string{"127.0.0.1", "localhost", "vsock-guest", "vsock-guest-user", "cove-vm.local"}

	var (
		certPEM, keyPEM []byte
		pin, token      string
		err             error
	)
	if rotate {
		certPEM, keyPEM, pin, err = RotateTLSCertFiles(certPath, keyPath, cn, hosts)
		if err != nil {
			return AgentCredential{}, err
		}
		token, err = RotateTokenFile(tokPath)
		if err != nil {
			return AgentCredential{}, err
		}
	} else {
		certPEM, keyPEM, pin, err = EnsureTLSCertFiles(certPath, keyPath, cn, hosts)
		if err != nil {
			return AgentCredential{}, err
		}
		token, err = EnsureTokenFile(tokPath)
		if err != nil {
			return AgentCredential{}, err
		}
	}
	return AgentCredential{
		Role:       role,
		Token:      token,
		CertPEM:    certPEM,
		KeyPEM:     keyPEM,
		CertSHA256: pin,
	}, nil
}

// RotationRequired records that a cloned or forked Windows VM has fresh host
// credentials but its guest disk still contains the parent's baked-in secrets.
type RotationRequired struct {
	ParentVM         string    `json:"parent_vm"`
	ParentDisplayPin string    `json:"parent_display_pin,omitempty"`
	ParentDaemonPin  string    `json:"parent_daemon_pin,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	Reason           string    `json:"reason"`
}

// WriteRotationRequired writes <vmDir>/credentials-rotation-required.json.
func WriteRotationRequired(vmDir string, state RotationRequired) error {
	if state.CreatedAt.IsZero() {
		state.CreatedAt = time.Now().UTC()
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal rotation state: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(filepath.Join(vmDir, RotationRequiredFile), data, 0o600)
}

// ReadRotationRequired reads <vmDir>/credentials-rotation-required.json if present.
func ReadRotationRequired(vmDir string) (*RotationRequired, error) {
	path := filepath.Join(vmDir, RotationRequiredFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read rotation state: %w", err)
	}
	var state RotationRequired
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("parse rotation state: %w", err)
	}
	return &state, nil
}

// ClearRotationRequired removes <vmDir>/credentials-rotation-required.json.
func ClearRotationRequired(vmDir string) error {
	err := os.Remove(filepath.Join(vmDir, RotationRequiredFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
