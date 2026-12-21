package wintransport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	// EndpointConfigVersion is the current schema version for EndpointConfig.
	EndpointConfigVersion = 1

	// DisplayEndpointFile is the host-side filename in <vmDir>.
	DisplayEndpointFile = "display-endpoint.json"

	// GuestDisplayEndpointFile is the guest-side filename in C:\Cove.
	GuestDisplayEndpointFile = "ENDPOINT.JSON"

	maxEndpointConfigBytes = 8192
)

// EndpointConfig describes an authenticated, certificate-pinned HTTPS endpoint
// for Windows guest-to-host display and audio streams.
type EndpointConfig struct {
	Version    int    `json:"version"`
	URL        string `json:"url"`
	Token      string `json:"token"`
	CertSHA256 string `json:"cert_sha256"`
	Generation int    `json:"generation"`
}

// Validate checks that c is a well-formed, pinned HTTPS endpoint with no token
// embedded in its URL.
func (c EndpointConfig) Validate() error {
	if c.Version != EndpointConfigVersion {
		return fmt.Errorf("unsupported endpoint config version %d", c.Version)
	}
	u, err := url.Parse(strings.TrimSpace(c.URL))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return errors.New("endpoint url must be https with a host and no userinfo")
	}
	if u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(c.URL, "?#%") {
		return errors.New("endpoint url must not contain query, fragment, or percent encoding")
	}
	if p := strings.Trim(u.Path, "/"); p != "" {
		return errors.New("endpoint url must not contain a token or path segment")
	}
	if err := ValidateHexToken(c.Token); err != nil {
		return fmt.Errorf("endpoint token: %w", err)
	}
	if _, err := ValidateCertPin(c.CertSHA256); err != nil {
		return fmt.Errorf("endpoint cert_sha256: %w", err)
	}
	if c.Generation < 1 {
		return errors.New("endpoint generation must be >= 1")
	}
	return nil
}

// BaseURL returns the normalized HTTPS origin without trailing slash.
func (c EndpointConfig) BaseURL() string {
	return strings.TrimRight(strings.TrimSpace(c.URL), "/")
}

