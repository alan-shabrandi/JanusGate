package integration

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"janusgate/internal/config"
	"janusgate/internal/ratelimit"
)

func newIntegrationRedisLimiter(t *testing.T) ratelimit.RateLimiter {
	t.Helper()

	env := SetupTestEnv(t)

	limiter, err := ratelimit.NewRedisLimiter(
		config.RedisConfig{
			Addr: env.RedisAddr,
		},
	)

	if err != nil {
		t.Fatalf("failed to initialize Redis limiter: %v", err)
	}

	t.Cleanup(func() {
		if err := limiter.Close(); err != nil {
			t.Errorf("failed to close Redis limiter: %v", err)
		}
	})

	return limiter
}

func TestRedisRateLimiter_TokenBucket(t *testing.T) {
	limiter := newIntegrationRedisLimiter(t)

	ctx := context.Background()
	key := "token-bucket:" + t.Name()
	window := time.Minute

	tests := []struct {
		name          string
		expectedAllow bool
		expectedLeft  int
	}{
		{
			name:          "first request",
			expectedAllow: true,
			expectedLeft:  1,
		},
		{
			name:          "second request",
			expectedAllow: true,
			expectedLeft:  0,
		},
		{
			name:          "third request exceeds limit",
			expectedAllow: false,
			expectedLeft:  0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			allowed, remaining, err := limiter.Allow(
				ctx,
				key,
				2,
				window,
			)

			if err != nil {
				t.Fatalf("unexpected Allow error: %v", err)
			}

			if allowed != tt.expectedAllow {
				t.Errorf(
					"expected allowed=%v, got %v",
					tt.expectedAllow,
					allowed,
				)
			}

			if remaining != tt.expectedLeft {
				t.Errorf(
					"expected remaining=%d, got %d",
					tt.expectedLeft,
					remaining,
				)
			}
		})
	}
}

func TestRedisRateLimiter_NonPositiveLimit(t *testing.T) {
	limiter := newIntegrationRedisLimiter(t)

	tests := []struct {
		name          string
		limit         int
		expectedAllow bool
		expectedLeft  int
	}{
		{
			name:          "zero limit",
			limit:         0,
			expectedAllow: true,
			expectedLeft:  0,
		},
		{
			name:          "negative limit",
			limit:         -5,
			expectedAllow: true,
			expectedLeft:  -5,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			allowed, remaining, err := limiter.Allow(
				context.Background(),
				"non-positive:"+tt.name,
				tt.limit,
				time.Second,
			)

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if allowed != tt.expectedAllow {
				t.Errorf(
					"expected allowed=%v, got %v",
					tt.expectedAllow,
					allowed,
				)
			}

			if remaining != tt.expectedLeft {
				t.Errorf(
					"expected remaining=%d, got %d",
					tt.expectedLeft,
					remaining,
				)
			}
		})
	}
}

func TestRedisRateLimiter_NonPositiveWindow(t *testing.T) {
	limiter := newIntegrationRedisLimiter(t)

	tests := []struct {
		name   string
		window time.Duration
	}{
		{
			name:   "zero window",
			window: 0,
		},
		{
			name:   "negative window",
			window: -time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := "window:" + tt.name

			allowed, remaining, err := limiter.Allow(
				context.Background(),
				key,
				1,
				tt.window,
			)

			if err != nil {
				t.Fatalf("first Allow returned unexpected error: %v", err)
			}

			if !allowed || remaining != 0 {
				t.Fatalf(
					"expected first request allowed with 0 remaining, got allowed=%v remaining=%d",
					allowed,
					remaining,
				)
			}

			allowed, remaining, err = limiter.Allow(
				context.Background(),
				key,
				1,
				tt.window,
			)

			if err != nil {
				t.Fatalf("second Allow returned unexpected error: %v", err)
			}

			if allowed || remaining != 0 {
				t.Errorf(
					"expected second request denied with 0 remaining, got allowed=%v remaining=%d",
					allowed,
					remaining,
				)
			}
		})
	}
}

func TestRedisRateLimiter_CanceledContext(t *testing.T) {
	limiter := newIntegrationRedisLimiter(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	allowed, remaining, err := limiter.Allow(
		ctx,
		"canceled-request",
		5,
		time.Minute,
	)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf(
			"expected context.Canceled, got %v",
			err,
		)
	}

	if allowed {
		t.Error("expected canceled request to be denied")
	}

	if remaining != 0 {
		t.Errorf("expected remaining 0, got %d", remaining)
	}
}

func TestRedisRateLimiter_UnavailableRedis(t *testing.T) {
	limiter, err := ratelimit.NewRedisLimiter(
		config.RedisConfig{
			Addr: "127.0.0.1:0",
		},
	)

	if err == nil {
		if limiter != nil {
			_ = limiter.Close()
		}

		t.Fatal("expected Redis connection failure")
	}

	if limiter != nil {
		t.Fatal("expected nil limiter on initialization failure")
	}

	if !strings.Contains(err.Error(), "redis connection ping failed") {
		t.Errorf(
			"expected Redis ping error, got %v",
			err,
		)
	}
}
