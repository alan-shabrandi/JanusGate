package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"janusgate/internal/config"
)

func TestInitializeRateLimiterWithoutRedis(t *testing.T) {
	tests := []struct {
		name   string
		routes []config.RouteConfig
	}{
		{
			name:   "no routes",
			routes: nil,
		},
		{
			name: "rate limiting disabled",
			routes: []config.RouteConfig{
				{
					ID: "public-service",
					RateLimit: config.RateLimitConfig{
						Enabled:           false,
						RequestsPerSecond: 100,
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limiter, err := initializeRateLimiter(
				config.RedisConfig{
					Addr: "127.0.0.1:0",
				},
				tt.routes,
			)

			if err != nil {
				t.Fatalf(
					"expected successful initialization without Redis: %v",
					err,
				)
			}

			defer func() {
				if err := limiter.Close(); err != nil {
					t.Errorf("failed to close limiter: %v", err)
				}
			}()

			_, _, err = limiter.Allow(
				context.Background(),
				"test-client",
				10,
				time.Second,
			)

			if err == nil {
				t.Fatal("expected limiter to remain uninitialized")
			}

			if !strings.Contains(err.Error(), "not initialized") {
				t.Fatalf(
					"expected not initialized error, got: %v",
					err,
				)
			}
		})
	}
}
