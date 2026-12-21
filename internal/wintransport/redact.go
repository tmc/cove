package wintransport

import (
	"context"
	"errors"
	"regexp"
	"strings"
)

var (
	rePEMPrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reBearerHeader  = regexp.MustCompile(`(?i)\bBearer\s+[^\s]+`)
	reTokenInURL    = regexp.MustCompile(`(https?://[^/\s"']+)/[0-9a-fA-F]{32,}\b`)
	reSecretKV      = regexp.MustCompile(`(?i)\b(pass|password|defaultpassword|token|secret|auth_token|guestpassword)(["'=:\s]+)([^\s,"'&}]+)`)
	reQuerySecret   = regexp.MustCompile(`(?i)([?&](?:token|auth|auth_token|access_token|bearer|password)=)([^&\s"']+)`)
)

// RedactText strips private keys, Bearer headers, tokenized URLs, query
// tokens, key-value secrets, and any explicitly supplied secret values from s.
func RedactText(s string, extraSecrets ...string) string {
	for _, sec := range extraSecrets {
		if len(sec) >= 4 {
			s = strings.ReplaceAll(s, sec, "REDACTED")
		}
	}
	s = rePEMPrivateKey.ReplaceAllString(s, "-----BEGIN PRIVATE KEY-----\nREDACTED\n-----END PRIVATE KEY-----")
	s = reBearerHeader.ReplaceAllString(s, "Bearer REDACTED")
	s = reTokenInURL.ReplaceAllString(s, "${1}/REDACTED")
	s = reQuerySecret.ReplaceAllString(s, "${1}REDACTED")
	s = reSecretKV.ReplaceAllString(s, "${1}${2}REDACTED")
	return s
}

// RedactError returns a new error with any secret material redacted from err.
func RedactError(err error, extraSecrets ...string) error {
	if err == nil {
		return nil
	}
	msg := RedactText(err.Error(), extraSecrets...)
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, cause) {
			return redactedContextError{msg, cause}
		}
	}
	return errors.New(msg)
}

type redactedContextError struct {
	msg   string
	cause error
}

func (e redactedContextError) Error() string { return e.msg }
func (e redactedContextError) Unwrap() error { return e.cause }
