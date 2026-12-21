package main

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	"github.com/tmc/cove/internal/wintransport"
	"github.com/tmc/cove/proto/agentpbconnect"
)

const minAuthTokenLen = wintransport.MinTokenLen

func loadAuthTokenFile(path string) (string, error) {
	return wintransport.ReadTokenFile(path)
}

func validateAuthToken(token string) error {
	return wintransport.ValidateToken(token)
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

func resolveAgentTLSConfig(tcpAddr, certFile, keyFile string) (*tls.Config, error) {
	certFile = strings.TrimSpace(certFile)
	keyFile = strings.TrimSpace(keyFile)
	required := agentTLSRequired(tcpAddr)
	if !required && certFile == "" && keyFile == "" {
		return nil, nil
	}
	if certFile == "" || keyFile == "" {
		return nil, errors.New("TLS cert and key files required for Windows TCP listener: pass -tls-cert-file and -tls-key-file (or set VZ_AGENT_TLS_CERT_FILE and VZ_AGENT_TLS_KEY_FILE)")
	}
	return wintransport.LoadServerTLSConfig(certFile, keyFile)
}

func requireBearerAuth(token string, next http.Handler) http.Handler {
	return wintransport.RequireBearerAuth(token, next)
}

func newAgentHTTPHandler(mode, tcpAddr, authToken string) (http.Handler, error) {
	return newAgentHTTPHandlerWithTLS(mode, tcpAddr, authToken, false)
}

func newAgentHTTPHandlerWithTLS(mode, tcpAddr, authToken string, tlsEnabled bool) (http.Handler, error) {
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
	if tlsEnabled {
		return handler, nil
	}
	return h2c.NewHandler(handler, &http2.Server{}), nil
}
