package wintransport

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
)

const (
	// MinTokenLen is the minimum accepted length of a Bearer authentication token.
	MinTokenLen = 32

	// DefaultTokenBytes is the byte length of freshly generated tokens (256 bits).
	DefaultTokenBytes = 32
)

// GenerateToken returns a cryptographically random 64-character hex token.
func GenerateToken() (string, error) {
	var raw [DefaultTokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate auth token: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// ValidateToken verifies that token is at least MinTokenLen printable ASCII
// characters with no whitespace.
func ValidateToken(token string) error {
	if len(token) < MinTokenLen {
		return fmt.Errorf("token must be at least %d characters", MinTokenLen)
	}
	for i := 0; i < len(token); i++ {
		if token[i] <= 0x20 || token[i] >= 0x7f {
			return errors.New("token contains whitespace or non-ASCII characters")
		}
	}
	return nil
}

// ValidateHexToken verifies that token is at least MinTokenLen hexadecimal characters.
func ValidateHexToken(token string) error {
	if len(token) < MinTokenLen {
		return fmt.Errorf("token must be at least %d hex characters", MinTokenLen)
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return errors.New("token must contain only hex characters")
		}
	}
	return nil
}

// ReadTokenFile reads and validates a Bearer token from path.
func ReadTokenFile(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("token file path is empty")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read token file: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if err := ValidateToken(token); err != nil {
		return "", fmt.Errorf("invalid token in %s: %w", path, err)
	}
	return token, nil
}

// EnsureTokenFile reads an existing valid token from path or generates and
// writes a new 0600 token file if it does not exist.
func EnsureTokenFile(path string) (string, error) {
	if token, err := ReadTokenFile(path); err == nil {
		return token, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return RotateTokenFile(path)
}

// RotateTokenFile generates a fresh 256-bit hex token and writes it atomically
// to path with mode 0600.
func RotateTokenFile(path string) (string, error) {
	token, err := GenerateToken()
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(path, []byte(token+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("write token file: %w", err)
	}
	return token, nil
}

// RequireBearerAuth wraps next so every request must present a matching
// Authorization: Bearer <token> header and must not carry tokens in URL
// query parameters. It fails closed if token is invalid.
func RequireBearerAuth(token string, next http.Handler) http.Handler {
	valid := ValidateToken(token) == nil
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !valid {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if hasQueryToken(r) {
			http.Error(w, "token in URL query is forbidden", http.StatusBadRequest)
			return
		}
		scheme, got, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare([]byte(got), want) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func hasQueryToken(r *http.Request) bool {
	if r.URL == nil || r.URL.RawQuery == "" {
		return false
	}
	q := r.URL.Query()
	for k := range q {
		lk := strings.ToLower(k)
		if lk == "token" || lk == "auth" || lk == "auth_token" || lk == "access_token" || lk == "bearer" {
			return true
		}
	}
	return false
}

// BearerTransport returns an http.RoundTripper that injects an
// Authorization: Bearer header on every request and redacts tokens from errors.
func BearerTransport(base http.RoundTripper, token string) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &bearerRoundTripper{base: base, token: token}
}

type bearerRoundTripper struct {
	base  http.RoundTripper
	token string
}

func (t *bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+t.token)
	resp, err := t.base.RoundTrip(clone)
	if err != nil {
		return nil, RedactError(err, t.token)
	}
	return resp, nil
}
