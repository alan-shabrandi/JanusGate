package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"janusgate/internal/config"
)

type LazyRedisLimiter struct {
	mu sync.RWMutex

	cfg     config.RedisConfig
	limiter RateLimiter
	factory func(config.RedisConfig) (RateLimiter, error)

	closed bool
}

func NewLazyRedisLimiter(cfg config.RedisConfig) *LazyRedisLimiter {
	return newLazyRedisLimiter(cfg, NewRedisLimiter)
}

// Internal constructor used for testing.
func newLazyRedisLimiter(
	cfg config.RedisConfig,
	factory func(config.RedisConfig) (RateLimiter, error),
) *LazyRedisLimiter {
	return &LazyRedisLimiter{
		cfg:     cfg,
		factory: factory,
	}
}

// EnsureInitialized establishes the Redis connection only once.
func (l *LazyRedisLimiter) EnsureInitialized() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return errors.New("rate limiter is closed")
	}

	if l.limiter != nil {
		return nil
	}

	if l.factory == nil {
		return errors.New("redis limiter factory is nil")
	}

	limiter, err := l.factory(l.cfg)
	if err != nil {
		return fmt.Errorf("failed to initialize Redis limiter: %w", err)
	}

	if limiter == nil {
		return errors.New("redis limiter factory returned nil")
	}

	l.limiter = limiter

	return nil
}

// Allow delegates requests to the initialized Redis limiter.
func (l *LazyRedisLimiter) Allow(
	ctx context.Context,
	key string,
	limit int,
	window time.Duration,
) (bool, int, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	if l.closed {
		return false, 0, errors.New("rate limiter is closed")
	}

	if l.limiter == nil {
		return false, 0, errors.New("redis limiter is not initialized")
	}

	return l.limiter.Allow(ctx, key, limit, window)
}

// Close safely closes the Redis connection.
func (l *LazyRedisLimiter) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return nil
	}

	l.closed = true

	if l.limiter == nil {
		return nil
	}

	err := l.limiter.Close()
	l.limiter = nil

	return err
}
