package storagekit

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

type noopObserver struct{}

func (noopObserver) OnOperation(OperationEvent) {}

// KeyHash hashes a user key for telemetry without logging raw keys.
func KeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

func (s *store) observe(op, key string, start time.Time, bytes int64, attempt int, err error, requestID string) {
	code := CodeOf(err)
	ev := OperationEvent{
		Provider:  s.cfg.Provider,
		Op:        op,
		Duration:  time.Since(start),
		Bytes:     bytes,
		Attempt:   attempt,
		Code:      code,
		RequestID: requestID,
	}
	if s.co.logKey {
		ev.KeyHash = key
	} else {
		ev.KeyHash = KeyHash(key)
	}
	if e, ok := AsError(err); ok && e.RequestID != "" {
		ev.RequestID = e.RequestID
	}
	s.co.observer.OnOperation(ev)
}
