// Package domain defines platform-agnostic sentinel errors, structured domain
// error wrappers, enums, Extras namespace validation, 3-state MediaRef, and
// pure domain entity models for Society v2.
package domain

import (
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/eslizn/society/core/event"
)

// Platform-agnostic domain sentinel errors.
// Transport/RPC adapters map these via Argos errmap; core/sdk/provider packages
// must only return these sentinels (optionally wrapped in *DomainError).
var (
	ErrUnsupportedCapability  = errors.New("society: unsupported capability")
	ErrAccountNotReady        = errors.New("society: account not ready")
	ErrWriteDisabled          = errors.New("society: write operations disabled")
	ErrCooldownActive         = errors.New("society: account cooldown active")
	ErrAuthRequired           = errors.New("society: authentication required")
	ErrIdempotencyConflict    = errors.New("society: idempotency key conflict")
	ErrCursorExpired          = errors.New("society: event cursor expired")
	ErrPermissionDenied       = errors.New("society: permission denied")
	ErrNotFound               = errors.New("society: resource not found")
	ErrAlreadyExists          = errors.New("society: resource already exists")
	ErrInvalidArgument        = errors.New("society: invalid argument")
	ErrRateLimited            = errors.New("society: rate limited")
	ErrUpstreamTemporary      = errors.New("society: upstream temporary failure")
	ErrPayloadTooLarge        = errors.New("society: payload too large")
	ErrMaxReentrancyDepth     = event.ErrMaxReentrancyDepth
	ErrRemoteNodeOffline      = errors.New("society: remote bridge node offline")
	ErrPluginValidationFailed = errors.New("society: plugin validation failed")
	ErrSSRFBlocked            = errors.New("society: outbound request blocked by SSRF policy")
)

// DomainError wraps a domain sentinel error with structured human-readable
// message, remediation guidance, retryability hints, and arbitrary details.
type DomainError struct {
	Sentinel    error          `json:"-"`
	Message     string         `json:"message"`
	Remediation string         `json:"remediation,omitempty"`
	Retryable   bool           `json:"retryable,omitempty"`
	RetryAfter  time.Duration  `json:"retry_after,omitempty"`
	Details     map[string]any `json:"details,omitempty"`
}

// Error implements the error interface.
func (e *DomainError) Error() string {
	if e == nil {
		return ""
	}
	switch {
	case e.Sentinel != nil && e.Message != "":
		return fmt.Sprintf("%s: %s", e.Sentinel.Error(), e.Message)
	case e.Message != "":
		return e.Message
	case e.Sentinel != nil:
		return e.Sentinel.Error()
	default:
		return "society: unknown domain error"
	}
}

// Unwrap returns the underlying sentinel error so errors.Is works transparently.
func (e *DomainError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Sentinel
}

// ErrorOption customizes a DomainError constructed via WrapError.
type ErrorOption func(*DomainError)

// WithRemediation attaches an actionable operator/developer remediation hint.
func WithRemediation(remediation string) ErrorOption {
	return func(e *DomainError) {
		e.Remediation = remediation
	}
}

// WithRetryable marks the error as retryable and optionally specifies a RetryAfter delay.
func WithRetryable(retryable bool, retryAfter time.Duration) ErrorOption {
	return func(e *DomainError) {
		e.Retryable = retryable
		e.RetryAfter = retryAfter
	}
}

// WithDetail attaches one structured metadata entry to Details.
func WithDetail(key string, val any) ErrorOption {
	return func(e *DomainError) {
		if e.Details == nil {
			e.Details = make(map[string]any)
		}
		e.Details[key] = val
	}
}

// WithDetails merges a map of structured metadata entries into Details.
func WithDetails(details map[string]any) ErrorOption {
	return func(e *DomainError) {
		if len(details) == 0 {
			return
		}
		if e.Details == nil {
			e.Details = make(map[string]any, len(details))
		}
		maps.Copy(e.Details, details)
	}
}

// NewError constructs a DomainError wrapping sentinel with message.
func NewError(sentinel error, message string) *DomainError {
	return &DomainError{
		Sentinel: sentinel,
		Message:  message,
	}
}

// WrapError constructs a DomainError wrapping sentinel with message and optional metadata.
func WrapError(sentinel error, message string, opts ...ErrorOption) *DomainError {
	e := &DomainError{
		Sentinel: sentinel,
		Message:  message,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	return e
}

// AsDomainError extracts a *DomainError from err if present in its unwrap chain.
func AsDomainError(err error) (*DomainError, bool) {
	var de *DomainError
	if errors.As(err, &de) {
		return de, true
	}
	return nil, false
}

// IsRetryable reports whether err is marked retryable via DomainError or matches
// an inherently transient sentinel (ErrRateLimited, ErrUpstreamTemporary, ErrCooldownActive).
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	if de, ok := AsDomainError(err); ok {
		return de.Retryable
	}
	return errors.Is(err, ErrRateLimited) ||
		errors.Is(err, ErrUpstreamTemporary) ||
		errors.Is(err, ErrCooldownActive)
}

// RetryAfterOf returns the suggested retry delay from err if carried on a DomainError.
func RetryAfterOf(err error) time.Duration {
	if de, ok := AsDomainError(err); ok {
		return de.RetryAfter
	}
	return 0
}
