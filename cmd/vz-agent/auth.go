package main

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	"github.com/tmc/cove/proto/agentpbconnect"
)

const minAuthTokenLen = 32

func loadAuthTokenFile(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("auth token file path is empty")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read auth token file: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if err := validateAuthToken(token); err != nil {
		return "", fmt.Errorf("invalid auth token in %s: %w", path, err)
	}
	return token, nil
}

func validateAuthToken(token string) error {
	if len(token) < minAuthTokenLen {
		return fmt.Errorf("token must be at least %d characters", minAuthTokenLen)
	}
	for i := 0; i < len(token); i++ {
		if token[i] <= 0x20 || token[i] >= 0x7f {
			return errors.New("token contains whitespace or non-ASCII characters")
		}
	}
	return nil
}

func resolveAgentAuthToken(tcpAddr, tokenFile string) (string, error) {
	required := agentAuthRequired(tcpAddr)
	if !required && strings.TrimSpace(tokenFile) == "" {
		return "", nil
	}
	if strings.TrimSpace(tokenFile) == "" {
		return "", errors.New("auth token file required for TCP listener: pass -auth-token-file or set VZ_AGENT_AUTH_TOKEN_FILE")
	}
	return loadAuthTokenFile(tokenFile)
}

func requireBearerAuth(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token == "" {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		scheme, got, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func newAgentHTTPHandler(mode, tcpAddr, authToken string) (http.Handler, error) {
	mux := http.NewServeMux()
	switch mode {
	case "agent":
		path, handler := agentpbconnect.NewUserAgentHandler(newUserAgentServer())
		mux.Handle(path, handler)
	default:
		path, handler := agentpbconnect.NewAgentHandler(newAgentServer())
		mux.Handle(path, handler)
	}
	var handler http.Handler = mux
	if agentAuthRequired(tcpAddr) || authToken != "" {
		if err := validateAuthToken(authToken); err != nil {
			return nil, fmt.Errorf("agent auth required: %w", err)
		}
		handler = requireBearerAuth(authToken, handler)
	}
	return h2c.NewHandler(handler, &http2.Server{}), nil
}
