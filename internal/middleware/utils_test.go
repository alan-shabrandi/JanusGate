package middleware

import (
	"net/http/httptest"
	"testing"
)

func TestExtractClientIP(t *testing.T) {
	tests := []struct {
		name           string
		xForwardedFor  string
		xRealIP        string
		remoteAddr     string
		expectedClient string
	}{
		{
			name:           "X-Forwarded-For with multiple IPs",
			xForwardedFor:  "198.51.100.10, 203.0.113.20",
			remoteAddr:     "192.0.2.1:4321",
			expectedClient: "198.51.100.10",
		},
		{
			name:           "X-Forwarded-For with single IP",
			xForwardedFor:  " 198.51.100.10 ",
			remoteAddr:     "192.0.2.1:4321",
			expectedClient: "198.51.100.10",
		},
		{
			name:           "X-Real-IP fallback",
			xRealIP:        " 203.0.113.15 ",
			remoteAddr:     "192.0.2.1:4321",
			expectedClient: "203.0.113.15",
		},
		{
			name:           "RemoteAddr with valid host and port",
			remoteAddr:     "192.0.2.25:8080",
			expectedClient: "192.0.2.25",
		},
		{
			name:           "RemoteAddr with IPv6",
			remoteAddr:     "[2001:db8::1]:8080",
			expectedClient: "2001:db8::1",
		},
		{
			name:           "RemoteAddr with invalid format",
			remoteAddr:     "invalid-remote-address",
			expectedClient: "invalid-remote-address",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(
				"GET",
				"/test",
				nil,
			)

			req.Header.Set("X-Forwarded-For", tt.xForwardedFor)
			req.Header.Set("X-Real-IP", tt.xRealIP)
			req.RemoteAddr = tt.remoteAddr

			got := extractClientIP(req)

			if got != tt.expectedClient {
				t.Errorf(
					"expected client IP %q, got %q",
					tt.expectedClient,
					got,
				)
			}
		})
	}
}
