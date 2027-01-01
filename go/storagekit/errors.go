package storagekit

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Code is the normalized, cross-language error code.
type Code string

const (
	NotFound            Code = "NotFound"
	AccessDenied        Code = "AccessDenied"
	AlreadyExists       Code = "AlreadyExists"
	PreconditionFailed  Code = "PreconditionFailed"
	InvalidArgument     Code = "InvalidArgument"
	Unsupported         Code = "Unsupported"
	Throttled           Code = "Throttled"
	Timeout             Code = "Timeout"
	Internal            Code = "Internal"
	Cancelled           Code = "Cancelled"
	Closed              Code = "Closed"
)

// Error is the normalized storage error. Error() never contains credentials,
// signatures or presigned URLs.
type Error struct {
	Code      Code
	Provider  string
	Op        string
	Key       string
	RequestID string
	Temporary bool
	Cause     error
}

func (e *Error) Error() string {
	parts := []string{
		"storagekit:",
		"provider=" + valueOr(e.Provider, "-"),
		"op=" + valueOr(e.Op, "-"),
		"code=" + valueOr(string(e.Code), "Internal"),
	}
	if e.Temporary {
		parts = append(parts, "temporary=true")
	}
	if e.RequestID != "" {
		parts = append(parts, "request_id="+e.RequestID)
	}
	if e.Key != "" {
		parts = append(parts, "key="+e.Key)
	}
	if e.Cause != nil {
		parts = append(parts, "cause="+redactCause(e.Cause.Error()))
	}
	return strings.Join(parts, " ")
}

func (e *Error) Unwrap() error { return e.Cause }

func valueOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// redactCause strips query strings, Authorization and token-like values from
// underlying error messages so presigned URLs never appear in error summaries.
func redactCause(s string) string {
	if idx := strings.Index(s, "?"); idx >= 0 {
		tail := s[idx+1:]
		if strings.ContainsAny(tail, "=&") {
			s = s[:idx] + "?<redacted>"
		}
	}
	lower := strings.ToLower(s)
	for _, marker := range []string{"authorization", "secret_access_key", "secret_key", "session_token", "x-amz-signature", "signature="} {
		if strings.Contains(lower, marker) {
			return "<redacted>"
		}
	}
	return s
}

// CodeOf extracts the normalized Code from err, or Internal for unknown errors.
func CodeOf(err error) Code {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return Cancelled
	}
	return Internal
}

// AsError returns the *Error in err, if any.
func AsError(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}

// IsTemporary reports whether err is retryable on an idempotent operation.
func IsTemporary(err error) bool {
	e, ok := AsError(err)
	return ok && e.Temporary
}

// RetryAfterError may be implemented by backend errors that carry Retry-After.
type RetryAfterError interface {
	RetryAfter() string
}

// NewError builds a normalized error and sets Temporary from spec/errors.yaml.
func NewError(code Code, provider, op, key string, cause error) *Error {
	return &Error{
		Code:      code,
		Provider:  provider,
		Op:        op,
		Key:       key,
		Temporary: temporaryCodes[code],
		Cause:     cause,
	}
}

var temporaryCodes = map[Code]bool{
	Throttled: true,
	Timeout:   true,
	Internal:  true,
}

// Normalize maps a backend error to a normalized *Error. Backends should pass
// provider/op/key and an error that either is already *Error or exposes a
// backend code via ClassifyBackendError.
func Normalize(err error, provider, op, key string) error {
	if err == nil {
		return nil
	}
	if e, ok := AsError(err); ok {
		if e.Provider == "" {
			e.Provider = provider
		}
		if e.Op == "" {
			e.Op = op
		}
		if e.Key == "" {
			e.Key = key
		}
		return e
	}
	code := ClassifyBackendError(err)
	return NewError(code, provider, op, key, err)
}

// ClassifyBackendError maps OpenDAL error codes / HTTP status strings to Codes.
// Accepts either a BackendCode() string or falls back to message heuristics.
func ClassifyBackendError(err error) Code {
	if err == nil {
		return ""
	}
	if c, ok := err.(interface{ BackendCode() string }); ok {
		if code, ok := backendCodeMap[c.BackendCode()]; ok {
			return code
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return Cancelled
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "notfound"), strings.Contains(msg, "noSuchKey"), strings.Contains(msg, "nosuchkey"), strings.Contains(msg, "nosuchbucket"), strings.Contains(msg, "404 "), strings.Contains(msg, "404:"):
		return NotFound
	case strings.Contains(msg, "permissiondenied"), strings.Contains(msg, "accessdenied"), strings.Contains(msg, "access denied"), strings.Contains(msg, "signature"), strings.Contains(msg, "403 "), strings.Contains(msg, "403:"):
		return AccessDenied
	case strings.Contains(msg, "conditionnotmatch"), strings.Contains(msg, "preconditionfailed"), strings.Contains(msg, "412 "), strings.Contains(msg, "412:"):
		return PreconditionFailed
	case strings.Contains(msg, "alreadyexists"), strings.Contains(msg, "409 "), strings.Contains(msg, "409:"):
		return AlreadyExists
	case strings.Contains(msg, "unsupported"), strings.Contains(msg, "not supported"), strings.Contains(msg, "capability"):
		return Unsupported
	case strings.Contains(msg, "ratelimited"), strings.Contains(msg, "slowdown"), strings.Contains(msg, "throttl"), strings.Contains(msg, "429 "), strings.Contains(msg, "503 "):
		return Throttled
	case strings.Contains(msg, "configinvalid"), strings.Contains(msg, "invalidargument"), strings.Contains(msg, "invalid "), strings.Contains(msg, "400 "), strings.Contains(msg, "400:"):
		return InvalidArgument
	case strings.Contains(msg, "canceled"), strings.Contains(msg, "cancelled"):
		return Cancelled
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline"):
		return Timeout
	default:
		return Internal
	}
}

var backendCodeMap = map[string]Code{
	"NotFound":           NotFound,
	"PermissionDenied":   AccessDenied,
	"ConfigInvalid":      InvalidArgument,
	"AlreadyExists":      AlreadyExists,
	"RateLimited":        Throttled,
	"ConditionNotMatch":  PreconditionFailed,
	"Unsupported":        Unsupported,
	"IsADirectory":       InvalidArgument,
	"NotADirectory":      InvalidArgument,
	"IsSameFile":         AlreadyExists,
	"RangeNotSatisfied":  InvalidArgument,
	"ChecksumMismatch":   Internal,
	"Conflict":           Internal,
	"Unexpected":         Internal,
	"Cancelled":          Cancelled,
	"Timeout":            Timeout,
	"Throttled":          Throttled,
	"Internal":           Internal,
	"InvalidArgument":    InvalidArgument,
	"AccessDenied":       AccessDenied,
	"PreconditionFailed": PreconditionFailed,
	"Closed":             Closed,
}

// BackendCodeError carries an OpenDAL / vendor error code name.
type BackendCodeError struct {
	CodeName  string
	Message   string
	RequestID string
	RetryAft  string
}

func (e *BackendCodeError) Error() string { return e.CodeName + " " + e.Message }
func (e *BackendCodeError) BackendCode() string { return e.CodeName }
func (e *BackendCodeError) RetryAfter() string  { return e.RetryAft }

// FormatSummary is used by tests to assert the RFC §10.1 summary format.
func FormatSummary(e *Error) string { return fmt.Sprint(e) }
