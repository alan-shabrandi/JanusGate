package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackgroundWatcherCommitsOnlyAfterSuccessfulApply(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")

	writeConfig := func(pathPrefix string) {
		t.Helper()

		content := fmt.Sprintf(`
server:
  port: 8080

auth:
  jwt_secret: "test-secret-key-32-bytes-long-exact!!"

routes:
  - id: test-service
    path_prefix: "%s"
    upstreams:
      - url: "http://127.0.0.1:8081"
        weight: 1
`, pathPrefix)

		if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
			t.Fatalf("Failed to write config: %v", err)
		}
	}

	// Initial configuration.
	writeConfig("/api/v1/initial")

	initialCfg, manager, err := Load(configPath)
	if err != nil {
		t.Fatalf("Failed to load initial config: %v", err)
	}

	holder := NewHolder(initialCfg)

	// Channel confirms that the watcher actually invoked the callback.
	applied := make(chan string, 2)

	watcher, err := NewBackgroundWatcher(
		configPath,
		manager,
		holder,
	)
	if err != nil {
		t.Fatalf("Failed to initialize watcher: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	if err := watcher.Start(ctx, func(newCfg *Config) error {
		prefix := newCfg.Routes[0].PathPrefix

		t.Logf("Applying configuration: %s", prefix)

		applied <- prefix

		if prefix == "/api/v1/rejected" {
			return errors.New("simulated Redis initialization failure")
		}

		return nil
	}); err != nil {
		cancel()
		t.Fatalf("Failed to start watcher: %v", err)
	}

	t.Cleanup(func() {
		cancel()
		_ = watcher.Stop()
	})

	// Wait until the callback has actually executed.
	waitForApply := func(expected string) {
		t.Helper()

		select {
		case got := <-applied:
			if got != expected {
				t.Fatalf(
					"Unexpected configuration applied: got %s, want %s",
					got,
					expected,
				)
			}

		case <-time.After(5 * time.Second):
			t.Fatalf(
				"Watcher did not invoke callback for %s",
				expected,
			)
		}
	}

	// Wait until ReloadWith finishes, including its commit decision.
	waitManagerIdle := func() {
		t.Helper()

		deadline := time.Now().Add(5 * time.Second)

		for time.Now().Before(deadline) {
			if manager.mu.TryLock() {
				manager.mu.Unlock()
				return
			}

			time.Sleep(10 * time.Millisecond)
		}

		t.Fatal("Timed out waiting for config manager")
	}

	// Scenario 1: Failed application must preserve previous config.
	t.Run("Failed apply keeps previous config", func(t *testing.T) {
		writeConfig("/api/v1/rejected")

		// Do not check Holder before callback execution.
		waitForApply("/api/v1/rejected")
		waitManagerIdle()

		current := holder.Get()

		if current.Routes[0].PathPrefix != "/api/v1/initial" {
			t.Fatalf(
				"Previous config was not preserved: got %s",
				current.Routes[0].PathPrefix,
			)
		}
	})

	// Scenario 2: Successful application must update Holder.
	t.Run("Successful apply updates holder", func(t *testing.T) {
		writeConfig("/api/v1/accepted")

		waitForApply("/api/v1/accepted")
		waitManagerIdle()

		current := holder.Get()

		if current.Routes[0].PathPrefix != "/api/v1/accepted" {
			t.Fatalf(
				"Holder was not updated: got %s, want /api/v1/accepted",
				current.Routes[0].PathPrefix,
			)
		}
	})
}
