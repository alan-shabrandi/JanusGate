package health

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"janusgate/internal/config"
	"janusgate/internal/upstream"
)

type Checker struct {
	registry      *upstream.Registry
	client        *http.Client
	interval      time.Duration
	healthPath    string
	fallThreshold int
	riseThreshold int

	// Prevent overlapping health checks for the same upstream.
	mu       sync.Mutex
	inFlight map[string]struct{}
}

func NewChecker(
	registry *upstream.Registry,
	interval time.Duration,
) *Checker {
	if interval <= 0 {
		interval = 10 * time.Second
	}

	return &Checker{
		registry: registry,
		client: &http.Client{
			Timeout: 3 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 10,
				IdleConnTimeout:     90 * time.Second,
			},
		},
		interval:      interval,
		healthPath:    "/health",
		fallThreshold: 3,
		riseThreshold: 2,
		inFlight:      make(map[string]struct{}),
	}
}

func (c *Checker) RegisterRoutesUpstreams(
	routes []config.RouteConfig,
) {
	if c.registry == nil {
		return
	}

	for _, route := range routes {
		for _, up := range route.Upstreams {
			c.registry.RegisterServer(
				route.ID,
				up.URL,
				up.Weight,
			)
		}
	}
}

func (c *Checker) Start(ctx context.Context) {
	slog.Info(
		"Starting Active Health Checker",
		"interval", c.interval.String(),
	)

	c.checkAll(ctx)

	ticker := time.NewTicker(c.interval)

	go func() {
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				slog.Info("Stopping Active Health Checker...")
				return

			case <-ticker.C:
				c.checkAll(ctx)
			}
		}
	}()
}

func (c *Checker) checkAll(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}

	statuses := c.registry.GetAllStatuses()

	for targetURL := range statuses {
		if ctx.Err() != nil {
			return
		}

		go c.checkUpstream(ctx, targetURL)
	}
}

// beginCheck ensures that only one active health check
// for a given upstream is running at a time.
func (c *Checker) beginCheck(targetURL string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.inFlight == nil {
		c.inFlight = make(map[string]struct{})
	}

	if _, exists := c.inFlight[targetURL]; exists {
		return false
	}

	c.inFlight[targetURL] = struct{}{}

	return true
}

func (c *Checker) endCheck(targetURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	delete(c.inFlight, targetURL)
}

func (c *Checker) checkUpstream(
	ctx context.Context,
	targetURL string,
) {
	if ctx.Err() != nil {
		return
	}

	if !c.beginCheck(targetURL) {
		return
	}

	defer c.endCheck(targetURL)

	// Capture the generation BEFORE starting the HTTP request.
	// If Passive Health changes the upstream state while this
	// request is running, Registry will reject this stale result.
	generation, exists := c.registry.GetHealthGeneration(targetURL)
	if !exists {
		return
	}

	fullURL := strings.TrimRight(targetURL, "/") + c.healthPath

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		fullURL,
		nil,
	)

	if err != nil {
		c.recordResult(
			targetURL,
			generation,
			false,
			err.Error(),
		)
		return
	}

	resp, err := c.client.Do(req)

	if err != nil {
		// Application shutdown or parent-context cancellation
		// is not evidence that the upstream is unhealthy.
		if ctx.Err() != nil {
			return
		}

		// A client-level HTTP timeout or actual network error
		// is still a valid active health failure.
		c.recordResult(
			targetURL,
			generation,
			false,
			err.Error(),
		)

		return
	}

	defer func() {
		_ = resp.Body.Close()
	}()

	// Drain the response body so the HTTP connection
	// can potentially be reused.
	_, _ = io.Copy(io.Discard, resp.Body)

	isHealthy := resp.StatusCode >= 200 &&
		resp.StatusCode < 300

	c.recordResult(
		targetURL,
		generation,
		isHealthy,
		resp.Status,
	)
}

// recordResult forwards an active health result to the Registry.
// The Registry is the single authority responsible for health
// counters, thresholds and state transitions.
func (c *Checker) recordResult(
	targetURL string,
	generation uint64,
	isHealthy bool,
	reason string,
) {
	transition, accepted := c.registry.RecordActiveResult(
		targetURL,
		generation,
		isHealthy,
		c.fallThreshold,
		c.riseThreshold,
	)

	if !accepted {
		// The upstream may have been removed or its health
		// generation may have changed during this check.
		return
	}

	switch transition {
	case upstream.HealthTransitionDown:
		slog.Warn(
			"Upstream marked DOWN (Health Check Failed)",
			"target", targetURL,
			"reason", reason,
			"failures", c.fallThreshold,
		)

	case upstream.HealthTransitionUp:
		slog.Info(
			"Upstream marked UP (Health Check Recovered)",
			"target", targetURL,
			"successes", c.riseThreshold,
		)
	}
}

// updateState is retained as a helper for existing unit tests.
// Production health checks must use the generation captured
// before the HTTP request, through checkUpstream.
func (c *Checker) updateState(
	targetURL string,
	isHealthy bool,
	reason string,
) {
	generation, exists := c.registry.GetHealthGeneration(targetURL)
	if !exists {
		return
	}

	c.recordResult(
		targetURL,
		generation,
		isHealthy,
		reason,
	)
}
