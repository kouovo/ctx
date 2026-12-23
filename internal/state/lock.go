package state

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"
)

const lockPollInterval = 5 * time.Millisecond

// Lock takes the exclusive writer lock of the data directory, waiting at most
// wait for another holder. Closing the result releases it; the kernel also
// releases it when the process dies, so a crash never leaves a stale lock.
//
// The lock is on the directory itself, so it leaves no lock file in a synced
// or versioned data directory. It is not reentrant: a second Lock in the same
// process waits like any other.
func Lock(dir string, wait time.Duration) (io.Closer, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create ctx dir: %w", err)
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("open ctx dir: %w", err)
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		busy := errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR)
		if !busy || time.Now().After(deadline) {
			return nil, errors.Join(fmt.Errorf("lock %s (waited up to %s): %w", dir, wait, err), f.Close())
		}
		time.Sleep(lockPollInterval)
	}
}
