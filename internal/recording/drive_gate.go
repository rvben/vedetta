package recording

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

const (
	// driveTimeout is how long opening a drive may take before everything that
	// needs it goes on without it.
	driveTimeout = 5 * time.Second
	// maxDriveRetry bounds the growing interval between attempts to open a
	// drive that does not answer. Every attempt can occupy a thread for good.
	maxDriveRetry = 10 * time.Minute
)

// driveGate opens one drive and limits how long anyone waits for it. A disk can
// block an open indefinitely without failing it, and an open that blocks cannot
// be cancelled. After the first one that takes too long, later callers get the
// error at once, so none of them holds a lock or a request while the disk hangs.
type driveGate struct {
	path    string
	timeout time.Duration // zero means driveTimeout, only tests set it

	mu    sync.Mutex
	stall *driveStall // nil while the drive answers
}

type driveStall struct {
	since    time.Time
	retryAt  time.Time
	interval time.Duration
	answered chan struct{} // closed when an open returns, with or without an error
}

// driveAttempt is one call of open. Its fields are guarded by driveGate.mu until
// done is closed.
type driveAttempt struct {
	done      chan struct{}
	abandoned bool
	root      *os.Root
	err       error
}

// driveStalledError reports a drive that neither answers nor fails.
type driveStalledError struct {
	path     string
	retryAt  time.Time
	answered <-chan struct{}
}

func (e *driveStalledError) Error() string {
	return fmt.Sprintf("the drive at %q does not answer", e.path)
}

func (e *driveStalledError) Unwrap() error { return errVolumeUnavailable }

func isDriveStalled(err error) bool {
	_, stalled := errors.AsType[*driveStalledError](err)
	return stalled
}

// WaitForDrive reports whether an operation that failed with err is worth
// repeating because its drive did not answer. It returns once the drive has
// answered or is due for another attempt, and false for every other error or
// when ctx ends. The caller must not hold a lock that others need.
func WaitForDrive(ctx context.Context, err error) bool {
	stalled, ok := errors.AsType[*driveStalledError](err)
	if !ok {
		return false
	}
	retry := time.NewTimer(time.Until(stalled.retryAt))
	defer retry.Stop()
	select {
	case <-stalled.answered:
	case <-retry.C:
	case <-ctx.Done():
	}
	return ctx.Err() == nil
}

// open runs fn, which opens the drive and may do a little work on it. It
// returns a *driveStalledError when fn takes too long or an earlier call has
// not returned yet. fn then goes on in the background and its root is closed.
func (g *driveGate) open(fn func() (*os.Root, error)) (*os.Root, error) {
	g.mu.Lock()
	if g.stall != nil {
		defer g.mu.Unlock()
		// The drive can have been mounted anew while the old open still hangs.
		if now := time.Now(); !now.Before(g.stall.retryAt) {
			g.stall.interval = min(2*g.stall.interval, maxDriveRetry)
			g.stall.retryAt = now.Add(g.stall.interval)
			go g.run(fn, &driveAttempt{abandoned: true})
		}
		return nil, g.stalledError()
	}
	g.mu.Unlock()

	timeout := driveTimeout
	if g.timeout > 0 {
		timeout = g.timeout
	}
	attempt := &driveAttempt{done: make(chan struct{})}
	go g.run(fn, attempt)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-attempt.done:
		return attempt.root, attempt.err
	case <-timer.C:
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	select {
	case <-attempt.done:
		return attempt.root, attempt.err
	default:
	}
	attempt.abandoned = true
	if g.stall == nil {
		now := time.Now()
		g.stall = &driveStall{
			since:    now.Add(-timeout),
			retryAt:  now.Add(timeout),
			interval: timeout,
			answered: make(chan struct{}),
		}
		slog.Error("media drive does not answer, going on without it", "path", g.path, "waited", timeout)
	}
	return nil, g.stalledError()
}

func (g *driveGate) run(fn func() (*os.Root, error), attempt *driveAttempt) {
	root, err := fn()

	g.mu.Lock()
	if g.stall != nil {
		slog.Info("media drive answered", "path", g.path, "waited", time.Since(g.stall.since).Round(time.Second))
		close(g.stall.answered)
		g.stall = nil
	}
	abandoned := attempt.abandoned
	if !abandoned {
		attempt.root, attempt.err = root, err
		close(attempt.done)
	}
	g.mu.Unlock()

	if abandoned && root != nil {
		root.Close()
	}
}

// stalledError describes the current stall. The caller holds g.mu.
func (g *driveGate) stalledError() error {
	return &driveStalledError{path: g.path, retryAt: g.stall.retryAt, answered: g.stall.answered}
}
