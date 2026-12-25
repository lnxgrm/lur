package execx

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"time"
)

const sudoKeepAliveInterval = 60 * time.Second

// StartSudoKeepAlive refreshes sudo credentials once interactively (`sudo -v`)
// and keeps the sudo ticket alive in the background every 60s until stop() is called.
func StartSudoKeepAlive(ctx context.Context) func() {
	if os.Geteuid() == 0 {
		return func() {}
	}
	if _, err := exec.LookPath("sudo"); err != nil {
		return func() {}
	}

	initCmd := exec.CommandContext(ctx, "sudo", "-v")
	initCmd.Stdin = os.Stdin
	initCmd.Stdout = os.Stdout
	initCmd.Stderr = os.Stderr
	if err := initCmd.Run(); err != nil {
		return func() {}
	}

	return startKeepAliveLoop(ctx, sudoKeepAliveInterval, func(loopCtx context.Context) error {
		cmd := exec.CommandContext(loopCtx, "sudo", "-n", "-v")
		return cmd.Run()
	})
}

func startKeepAliveLoop(parent context.Context, interval time.Duration, refresh func(context.Context) error) func() {
	if interval <= 0 || refresh == nil {
		return func() {}
	}
	loopCtx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	wg.Add(1)

	go func() {
		defer wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				if err := refresh(loopCtx); err != nil {
					return
				}
			}
		}
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			wg.Wait()
		})
	}
}
