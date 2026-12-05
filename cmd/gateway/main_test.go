package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"janusgate/internal/config"
)

func TestInitializeRateLimiterWithoutEnabledRoutes(t *testing.T) {
	limiter, err := initializeRateLimiter(config.RedisConfig{}, nil)
	if err != nil {
		t.Fatalf("initializeRateLimiter returned error: %v", err)
	}

	if limiter == nil {
		t.Fatal("expected a non-nil lazy limiter")
	}

	t.Cleanup(func() {
		if err := limiter.Close(); err != nil {
			t.Errorf("failed to close limiter: %v", err)
		}
	})

	// Redis should not be initialized when no route requires rate limiting.
	_, _, err = limiter.Allow(
		context.Background(),
		"test-key",
		10,
		time.Minute,
	)
	if err == nil {
		t.Fatal("expected an error because the lazy limiter is not initialized")
	}
}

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

type fakeRateLimiterInitializer struct {
	ensureErr   error
	ensureCalls int
	closeCalls  int
}

func (f *fakeRateLimiterInitializer) EnsureInitialized() error {
	f.ensureCalls++
	return f.ensureErr
}

func (f *fakeRateLimiterInitializer) Close() error {
	f.closeCalls++
	return nil
}

func TestInitializeRateLimiterWithFactory(t *testing.T) {
	routes := []config.RouteConfig{
		{
			RateLimit: config.RateLimitConfig{
				Enabled:           true,
				RequestsPerSecond: 100,
			},
		},
	}

	t.Run("successful initialization", func(t *testing.T) {
		fake := &fakeRateLimiterInitializer{}

		limiter, err := initializeRateLimiterWithFactory(
			config.RedisConfig{},
			routes,
			func(config.RedisConfig) *fakeRateLimiterInitializer {
				return fake
			},
		)

		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if limiter != fake {
			t.Fatal("expected returned limiter to be the created limiter")
		}

		if fake.ensureCalls != 1 {
			t.Errorf(
				"EnsureInitialized calls = %d, want 1",
				fake.ensureCalls,
			)
		}

		if fake.closeCalls != 0 {
			t.Errorf(
				"Close calls = %d, want 0",
				fake.closeCalls,
			)
		}
	})

	t.Run("initialization failure closes limiter", func(t *testing.T) {
		initErr := errors.New("simulated Redis connection failure")

		fake := &fakeRateLimiterInitializer{
			ensureErr: initErr,
		}

		limiter, err := initializeRateLimiterWithFactory(
			config.RedisConfig{},
			routes,
			func(config.RedisConfig) *fakeRateLimiterInitializer {
				return fake
			},
		)

		if err == nil {
			t.Fatal("expected initialization error")
		}

		if !errors.Is(err, initErr) {
			t.Errorf("expected wrapped initialization error, got: %v", err)
		}

		if limiter != nil {
			t.Error("expected nil limiter after initialization failure")
		}

		if fake.ensureCalls != 1 {
			t.Errorf(
				"EnsureInitialized calls = %d, want 1",
				fake.ensureCalls,
			)
		}

		if fake.closeCalls != 1 {
			t.Errorf(
				"Close calls = %d, want 1",
				fake.closeCalls,
			)
		}
	})
}
