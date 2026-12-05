package ratelimit

import (
	"context"
	"errors"
	"testing"
	"time"

	"janusgate/internal/config"
)

type mockRateLimiter struct {
	allowCalls int
	closeCalls int
	allowErr   error
	closeErr   error
}

func (m *mockRateLimiter) Allow(
	ctx context.Context,
	key string,
	limit int,
	window time.Duration,
) (bool, int, error) {
	m.allowCalls++
	return true, limit - 1, m.allowErr
}

func (m *mockRateLimiter) Close() error {
	m.closeCalls++
	return m.closeErr
}
func TestLazyRedisLimiterInitialization(t *testing.T) {
	factoryCalls := 0
	mock := &mockRateLimiter{}

	limiter := newLazyRedisLimiter(
		config.RedisConfig{},
		func(cfg config.RedisConfig) (RateLimiter, error) {
			factoryCalls++
			return mock, nil
		},
	)

	if factoryCalls != 0 {
		t.Fatal("Redis must not initialize during construction")
	}

	_, _, err := limiter.Allow(
		context.Background(),
		"test",
		100,
		time.Second,
	)

	if err == nil {
		t.Fatal("expected error before initialization")
	}

	if factoryCalls != 0 {
		t.Fatal("Allow must not initialize Redis automatically")
	}

	if err := limiter.EnsureInitialized(); err != nil {
		t.Fatalf("unexpected initialization error: %v", err)
	}

	if err := limiter.EnsureInitialized(); err != nil {
		t.Fatalf("unexpected second initialization error: %v", err)
	}

	if factoryCalls != 1 {
		t.Fatalf("factory called %d times, expected 1", factoryCalls)
	}

	allowed, remaining, err := limiter.Allow(
		context.Background(),
		"test",
		100,
		time.Second,
	)

	if err != nil {
		t.Fatalf("unexpected Allow error: %v", err)
	}

	if !allowed || remaining != 99 {
		t.Fatalf("unexpected result: allowed=%v remaining=%d",
			allowed, remaining)
	}

	if err := limiter.Close(); err != nil {
		t.Fatalf("unexpected close error: %v", err)
	}

	if mock.closeCalls != 1 {
		t.Fatalf("Close called %d times, expected 1",
			mock.closeCalls)
	}

	if err := limiter.Close(); err != nil {
		t.Fatalf("second Close should be safe: %v", err)
	}

	if mock.closeCalls != 1 {
		t.Fatal("underlying Redis limiter must only close once")
	}
}

func TestLazyRedisLimiterInitializationFailureCanRetry(t *testing.T) {
	factoryCalls := 0
	mock := &mockRateLimiter{}

	limiter := newLazyRedisLimiter(
		config.RedisConfig{},
		func(cfg config.RedisConfig) (RateLimiter, error) {
			factoryCalls++

			if factoryCalls == 1 {
				return nil, errors.New("Redis unavailable")
			}

			return mock, nil
		},
	)

	if err := limiter.EnsureInitialized(); err == nil {
		t.Fatal("expected initialization failure")
	}

	if err := limiter.EnsureInitialized(); err != nil {
		t.Fatalf("expected successful retry, got: %v", err)
	}

	if factoryCalls != 2 {
		t.Fatalf("factory called %d times, expected 2",
			factoryCalls)
	}

	if err := limiter.Close(); err != nil {
		t.Fatalf("unexpected close error: %v", err)
	}
}

func TestLazyRedisLimiterCloseBeforeInitialization(t *testing.T) {
	factoryCalls := 0

	limiter := newLazyRedisLimiter(
		config.RedisConfig{},
		func(cfg config.RedisConfig) (RateLimiter, error) {
			factoryCalls++
			return &mockRateLimiter{}, nil
		},
	)

	if err := limiter.Close(); err != nil {
		t.Fatalf("unexpected close error: %v", err)
	}

	if err := limiter.EnsureInitialized(); err == nil {
		t.Fatal("initialization after close must fail")
	}

	if factoryCalls != 0 {
		t.Fatal("factory must not be called after close")
	}
}

func TestLazyRedisLimiterNilFactory(t *testing.T) {
	limiter := newLazyRedisLimiter(config.RedisConfig{}, nil)

	err := limiter.EnsureInitialized()
	if err == nil || err.Error() != "redis limiter factory is nil" {
		t.Fatalf("expected nil factory error, got: %v", err)
	}
}

func TestLazyRedisLimiterFactoryReturnsNil(t *testing.T) {
	limiter := newLazyRedisLimiter(
		config.RedisConfig{},
		func(config.RedisConfig) (RateLimiter, error) {
			return nil, nil
		},
	)

	err := limiter.EnsureInitialized()
	if err == nil || err.Error() != "redis limiter factory returned nil" {
		t.Fatalf("expected nil limiter error, got: %v", err)
	}
}

func TestLazyRedisLimiterAllowAfterClose(t *testing.T) {
	mock := &mockRateLimiter{}
	limiter := newLazyRedisLimiter(
		config.RedisConfig{},
		func(config.RedisConfig) (RateLimiter, error) {
			return mock, nil
		},
	)

	if err := limiter.EnsureInitialized(); err != nil {
		t.Fatal(err)
	}

	if err := limiter.Close(); err != nil {
		t.Fatal(err)
	}

	allowed, remaining, err := limiter.Allow(
		context.Background(), "test", 10, time.Second,
	)

	if err == nil {
		t.Fatal("expected error after Close")
	}
	if allowed || remaining != 0 {
		t.Fatalf("unexpected result: allowed=%v remaining=%d", allowed, remaining)
	}
	if mock.allowCalls != 0 {
		t.Fatal("underlying limiter must not be called after Close")
	}
}

func TestLazyRedisLimiterCloseError(t *testing.T) {
	closeErr := errors.New("close failed")
	mock := &mockRateLimiter{closeErr: closeErr}

	limiter := newLazyRedisLimiter(
		config.RedisConfig{},
		func(config.RedisConfig) (RateLimiter, error) {
			return mock, nil
		},
	)

	if err := limiter.EnsureInitialized(); err != nil {
		t.Fatal(err)
	}

	err := limiter.Close()
	if !errors.Is(err, closeErr) {
		t.Fatalf("expected close error %v, got %v", closeErr, err)
	}

	if mock.closeCalls != 1 {
		t.Fatalf("Close called %d times, expected 1", mock.closeCalls)
	}
}

func TestNewLazyRedisLimiter(t *testing.T) {
	cfg := config.RedisConfig{
		Addr: "localhost:6379",
		DB:   2,
	}

	limiter := NewLazyRedisLimiter(cfg)

	if limiter == nil {
		t.Fatal("expected non-nil limiter")
	}

	if limiter.factory == nil {
		t.Fatal("expected non-nil factory")
	}

	if limiter.cfg != cfg {
		t.Fatalf("unexpected config: got %+v, want %+v", limiter.cfg, cfg)
	}

	// Close before initialization avoids requiring a Redis server.
	if err := limiter.Close(); err != nil {
		t.Fatalf("unexpected Close error: %v", err)
	}
}
