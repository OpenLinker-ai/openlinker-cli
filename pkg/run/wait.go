package runcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	openlinker "github.com/OpenLinker-ai/openlinker-go"
)

type pollPolicy struct {
	initial    time.Duration
	max        time.Duration
	factor     float64
	perRequest time.Duration
}

var waitPolicy = pollPolicy{initial: 500 * time.Millisecond, max: 3 * time.Second, factor: 1.5, perRequest: 15 * time.Second}

func isTerminalStatus(status string) bool {
	switch strings.TrimSpace(status) {
	case "success", "failed", "timeout", "canceled":
		return true
	}
	return false
}

func waitForRun(ctx context.Context, client *openlinker.Client, created *openlinker.RunResponse, timeout time.Duration) (*openlinker.RunResponse, error) {
	if isTerminalStatus(created.Status) {
		return created, nil
	}
	runID := strings.TrimSpace(created.RunID)
	if runID == "" {
		return created, errors.New("run created without run_id; cannot wait for it")
	}
	replayed := created.Replayed
	last := created
	delay := waitPolicy.initial
	for {
		if err := sleepContext(ctx, delay); err != nil {
			return last, stoppedWaiting(ctx, runID, last, timeout)
		}
		next := nextDelay(delay)
		requestCtx, cancel := context.WithTimeout(ctx, waitPolicy.perRequest)
		run, err := client.GetRun(requestCtx, runID)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return last, stoppedWaiting(ctx, runID, last, timeout)
			}
			retry, after := retryablePollError(err)
			if !retry {
				return last, pollFailure(runID, err)
			}
			if after > next {
				next = after
			}
			delay = next
			continue
		}
		if strings.TrimSpace(run.RunID) != runID {
			return last, fmt.Errorf("waiting for run %s: Core returned run %q", runID, run.RunID)
		}
		run.Replayed = run.Replayed || replayed
		last = run
		if isTerminalStatus(run.Status) {
			return run, nil
		}
		delay = next
	}
}

func nextDelay(delay time.Duration) time.Duration {
	next := time.Duration(float64(delay) * waitPolicy.factor)
	if next > waitPolicy.max {
		return waitPolicy.max
	}
	return next
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func retryablePollError(err error) (bool, time.Duration) {
	var apiErr *openlinker.Error
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode == http.StatusTooManyRequests || apiErr.StatusCode >= http.StatusInternalServerError {
			return true, apiErr.RetryAfter
		}
		return false, 0
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true, 0
	}
	var netErr net.Error
	return errors.As(err, &netErr), 0
}

func stoppedWaiting(ctx context.Context, runID string, last *openlinker.RunResponse, timeout time.Duration) error {
	status := strings.TrimSpace(last.Status)
	if status == "" {
		status = "unknown"
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("run %s is still %s after %s; check it with: openlinker runs get --id %s (or raise --timeout)", runID, status, timeout, runID)
	}
	return fmt.Errorf("stopped waiting for run %s (%s); the run continues on OpenLinker; check it with: openlinker runs get --id %s", runID, status, runID)
}

func pollFailure(runID string, err error) error {
	var apiErr *openlinker.Error
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden {
		return fmt.Errorf("waiting for run %s: %w; waiting needs the runs:read grant (or use --async to return without waiting)", runID, err)
	}
	return fmt.Errorf("waiting for run %s: %w", runID, err)
}
