package storagekit

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"
)

// DoRetry executes fn with exponential full-jitter backoff. It returns the
// number of attempts and the last normalized error (if any).
// reset is called before each retry (e.g. to rewind a replayable io.Reader);
// if reset returns an error, retrying stops.
func DoRetry(
	ctx context.Context,
	provider, op, key string,
	maxAttempts int,
	baseDelay, maxDelay time.Duration,
	multiplier float64,
	retryAfter func(error) time.Duration,
	idempotent bool,
	reset func() error,
	fn func(attempt int) error,
) (int, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	if baseDelay <= 0 {
		baseDelay = 200 * time.Millisecond
	}
	if maxDelay <= 0 {
		maxDelay = 2 * time.Second
	}
	if multiplier <= 1 {
		multiplier = 2
	}
	var lastErr *Error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return attempt - 1, contextError(err, provider, op, key)
		}
		if attempt > 1 && reset != nil {
			if err := reset(); err != nil {
				return attempt - 1, Normalize(lastErr, provider, op, key)
			}
		}
		err := fn(attempt)
		if err == nil {
			return attempt, nil
		}
		lastErr, _ = Normalize(err, provider, op, key).(*Error)
		if !idempotent || !IsTemporary(lastErr) || attempt == maxAttempts {
			return attempt, lastErr
		}
		delay := backoff(attempt, baseDelay, maxDelay, multiplier)
		if ra := retryAfterDelay(lastErr.Cause, retryAfter); ra > delay {
			delay = ra
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return attempt, contextError(ctx.Err(), provider, op, key)
		case <-timer.C:
		}
	}
	return maxAttempts, lastErr
}

func backoff(attempt int, base, max time.Duration, multiplier float64) time.Duration {
	cap := float64(base) * math.Pow(multiplier, float64(attempt-1))
	if cap > float64(max) || math.IsNaN(cap) {
		cap = float64(max)
	}
	return time.Duration(rand.Int64N(int64(cap) + 1))
}

func retryAfterDelay(cause error, fn func(error) time.Duration) time.Duration {
	if fn != nil {
		if d := fn(cause); d > 0 {
			return d
		}
	}
	var rae RetryAfterError
	if errors.As(cause, &rae) {
		return ParseRetryAfter(rae.RetryAfter())
	}
	return 0
}

// ParseRetryAfter parses a Retry-After header in seconds or HTTP-date form.
func ParseRetryAfter(s string) time.Duration {
	if s == "" {
		return 0
	}
	if secs, err := strconv.ParseFloat(s, 64); err == nil && secs >= 0 {
		return time.Duration(secs * float64(time.Second))
	}
	if t, err := http.ParseTime(s); err == nil {
		return max(0, time.Until(t))
	}
	return 0
}

func contextError(err error, provider, op, key string) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return NewError(Timeout, provider, op, key, err)
	}
	return NewError(Cancelled, provider, op, key, err)
}
