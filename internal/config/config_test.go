package config

import "testing"

func TestHasEnabledRateLimit(t *testing.T) {
	tests := []struct {
		name     string
		routes   []RouteConfig
		expected bool
	}{
		{
			name:     "no routes",
			routes:   nil,
			expected: false,
		},
		{
			name: "rate limit disabled",
			routes: []RouteConfig{
				{
					RateLimit: RateLimitConfig{
						Enabled:           false,
						RequestsPerSecond: 100,
					},
				},
			},
			expected: false,
		},
		{
			name: "rate limit enabled",
			routes: []RouteConfig{
				{
					RateLimit: RateLimitConfig{
						Enabled:           true,
						RequestsPerSecond: 100,
					},
				},
			},
			expected: true,
		},
		{
			name: "rate limit enabled with zero limit",
			routes: []RouteConfig{
				{
					RateLimit: RateLimitConfig{
						Enabled:           true,
						RequestsPerSecond: 0,
					},
				},
			},
			expected: false,
		},
		{
			name: "one route has rate limit enabled",
			routes: []RouteConfig{
				{
					RateLimit: RateLimitConfig{
						Enabled: false,
					},
				},
				{
					RateLimit: RateLimitConfig{
						Enabled:           true,
						RequestsPerSecond: 50,
					},
				},
			},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := HasEnabledRateLimit(tt.routes)

			if got != tt.expected {
				t.Errorf(
					"HasEnabledRateLimit() = %v, want %v",
					got,
					tt.expected,
				)
			}
		})
	}
}
