package execx

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestKeepAliveLoopTicksAndStopsCleanly(t *testing.T) {
	var count atomic.Int32
	stop := startKeepAliveLoop(context.Background(), 15*time.Millisecond, func(context.Context) error {
		count.Add(1)
		return nil
	})

	deadline := time.Now().Add(500 * time.Millisecond)
	for count.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	stop() // idempotent

	got := count.Load()
	if got < 3 {
		t.Fatalf("expected at least 3 keep-alive ticks, got %d", got)
	}

	// Ensure no further ticks occur after stop().
	time.Sleep(40 * time.Millisecond)
	if after := count.Load(); after != got {
		t.Errorf("ticks continued after stop(): before=%d after=%d", got, after)
	}
}

func TestKeepAliveLoopStopsOnRefreshError(t *testing.T) {
	var count atomic.Int32
	stop := startKeepAliveLoop(context.Background(), 10*time.Millisecond, func(context.Context) error {
		if count.Add(1) >= 2 {
			return errors.New("sudo ticket expired")
		}
		return nil
	})
	defer stop()

	time.Sleep(60 * time.Millisecond)
	if got := count.Load(); got != 2 {
		t.Errorf("expected loop to exit on 2nd tick error, got %d calls", got)
	}
}
