package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	defaultLockTimeout  = 15 * time.Second
	defaultLockStaleAge = 2 * time.Minute
	defaultLockPoll     = 50 * time.Millisecond
)

// acquireSlotLock serializes local capacity checks and launches on this machine
// using an atomic lockfile so concurrent `labrig up` runs cannot both claim the
// final local slot before either starts.
func acquireSlotLock(ctx context.Context, lockPath string, timeout time.Duration) (func(), error) {
	if lockPath == "" {
		return func() {}, nil
	}
	if timeout <= 0 {
		timeout = defaultLockTimeout
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("prepare slot lock directory: %w", err)
	}

	deadline := time.Now().Add(timeout)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "pid=%d\ntime=%s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano))
			_ = f.Close()
			return func() {
				_ = os.Remove(lockPath)
			}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("acquire slot lock %s: %w", lockPath, err)
		}

		// Clean up abandoned locks left by a crashed process.
		if info, statErr := os.Stat(lockPath); statErr == nil {
			if time.Since(info.ModTime()) > defaultLockStaleAge {
				_ = os.Remove(lockPath)
				continue
			}
		}

		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timed out waiting for local labrig launch lock (%s)", lockPath)
		}

		timer := time.NewTimer(defaultLockPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