// NewHTTPClient returns an *http.Client configured with TLS 1.3 certificate
// pinning and Authorization: Bearer header injection for this endpoint.
func (c EndpointConfig) NewHTTPClient(base *http.Transport) (*http.Client, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	tlsCfg, err := ClientTLSConfig(c.CertSHA256)
	if err != nil {
		return nil, err
	}
	var tr *http.Transport
	if base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.TLSClientConfig = tlsCfg
	return &http.Client{
		Transport:     BearerTransport(tr, c.Token),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// WriteEndpointConfig atomically writes cfg as 0600 JSON to path.
func WriteEndpointConfig(path string, cfg EndpointConfig) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	cfg.URL = cfg.BaseURL()
	cfg.CertSHA256 = strings.ToLower(strings.TrimSpace(cfg.CertSHA256))
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal endpoint config: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(path, data, 0o600)
}

// ReadEndpointConfig reads and validates an EndpointConfig from path.
func ReadEndpointConfig(path string) (EndpointConfig, error) {
	f, err := os.Open(path)
	if err != nil {
		return EndpointConfig{}, fmt.Errorf("open endpoint config: %w", err)
	}
	defer f.Close()
	return readEndpointConfigFromFile(f)
}

// ReadEndpointConfigRoot reads and validates name inside root, verifying that
// it is a regular file within size limits.
func ReadEndpointConfigRoot(root *os.Root, name string) (EndpointConfig, error) {
	if root == nil {
		return EndpointConfig{}, errors.New("endpoint root unavailable")
	}
	f, err := root.Open(name)
	if err != nil {
		return EndpointConfig{}, fmt.Errorf("open %s: %w", name, err)
	}
	defer f.Close()
	return readEndpointConfigFromFile(f)
}

func readEndpointConfigFromFile(f *os.File) (EndpointConfig, error) {
	info, err := f.Stat()
	if err != nil {
		return EndpointConfig{}, fmt.Errorf("stat endpoint config: %w", err)
	}
	if !info.Mode().IsRegular() {
		return EndpointConfig{}, errors.New("endpoint config must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxEndpointConfigBytes+1))
	if err != nil {
		return EndpointConfig{}, fmt.Errorf("read endpoint config: %w", err)
	}
	if len(data) > maxEndpointConfigBytes {
		return EndpointConfig{}, errors.New("endpoint config exceeds size limit")
	}
	var cfg EndpointConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return EndpointConfig{}, fmt.Errorf("parse endpoint config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return EndpointConfig{}, err
	}
	cfg.URL = cfg.BaseURL()
	cfg.CertSHA256 = strings.ToLower(strings.TrimSpace(cfg.CertSHA256))
	return cfg, nil
}

// DisplayTLSPaths returns the host certificate and private key paths for the
// Windows VZ display server in vmDir.
func DisplayTLSPaths(vmDir string) (certPath, keyPath string) {
	tlsDir := filepath.Join(vmDir, "tls")
	return filepath.Join(tlsDir, "display.crt"), filepath.Join(tlsDir, "display.key")
}

// DisplayEndpointPath returns <vmDir>/display-endpoint.json.
func DisplayEndpointPath(vmDir string) string {
	return filepath.Join(vmDir, DisplayEndpointFile)
}

// EnsureDisplayEndpoint loads or creates the per-VM display TLS cert/key and
// EndpointConfig in vmDir for listenURL (e.g. "https://192.168.64.1:49191").
func EnsureDisplayEndpoint(vmDir, listenURL string) (EndpointConfig, []byte, []byte, error) {
	certPath, keyPath := DisplayTLSPaths(vmDir)
	hosts := displayCertHosts(listenURL)
	certPEM, keyPEM, pin, err := EnsureTLSCertFiles(certPath, keyPath, "cove-vz-display", hosts)
	if err != nil {
		return EndpointConfig{}, nil, nil, err
	}
	epPath := DisplayEndpointPath(vmDir)
	if existing, err := ReadEndpointConfig(epPath); err == nil && existing.CertSHA256 == pin {
		if existing.URL != strings.TrimRight(listenURL, "/") {
			existing.URL = strings.TrimRight(listenURL, "/")
			if err := WriteEndpointConfig(epPath, existing); err != nil {
				return EndpointConfig{}, nil, nil, err
			}
		}
		return existing, certPEM, keyPEM, nil
	}
	token, err := GenerateToken()
	if err != nil {
		return EndpointConfig{}, nil, nil, err
	}
	cfg := EndpointConfig{
		Version:    EndpointConfigVersion,
		URL:        strings.TrimRight(listenURL, "/"),
		Token:      token,
		CertSHA256: pin,
		Generation: 1,
	}
	if err := WriteEndpointConfig(epPath, cfg); err != nil {
		return EndpointConfig{}, nil, nil, err
	}
	return cfg, certPEM, keyPEM, nil
}

// RotateDisplayEndpoint mints a new TLS cert/key, new 256-bit Bearer token,
// and increments the generation in <vmDir>/display-endpoint.json.
func RotateDisplayEndpoint(vmDir, listenURL string) (EndpointConfig, []byte, []byte, error) {
	epPath := DisplayEndpointPath(vmDir)
	gen := 1
	if prev, err := ReadEndpointConfig(epPath); err == nil && prev.Generation >= 1 {
		gen = prev.Generation + 1
	}
	certPath, keyPath := DisplayTLSPaths(vmDir)
	hosts := displayCertHosts(listenURL)
	certPEM, keyPEM, pin, err := RotateTLSCertFiles(certPath, keyPath, "cove-vz-display", hosts)
	if err != nil {
		return EndpointConfig{}, nil, nil, err
	}
	token, err := GenerateToken()
	if err != nil {
		return EndpointConfig{}, nil, nil, err
	}
	cfg := EndpointConfig{
		Version:    EndpointConfigVersion,
		URL:        strings.TrimRight(listenURL, "/"),
		Token:      token,
		CertSHA256: pin,
		Generation: gen,
	}
	if err := WriteEndpointConfig(epPath, cfg); err != nil {
		return EndpointConfig{}, nil, nil, err
	}
	return cfg, certPEM, keyPEM, nil
}

func displayCertHosts(listenURL string) []string {
	hosts := []string{"127.0.0.1", "192.168.64.1", "localhost", "vz-display.cove.local"}
	if u, err := url.Parse(listenURL); err == nil && u.Hostname() != "" {
		hosts = append(hosts, u.Hostname())
	}
	return hosts
}
