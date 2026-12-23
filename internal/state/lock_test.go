package state

import (
	"errors"
	"syscall"
	"testing"
	"time"
)

func TestLockExcludesSecondHolderUntilClosed(t *testing.T) {
	dir := t.TempDir()
	held, err := Lock(dir, 0)
	if err != nil {
		t.Fatalf("first Lock: %v", err)
	}
	if _, err := Lock(dir, 20*time.Millisecond); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("second Lock error = %v, want EWOULDBLOCK", err)
	}
	if err := held.Close(); err != nil {
		t.Fatalf("release: %v", err)
	}
	again, err := Lock(dir, 0)
	if err != nil {
		t.Fatalf("Lock after release: %v", err)
	}
	if err := again.Close(); err != nil {
		t.Fatalf("release again: %v", err)
	}
}
