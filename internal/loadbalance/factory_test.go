package loadbalance

import (
	"reflect"
	"testing"
)

func TestNewBalancer_SelectsCorrectStrategy(t *testing.T) {
	tests := []struct {
		name         string
		strategy     string
		expectedType reflect.Type
	}{
		{
			name:         "weighted round robin",
			strategy:     "weighted_round_robin",
			expectedType: reflect.TypeOf(NewWeightedRoundRobin()),
		},
		{
			name:         "weighted round robin alias",
			strategy:     "wrr",
			expectedType: reflect.TypeOf(NewWeightedRoundRobin()),
		},
		{
			name:         "weighted round robin uppercase",
			strategy:     " WEIGHTED_ROUND_ROBIN ",
			expectedType: reflect.TypeOf(NewWeightedRoundRobin()),
		},
		{
			name:         "least connections",
			strategy:     "least_connections",
			expectedType: reflect.TypeOf(NewLeastConnections()),
		},
		{
			name:         "least connections alias",
			strategy:     "least_conn",
			expectedType: reflect.TypeOf(NewLeastConnections()),
		},
		{
			name:         "least connections short alias",
			strategy:     "lc",
			expectedType: reflect.TypeOf(NewLeastConnections()),
		},
		{
			name:         "ip hash",
			strategy:     "ip_hash",
			expectedType: reflect.TypeOf(NewIPHash()),
		},
		{
			name:         "ip hash alias",
			strategy:     "iphash",
			expectedType: reflect.TypeOf(NewIPHash()),
		},
		{
			name:         "round robin",
			strategy:     "round_robin",
			expectedType: reflect.TypeOf(NewRoundRobin()),
		},
		{
			name:         "round robin alias",
			strategy:     "rr",
			expectedType: reflect.TypeOf(NewRoundRobin()),
		},
		{
			name:         "empty strategy",
			strategy:     "",
			expectedType: reflect.TypeOf(NewRoundRobin()),
		},
		{
			name:         "whitespace strategy",
			strategy:     "   ",
			expectedType: reflect.TypeOf(NewRoundRobin()),
		},
		{
			name:         "unknown strategy fallback",
			strategy:     "unknown_strategy",
			expectedType: reflect.TypeOf(NewRoundRobin()),
		},
		{
			name:         "uppercase strategy",
			strategy:     "ROUND_ROBIN",
			expectedType: reflect.TypeOf(NewRoundRobin()),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NewBalancer(tt.strategy)

			if reflect.TypeOf(got) != tt.expectedType {
				t.Errorf(
					"expected type %v, got %v",
					tt.expectedType,
					reflect.TypeOf(got),
				)
			}
		})
	}
}

func TestNewBalancer_IPHashImplementsKeyedBalancer(t *testing.T) {
	balancer := NewBalancer("ip_hash")

	keyedBalancer, ok := balancer.(KeyedBalancer)

	if !ok {
		t.Fatal("expected IP Hash balancer to implement KeyedBalancer")
	}

	if keyedBalancer == nil {
		t.Fatal("expected non-nil KeyedBalancer")
	}
}
