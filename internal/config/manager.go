package config

import (
	"fmt"
	"log/slog"
	"sync"

	"github.com/spf13/viper"
)

type Manager struct {
	mu         sync.Mutex
	v          *viper.Viper
	configPath string
}

func (m *Manager) Reload() (*Config, error) {
	return m.ReloadWith(nil)
}

// ReloadWith reloads the configuration and optionally applies it
// before committing the new configuration to the manager.
func (m *Manager) ReloadWith(
	apply func(*Config) error,
) (*Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	newCfg, v, err := parseConfig(m.configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to reload config: %w", err)
	}

	// Apply the new configuration before committing it.
	if apply != nil {
		if err := apply(newCfg); err != nil {
			return nil, fmt.Errorf(
				"failed to apply reloaded config: %w",
				err,
			)
		}
	}

	// Commit only after successful application.
	m.v = v

	slog.Debug("Config file re-parsed and applied successfully")

	return newCfg, nil
}
