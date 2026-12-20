package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUploadFrameStatusHandling(t *testing.T) {
	tests := []struct {
		name         string
		statusCode   int
		headerKey    string
		headerVal    string
		wantErr      bool
		wantKeyframe bool
		errSubstring string
	}{
		{
			name:         "200 OK without keyframe",
			statusCode:   http.StatusOK,
			wantErr:      false,
			wantKeyframe: false,
		},
		{
			name:         "200 OK with keyframe request",
			statusCode:   http.StatusOK,
			headerKey:    "X-Need-Keyframe",
			headerVal:    "1",
			wantErr:      false,
			wantKeyframe: true,
		},
		{
			name:         "413 Payload Too Large rejected",
			statusCode:   http.StatusRequestEntityTooLarge,
			wantErr:      true,
			errSubstring: "status 413",
		},
		{
			name:         "503 Service Unavailable rejected",
			statusCode:   http.StatusServiceUnavailable,
			wantErr:      true,
			errSubstring: "status 503",
		},
		{
			name:         "400 Bad Request rejected",
			statusCode:   http.StatusBadRequest,
			wantErr:      true,
			errSubstring: "status 400",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.headerKey != "" {
					w.Header().Set(tc.headerKey, tc.headerVal)
				}
				w.WriteHeader(tc.statusCode)
			}))
			defer ts.Close()

			needKeyframe, err := uploadFrame(ts.Client(), ts.URL, "test-session", []byte("frame-data"), "image/jpeg")
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if tc.errSubstring != "" && !strings.Contains(err.Error(), tc.errSubstring) {
					t.Fatalf("err = %q, want substring %q", err.Error(), tc.errSubstring)
				}
			} else {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if needKeyframe != tc.wantKeyframe {
					t.Fatalf("needKeyframe = %v, want %v", needKeyframe, tc.wantKeyframe)
				}
			}
		})
	}
}
