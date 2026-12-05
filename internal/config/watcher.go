package config

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

type OnConfigChangeFunc func(newCfg *Config) error

type BackgroundWatcher struct {
	configPath string
	manager    *Manager
	holder     *Holder
	watcher    *fsnotify.Watcher

	mu       sync.Mutex
	stopChan chan struct{}
	doneChan chan struct{}

	started bool
	stopped bool
}

func NewBackgroundWatcher(
	configPath string,
	manager *Manager,
	holder *Holder,
) (*BackgroundWatcher, error) {
	absPath, err := filepath.Abs(configPath)
	if err != nil {
		return nil, fmt.Errorf(
			"failed to resolve absolute config path: %w",
			err,
		)
	}

	// Resolve symlinks (e.g. Kubernetes ConfigMaps).
	realPath, err := filepath.EvalSymlinks(absPath)
	if err == nil {
		absPath = realPath
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf(
			"failed to initialize fsnotify watcher: %w",
			err,
		)
	}

	return &BackgroundWatcher{
		configPath: absPath,
		manager:    manager,
		holder:     holder,
		watcher:    watcher,
		stopChan:   make(chan struct{}),
		doneChan:   make(chan struct{}),
	}, nil
}

func (bw *BackgroundWatcher) Start(
	ctx context.Context,
	onChange OnConfigChangeFunc,
) error {
	bw.mu.Lock()
	defer bw.mu.Unlock()

	if bw.stopped {
		return fmt.Errorf("config watcher has already been stopped")
	}

	if bw.started {
		return fmt.Errorf("config watcher has already been started")
	}

	dir := filepath.Dir(bw.configPath)

	if err := bw.watcher.Add(dir); err != nil {
		bw.stopped = true
		_ = bw.watcher.Close()
		close(bw.doneChan)

		return fmt.Errorf(
			"failed to watch directory %s: %w",
			dir,
			err,
		)
	}

	bw.started = true

	go bw.watchLoop(ctx, onChange)

	slog.Info(
		"Background config watcher goroutine started",
		"target_file", bw.configPath,
	)

	return nil
}

func (bw *BackgroundWatcher) watchLoop(
	ctx context.Context,
	onChange OnConfigChangeFunc,
) {
	const debounceInterval = 150 * time.Millisecond

	var debounceTimer *time.Timer
	var debounceChan <-chan time.Time
	var latestEvent string

	defer func() {
		if debounceTimer != nil {
			if !debounceTimer.Stop() {
				select {
				case <-debounceTimer.C:
				default:
				}
			}
		}

		_ = bw.watcher.Close()
		close(bw.doneChan)
	}()

	for {
		select {
		case <-ctx.Done():
			slog.Info(
				"Stopping config watcher background goroutine (context canceled)",
			)
			return

		case <-bw.stopChan:
			slog.Info(
				"Stopping config watcher background goroutine",
			)
			return

		case event, ok := <-bw.watcher.Events:
			if !ok {
				return
			}

			// Clean and resolve event path for atomic writes / symlinks.
			eventPath := filepath.Clean(event.Name)

			realEventPath, err := filepath.EvalSymlinks(eventPath)
			if err == nil {
				eventPath = realEventPath
			}

			if eventPath != bw.configPath {
				continue
			}

			if !event.Has(fsnotify.Write) &&
				!event.Has(fsnotify.Create) &&
				!event.Has(fsnotify.Rename) {
				continue
			}

			latestEvent = event.Name

			// Reset debounce timer.
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(debounceInterval)
			} else {
				if !debounceTimer.Stop() {
					select {
					case <-debounceTimer.C:
					default:
					}
				}

				debounceTimer.Reset(debounceInterval)
			}

			debounceChan = debounceTimer.C

		case <-debounceChan:
			debounceChan = nil

			eventName := latestEvent

			slog.Info(
				"Change detected in config file, re-parsing...",
				"file", eventName,
			)

			// Reload, apply and commit configuration as one
			// serialized operation.
			_, err := bw.manager.ReloadWith(
				func(newCfg *Config) error {
					if onChange != nil {
						if err := onChange(newCfg); err != nil {
							return err
						}
					}

					// Commit to Holder only after successful application.
					if bw.holder != nil {
						bw.holder.Update(newCfg)
					}

					return nil
				},
			)

			if err != nil {
				slog.Error(
					"Failed to apply updated config (retaining previous valid config)",
					"error", err,
				)
				continue
			}

			slog.Info(
				"Configuration successfully applied and committed",
			)

		case err, ok := <-bw.watcher.Errors:
			if !ok {
				return
			}

			slog.Error(
				"Config watcher event loop error",
				"error", err,
			)
		}
	}
}

func (bw *BackgroundWatcher) Stop() error {
	bw.mu.Lock()

	if !bw.stopped {
		bw.stopped = true
		close(bw.stopChan)

		// If Start was never called, there is no goroutine
		// responsible for closing the watcher.
		if !bw.started {
			err := bw.watcher.Close()
			close(bw.doneChan)

			bw.mu.Unlock()
			return err
		}
	}

	done := bw.doneChan

	bw.mu.Unlock()

	// Wait for the watcher goroutine and any active callback.
	<-done

	return nil
}
