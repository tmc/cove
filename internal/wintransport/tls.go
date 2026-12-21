package wintransport

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultCertValidity is the lifetime of a newly generated per-VM TLS certificate.
	DefaultCertValidity = 365 * 24 * time.Hour

	// CertPinHexLen is the exact length of a hex-encoded SHA-256 certificate pin.
	CertPinHexLen = sha256.Size * 2
)

// GenerateSelfSignedCert mints an ECDSA P-256 self-signed server certificate
// and returns the PEM-encoded certificate, PEM-encoded private key, and the
// lowercase hex SHA-256 fingerprint of the leaf DER certificate.
func GenerateSelfSignedCert(commonName string, hosts []string, validFor time.Duration) (certPEM, keyPEM []byte, pinSHA256 string, err error) {
	if strings.TrimSpace(commonName) == "" {
		commonName = "cove-vm.local"
	}
	if validFor <= 0 {
		validFor = DefaultCertValidity
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, "", fmt.Errorf("generate tls key: %w", err)
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, nil, "", fmt.Errorf("generate tls serial: %w", err)
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   commonName,
			Organization: []string{"cove"},
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(validFor),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, h := range hosts {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, "", fmt.Errorf("create tls certificate: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, "", fmt.Errorf("marshal tls key: %w", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	sum := sha256.Sum256(der)
	return certPEM, keyPEM, hex.EncodeToString(sum[:]), nil
}

// CertFingerprintSHA256 parses a PEM-encoded certificate and returns the
// lowercase hex SHA-256 fingerprint of its leaf DER bytes.
func CertFingerprintSHA256(certPEM []byte) (string, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", errors.New("invalid certificate PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("parse certificate: %w", err)
	}
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:]), nil
}

// ValidateCertPin checks that pin is a 64-character hex SHA-256 digest and
// returns its canonical lowercase form.
func ValidateCertPin(pin string) (string, error) {
	pin = strings.TrimSpace(strings.ToLower(pin))
	if len(pin) != CertPinHexLen {
		return "", fmt.Errorf("certificate pin must be %d hex characters", CertPinHexLen)
	}
	if _, err := hex.DecodeString(pin); err != nil {
		return "", errors.New("certificate pin must be valid hex")
	}
	return pin, nil
}

// ServerTLSConfig builds a TLS 1.3 server configuration from PEM-encoded
// certificate and key material.
func ServerTLSConfig(certPEM, keyPEM []byte) (*tls.Config, error) {
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("load tls keypair: %w", err)
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{"h2", "http/1.1"},
	}, nil
}

// LoadServerTLSConfig loads a TLS 1.3 server configuration from cert and key files.
func LoadServerTLSConfig(certPath, keyPath string) (*tls.Config, error) {
	if strings.TrimSpace(certPath) == "" || strings.TrimSpace(keyPath) == "" {
		return nil, errors.New("tls cert and key file paths are required")
	}
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, fmt.Errorf("read tls cert: %w", err)
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, fmt.Errorf("read tls key: %w", err)
	}
	return ServerTLSConfig(certPEM, keyPEM)
}

// ClientTLSConfig builds a fail-closed TLS 1.3 client configuration that pins
// the exact SHA-256 fingerprint of the peer's leaf DER certificate and verifies
// certificate validity timestamps.
func ClientTLSConfig(pinSHA256 string) (*tls.Config, error) {
	pin, err := ValidateCertPin(pinSHA256)
	if err != nil {
		return nil, err
	}
	wantBytes := []byte(pin)
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		// Self-signed per-VM certificates are authenticated solely by exact
		// leaf SHA-256 pinning and validity window checks in VerifyPeerCertificate.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("tls peer presented no certificate")
			}
			cert, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return fmt.Errorf("parse peer certificate: %w", err)
			}
			sum := sha256.Sum256(cert.Raw)
			got := []byte(hex.EncodeToString(sum[:]))
			if subtle.ConstantTimeCompare(got, wantBytes) != 1 {
				return fmt.Errorf("tls certificate pin mismatch: got %.8s, want %.8s", got, wantBytes)
			}
			return checkValidity(cert, time.Now().UTC())
		},
	}, nil
}

func checkValidity(cert *x509.Certificate, now time.Time) error {
	if now.Before(cert.NotBefore) {
		return fmt.Errorf("tls certificate not yet valid: clock %s, valid from %s", now.Format(time.RFC3339), cert.NotBefore.Format(time.RFC3339))
	}
	if now.After(cert.NotAfter) {
		return fmt.Errorf("tls certificate expired: clock %s, valid until %s", now.Format(time.RFC3339), cert.NotAfter.Format(time.RFC3339))
	}
	return nil
}

// EnsureTLSCertFiles creates a pair only on first use. Replacing a damaged
// or expired pair would invalidate the pin already installed in the guest.
func EnsureTLSCertFiles(certPath, keyPath, commonName string, hosts []string) (certPEM, keyPEM []byte, pinSHA256 string, err error) {
	certPEM, errCert := os.ReadFile(certPath)
	keyPEM, errKey := os.ReadFile(keyPath)
	if os.IsNotExist(errCert) && os.IsNotExist(errKey) {
		return RotateTLSCertFiles(certPath, keyPath, commonName, hosts)
	}
	if errCert != nil {
		return nil, nil, "", fmt.Errorf("read tls certificate: %w", errCert)
	}
	if errKey != nil {
		return nil, nil, "", fmt.Errorf("read tls key: %w", errKey)
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, nil, "", fmt.Errorf("load tls keypair: %w", err)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, nil, "", fmt.Errorf("parse tls certificate: %w", err)
	}
	if err := checkValidity(cert, time.Now().UTC()); err != nil {
		return nil, nil, "", err
	}
	sum := sha256.Sum256(cert.Raw)
	return certPEM, keyPEM, hex.EncodeToString(sum[:]), nil
}

// RotateTLSCertFiles always generates a fresh per-VM TLS certificate and key
// and writes them atomically with mode 0600.
func RotateTLSCertFiles(certPath, keyPath, commonName string, hosts []string) (certPEM, keyPEM []byte, pinSHA256 string, err error) {
	certPEM, keyPEM, pinSHA256, err = GenerateSelfSignedCert(commonName, hosts, DefaultCertValidity)
	if err != nil {
		return nil, nil, "", err
	}
	if err := os.MkdirAll(filepath.Dir(certPath), 0o700); err != nil {
		return nil, nil, "", fmt.Errorf("create tls directory: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, nil, "", fmt.Errorf("create tls key directory: %w", err)
	}
	if err := writeFileAtomic(certPath, certPEM, 0o600); err != nil {
		return nil, nil, "", fmt.Errorf("write tls cert: %w", err)
	}
	if err := writeFileAtomic(keyPath, keyPEM, 0o600); err != nil {
		return nil, nil, "", fmt.Errorf("write tls key: %w", err)
	}
	return certPEM, keyPEM, pinSHA256, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".cove-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
