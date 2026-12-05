package loadbalance

import (
	"errors"
	"sync"
	"testing"

	"janusgate/internal/upstream"
)

func TestIPHash_NextWithKeyIsDeterministic(t *testing.T) {
	balancer := NewIPHash()

	servers := []*upstream.Server{
		{URL: "http://server-1"},
		{URL: "http://server-2"},
		{URL: "http://server-3"},
		{URL: "http://server-4"},
	}

	first, err := balancer.NextWithKey(servers, "192.0.2.10")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for i := 0; i < 100; i++ {
		got, err := balancer.NextWithKey(servers, "192.0.2.10")

		if err != nil {
			t.Fatalf("call %d: unexpected error: %v", i, err)
		}

		if got != first {
			t.Fatalf(
				"call %d: expected %s, got %s",
				i,
				first.URL,
				got.URL,
			)
		}
	}

	// A new balancer should produce the same result
	// for the same key and server list.
	anotherBalancer := NewIPHash()

	got, err := anotherBalancer.NextWithKey(servers, "192.0.2.10")
	if err != nil {
		t.Fatalf("unexpected error from another balancer: %v", err)
	}

	if got != first {
		t.Errorf("expected deterministic result across balancer instances")
	}
}

func TestIPHash_NormalizesIPAddresses(t *testing.T) {
	tests := []struct {
		name     string
		firstIP  string
		secondIP string
	}{
		{
			name:     "IPv4 with port",
			firstIP:  "192.0.2.10",
			secondIP: "192.0.2.10:8080",
		},
		{
			name:     "IPv6 with port",
			firstIP:  "2001:db8::1",
			secondIP: "[2001:db8::1]:8080",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			balancer := NewIPHash()

			servers := []*upstream.Server{
				{URL: "http://server-1"},
				{URL: "http://server-2"},
				{URL: "http://server-3"},
				{URL: "http://server-4"},
			}

			first, err := balancer.NextWithKey(servers, tt.firstIP)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			second, err := balancer.NextWithKey(servers, tt.secondIP)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if first != second {
				t.Errorf(
					"expected equivalent IPs to select the same server, got %s and %s",
					first.URL,
					second.URL,
				)
			}
		})
	}
}

func TestIPHash_InvalidIPFallsBackToRoundRobin(t *testing.T) {
	balancer := NewIPHash()

	servers := []*upstream.Server{
		{URL: "http://server-1"},
		{URL: "http://server-2"},
		{URL: "http://server-3"},
	}

	invalidKeys := []string{
		"not-an-ip",
		"",
		"  ",
	}

	for i, key := range invalidKeys {
		got, err := balancer.NextWithKey(servers, key)

		if err != nil {
			t.Fatalf("call %d: unexpected error: %v", i, err)
		}

		expected := servers[i]

		if got != expected {
			t.Errorf(
				"call %d: expected %s, got %s",
				i,
				expected.URL,
				got.URL,
			)
		}
	}
}

func TestIPHash_NextUsesRoundRobin(t *testing.T) {
	balancer := NewIPHash()

	servers := []*upstream.Server{
		{URL: "http://server-1"},
		{URL: "http://server-2"},
		{URL: "http://server-3"},
	}

	expected := []*upstream.Server{
		servers[0],
		servers[1],
		servers[2],
		servers[0],
		servers[1],
		servers[2],
	}

	for i, want := range expected {
		got, err := balancer.Next(servers)

		if err != nil {
			t.Fatalf("call %d: unexpected error: %v", i, err)
		}

		if got != want {
			t.Errorf(
				"call %d: expected %s, got %s",
				i,
				want.URL,
				got.URL,
			)
		}
	}
}

func TestIPHash_ReturnsErrorWhenNoServers(t *testing.T) {
	tests := []struct {
		name    string
		servers []*upstream.Server
	}{
		{
			name:    "nil servers",
			servers: nil,
		},
		{
			name:    "empty servers",
			servers: []*upstream.Server{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			balancer := NewIPHash()

			got, err := balancer.Next(tt.servers)

			if got != nil {
				t.Errorf("expected nil server, got %v", got)
			}

			if !errors.Is(err, ErrNoAvailableServer) {
				t.Errorf(
					"expected ErrNoAvailableServer, got %v",
					err,
				)
			}

			got, err = balancer.NextWithKey(
				tt.servers,
				"192.0.2.10",
			)

			if got != nil {
				t.Errorf("expected nil server, got %v", got)
			}

			if !errors.Is(err, ErrNoAvailableServer) {
				t.Errorf(
					"expected ErrNoAvailableServer, got %v",
					err,
				)
			}
		})
	}
}

func TestIPHash_WithSingleServer(t *testing.T) {
	balancer := NewIPHash()

	server := &upstream.Server{
		URL: "http://server-1",
	}

	servers := []*upstream.Server{server}

	keys := []string{
		"192.0.2.10",
		"2001:db8::1",
		"invalid-ip",
		"",
	}

	for _, key := range keys {
		got, err := balancer.NextWithKey(servers, key)

		if err != nil {
			t.Fatalf("key %q: unexpected error: %v", key, err)
		}

		if got != server {
			t.Errorf("key %q: expected the only available server", key)
		}
	}

	got, err := balancer.Next(servers)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got != server {
		t.Error("expected the only available server from Next")
	}
}

func TestIPHash_ConcurrentFallbackDistribution(t *testing.T) {
	const (
		serverCount    = 4
		workerCount    = 16
		callsPerWorker = 250
	)

	servers := []*upstream.Server{
		{URL: "http://server-1"},
		{URL: "http://server-2"},
		{URL: "http://server-3"},
		{URL: "http://server-4"},
	}

	balancer := NewIPHash()

	totalCalls := workerCount * callsPerWorker

	results := make(chan *upstream.Server, totalCalls)

	var wg sync.WaitGroup

	for i := 0; i < workerCount; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for j := 0; j < callsPerWorker; j++ {
				server, err := balancer.NextWithKey(
					servers,
					"invalid-ip",
				)

				if err != nil {
					t.Errorf("unexpected error: %v", err)
					return
				}

				results <- server
			}
		}()
	}

	wg.Wait()
	close(results)

	counts := make(map[*upstream.Server]int)

	for server := range results {
		counts[server]++
	}

	expectedCount := totalCalls / serverCount

	for _, server := range servers {
		if got := counts[server]; got != expectedCount {
			t.Errorf(
				"server %s: expected %d requests, got %d",
				server.URL,
				expectedCount,
				got,
			)
		}
	}
}
