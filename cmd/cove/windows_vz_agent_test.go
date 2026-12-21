package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func generateTestSelfSignedCert(t *testing.T) (tls.Certificate, []byte, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "cove-windows-agent"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	return tlsCert, certPEM, hex.EncodeToString(sum[:])
}

func TestWindowsVZCTLVMDetection(t *testing.T) {
	vzDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(vzDir, "windows-disk.img"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if !windowsVZCTLVM(vzDir) {
		t.Fatal("windowsVZCTLVM(vzDir) = false, want true")
	}

	qemuDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(qemuDir, "windows.qcow2"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if windowsVZCTLVM(qemuDir) {
		t.Fatal("windowsVZCTLVM(qemuDir) = true, want false")
	}
}

func TestLoadWindowsVZAgentTokenAndCertPin(t *testing.T) {
	dir := t.TempDir()
	if _, err := loadWindowsVZAgentToken(dir, "daemon"); err == nil {
		t.Fatal("missing token should fail closed")
	}
	if err := os.WriteFile(windowsVZAgentTokenPath(dir, "daemon"), []byte("short"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadWindowsVZAgentToken(dir, "daemon"); err == nil {
		t.Fatal("short token should fail closed")
	}
	wantToken := strings.Repeat("a", 64)
	if err := os.WriteFile(windowsVZAgentTokenPath(dir, "daemon"), []byte(wantToken+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gotToken, err := loadWindowsVZAgentToken(dir, "daemon")
	if err != nil || gotToken != wantToken {
		t.Fatalf("loadWindowsVZAgentToken = (%q, %v), want %q", gotToken, err, wantToken)
	}

	_, certPEM, wantPin := generateTestSelfSignedCert(t)
	certPath := windowsVZAgentCertPath(dir, "daemon")
	if err := os.MkdirAll(filepath.Dir(certPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	gotPin, err := loadWindowsVZAgentCertPin(dir, "daemon")
	if err != nil || gotPin != wantPin {
		t.Fatalf("loadWindowsVZAgentCertPin = (%q, %v), want %q", gotPin, err, wantPin)
	}
}

func TestWrapPinnedTLSDialerAcceptsMatchAndRejectsMismatch(t *testing.T) {
	srvCert, _, goodPin := generateTestSelfSignedCert(t)
	_, _, wrongPin := generateTestSelfSignedCert(t)

	lis, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{srvCert},
		NextProtos:   []string{"h2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lis.Close()

	go func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.(*tls.Conn).Handshake()
			}(c)
		}
	}()

	rawDial := func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", lis.Addr().String())
	}

	goodDial, err := wrapPinnedTLSDialer(rawDial, goodPin)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := goodDial(context.Background())
	if err != nil {
		t.Fatalf("goodPin dial failed: %v", err)
	}
	conn.Close()

	badDial, err := wrapPinnedTLSDialer(rawDial, wrongPin)
	if err != nil {
		t.Fatal(err)
	}
	if conn, err := badDial(context.Background()); err == nil {
		conn.Close()
		t.Fatal("wrongPin dial succeeded, want pin mismatch error")
	}
}
