package proxy

import (
	"errors"
	"net/http"

	"janusgate/internal/circuitbreaker"
	"janusgate/internal/upstream"
)

const passiveFailureThreshold = 3

type PassiveHealthTransport struct {
	base      http.RoundTripper
	targetURL string
	registry  *upstream.Registry
}

func NewPassiveHealthTransport(base http.RoundTripper, targetURL string, reg *upstream.Registry) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &PassiveHealthTransport{
		base:      base,
		targetURL: targetURL,
		registry:  reg,
	}
}

func (t *PassiveHealthTransport) RoundTrip(
	req *http.Request,
) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)

	// Circuit breaker rejection is not an upstream failure.
	if errors.Is(err, circuitbreaker.ErrCircuitOpen) {
		return resp, err
	}

	// Client cancellation and request deadlines must not
	// be interpreted as upstream health failures.
	if req.Context().Err() != nil {
		return resp, err
	}

	if t.registry == nil {
		return resp, err
	}

	// A real transport error counts as a passive failure.
	if err != nil {
		t.registry.RecordPassiveResult(
			t.targetURL,
			upstream.PassiveResultFailure,
			passiveFailureThreshold,
		)
		return resp, err
	}

	if resp == nil {
		return nil, nil
	}

	var result upstream.PassiveResult

	switch {
	case resp.StatusCode >= 500:
		result = upstream.PassiveResultFailure

	case resp.StatusCode >= 400 && resp.StatusCode < 500:
		result = upstream.PassiveResultNeutral

	case resp.StatusCode >= 200 && resp.StatusCode < 400:
		result = upstream.PassiveResultSuccess

	default:
		result = upstream.PassiveResultNeutral
	}

	t.registry.RecordPassiveResult(
		t.targetURL,
		result,
		passiveFailureThreshold,
	)

	return resp, nil
}
