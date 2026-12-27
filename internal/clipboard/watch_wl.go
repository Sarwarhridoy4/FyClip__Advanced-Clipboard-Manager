//go:build linux

package clipboard

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// watchWlClipboard implements event-driven monitoring on Wayland via
// `wl-paste --watch`: the watch command appends a byte to a FIFO on
// every clipboard change, and a reader goroutine turns each byte
// into an onChange callback — zero polling reads while idle
// (Phase 3). Returns ok=false if wl-paste cannot be kept running.
func watchWlClipboard(ctx context.Context, onChange, onDead func()) (func(), bool) {
	dir, err := os.MkdirTemp("", "fyclip-watch-*")
	if err != nil {
		return nil, false
	}
	fifo := filepath.Join(dir, "changed")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		os.RemoveAll(dir)
		return nil, false
	}

	script := "printf x > " + shellQuote(fifo)
	cmd := exec.CommandContext(ctx, "wl-paste", "--watch", "sh", "-c", script)
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, false
	}

	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()

	// Grace period: a wl-paste that cannot reach the compositor
	// exits immediately; treat that as "no watcher".
	select {
	case <-done:
		os.RemoveAll(dir)
		return nil, false
	case <-time.After(300 * time.Millisecond):
	case <-ctx.Done():
		os.RemoveAll(dir)
		return nil, false
	}

	var stopped atomic.Bool
	// O_RDWR so Open never blocks waiting for a writer and Read
	// blocks (via the runtime poller) until a change byte arrives;
	// closing the file from stop() wakes the reader.
	f, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		os.RemoveAll(dir)
		return nil, false
	}
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				onChange()
			}
			if err != nil {
				return
			}
		}
	}()

	// If wl-paste dies later, notify exactly once.
	go func() {
		<-done
		if !stopped.Load() && onDead != nil {
			onDead()
		}
	}()

	var once sync.Once
	stop := func() {
		once.Do(func() {
			stopped.Store(true)
			_ = f.Close()
			os.RemoveAll(dir)
		})
	}
	return stop, true
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
