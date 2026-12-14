package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	defaultLockTimeout = 15 * time.Second
	defaultLockPoll    = 50 * time.Millisecond
)

// acquireSlotLock serializes local capacity checks and launches on this machine
// using an OS-backed file lock that the kernel releases automatically on process
// exit or crash, preventing both live-lock theft and concurrent local slot races.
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

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open slot lock %s: %w", lockPath, err)
	}

	deadline := time.Now().Add(timeout)
	for {
		locked, lockErr := tryLockFile(f)
		if lockErr != nil {
			_ = f.Close()
			return nil, fmt.Errorf("acquire slot lock %s: %w", lockPath, lockErr)
		}
		if locked {
			return func() {
				_ = unlockFile(f)
				_ = f.Close()
			}, nil
		}

		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("another labrig launch is in progress; timed out waiting for local lock (%s)", lockPath)
		}

		timer := time.NewTimer(defaultLockPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = f.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
