// Package connectrpc wires Society v2's core/engine to Argos native ConnectRPC
// services, centralized domain error mapping (errmap), and optional API key auth.
package connectrpc

import (
	"encoding/json"
	stderrors "errors"
	"maps"
	"time"

	argoserr "github.com/argos-io/argos/core/errors"
	"github.com/argos-io/argos/plugin/governance/errmap"
	"github.com/eslizn/society/core/domain"
)

// ErrorInfoDetailType is the canonical Argos error Detail Type carrying
// Society domain error sentinel identity, remediation, retry hints, and
// structured details across ConnectRPC wire boundaries.
const ErrorInfoDetailType = "society.v1.ErrorInfo"

type sentinelSpec struct {
	sentinel         error
	name             string
	code             argoserr.Code
	defaultRetryable bool
}

var sentinelTable = []sentinelSpec{
	{domain.ErrUnsupportedCapability, "ErrUnsupportedCapability", argoserr.CodeUnimplemented, false},
	{domain.ErrAccountNotReady, "ErrAccountNotReady", argoserr.CodeFailedPrecondition, false},
	{domain.ErrWriteDisabled, "ErrWriteDisabled", argoserr.CodeFailedPrecondition, false},
	{domain.ErrCooldownActive, "ErrCooldownActive", argoserr.CodeFailedPrecondition, true},
	{domain.ErrAuthRequired, "ErrAuthRequired", argoserr.CodeFailedPrecondition, false},
	{domain.ErrCursorExpired, "ErrCursorExpired", argoserr.CodeFailedPrecondition, false},
	{domain.ErrRemoteNodeOffline, "ErrRemoteNodeOffline", argoserr.CodeFailedPrecondition, true},
	{domain.ErrMaxReentrancyDepth, "ErrMaxReentrancyDepth", argoserr.CodeFailedPrecondition, false},
	{domain.ErrIdempotencyConflict, "ErrIdempotencyConflict", argoserr.CodeAlreadyExists, false},
	{domain.ErrPermissionDenied, "ErrPermissionDenied", argoserr.CodePermissionDenied, false},
	{domain.ErrNotFound, "ErrNotFound", argoserr.CodeNotFound, false},
	{domain.ErrAlreadyExists, "ErrAlreadyExists", argoserr.CodeAlreadyExists, false},
	{domain.ErrInvalidArgument, "ErrInvalidArgument", argoserr.CodeInvalidArgument, false},
	{domain.ErrPluginValidationFailed, "ErrPluginValidationFailed", argoserr.CodeInvalidArgument, false},
	{domain.ErrSSRFBlocked, "ErrSSRFBlocked", argoserr.CodeInvalidArgument, false},
	{domain.ErrPayloadTooLarge, "ErrPayloadTooLarge", argoserr.CodeInvalidArgument, false},
	{domain.ErrRateLimited, "ErrRateLimited", argoserr.CodeResourceExhausted, true},
	{domain.ErrUpstreamTemporary, "ErrUpstreamTemporary", argoserr.CodeUnavailable, true},
}

// SentinelName returns the canonical sentinel identifier for err, or "" if
// err does not match a known core/domain sentinel.
func SentinelName(err error) string {
	if spec, ok := matchSentinel(err); ok {
		return spec.name
	}
	return ""
}

func matchSentinel(err error) (sentinelSpec, bool) {
	if err == nil {
		return sentinelSpec{}, false
	}
	for _, spec := range sentinelTable {
		if stderrors.Is(err, spec.sentinel) {
			return spec, true
		}
	}
	return sentinelSpec{}, false
}

// NewErrorMapper constructs the centralized Argos errmap.Mapper translating
// all core/domain sentinel errors and *domain.DomainError wrappers into
// canonical *argoserr.Error values preserving Remediation, Retryable,
// RetryAfter, and structured ErrorInfo details for ConnectRPC round-trips.
func NewErrorMapper() *errmap.Mapper {
	rules := make([]errmap.Matcher, 0, len(sentinelTable)+1)

	// Structured *domain.DomainError matcher runs first so rich metadata
	// (Message, Remediation, Retryable, RetryAfter, Details) is preserved.
	rules = append(rules, errmap.As(func(de *domain.DomainError) *argoserr.Error {
		if de == nil {
			return nil
		}
		spec, ok := matchSentinel(de)
		code := argoserr.CodeInternal
		sentinelName := ""
		retryable := de.Retryable
		if ok {
			code = spec.code
			sentinelName = spec.name
			if !retryable && spec.defaultRetryable && de.RetryAfter > 0 {
				retryable = true
			}
		}

		msg := de.Message
		if msg == "" {
			msg = errmap.GenericMessage(code)
		}

		ae := argoserr.Wrap(code, msg, de).WithDomain(argoserr.DomainBusiness)
		if de.Remediation != "" {
			ae = ae.WithRemediation(de.Remediation)
		}
		if retryable {
			ae = ae.WithRetryable(true)
		}
		if de.RetryAfter > 0 {
			ae = ae.WithRetryAfter(de.RetryAfter)
		}
		ae = ae.WithDetails(buildErrorInfoDetail(sentinelName, de.Remediation, retryable, de.RetryAfter, de.Details))
		return ae
	}))

	// Bare sentinel fallback rules so unwrapped domain sentinels map cleanly
	// without leaking raw error text.
	for _, spec := range sentinelTable {
		s := spec
		rules = append(rules, errmap.Func(func(err error) (*argoserr.Error, bool) {
			if !stderrors.Is(err, s.sentinel) {
				return nil, false
			}
			ae := argoserr.Wrap(s.code, errmap.GenericMessage(s.code), err).
				WithDomain(argoserr.DomainBusiness)
			if s.defaultRetryable {
				ae = ae.WithRetryable(true)
			}
			ae = ae.WithDetails(buildErrorInfoDetail(s.name, "", s.defaultRetryable, 0, nil))
			return ae, true
		}))
	}

	return errmap.New(rules...).WithFallback(argoserr.CodeInternal, "internal error")
}

// ErrorInfo is the wire-safe structured payload carried in Detail.Value under
// Type == ErrorInfoDetailType so domain sentinel identity, remediation, retry
// guidance, and metadata survive Argos errors.Sanitize and ConnectRPC encoding.
type ErrorInfo struct {
	Sentinel     string         `json:"sentinel,omitempty"`
	Remediation  string         `json:"remediation,omitempty"`
	Retryable    bool           `json:"retryable,omitempty"`
	RetryAfterMs int64          `json:"retry_after_ms,omitempty"`
	Details      map[string]any `json:"details,omitempty"`
}

// DecodeErrorInfo extracts Society's structured ErrorInfo from an Argos error.
func DecodeErrorInfo(err error) (ErrorInfo, bool) {
	if err == nil {
		return ErrorInfo{}, false
	}
	ae := argoserr.From(err)
	for _, d := range ae.Details {
		if d.Type != ErrorInfoDetailType {
			continue
		}
		if len(d.Value) > 0 {
			var info ErrorInfo
			if uErr := json.Unmarshal(d.Value, &info); uErr == nil {
				return info, true
			}
		}
	}
	return ErrorInfo{}, false
}

func buildErrorInfoDetail(
	sentinel string,
	remediation string,
	retryable bool,
	retryAfter time.Duration,
	details map[string]any,
) argoserr.Detail {
	info := ErrorInfo{
		Sentinel:     sentinel,
		Remediation:  remediation,
		Retryable:    retryable,
		RetryAfterMs: retryAfter.Milliseconds(),
		Details:      maps.Clone(details),
	}
	raw, _ := json.Marshal(info)
	debug := make(map[string]any, 5)
	if sentinel != "" {
		debug["sentinel"] = sentinel
	}
	if remediation != "" {
		debug["remediation"] = remediation
	}
	if retryable {
		debug["retryable"] = true
	}
	if retryAfter > 0 {
		debug["retry_after_ms"] = retryAfter.Milliseconds()
	}
	if len(details) > 0 {
		debug["details"] = maps.Clone(details)
	}
	return argoserr.Detail{
		Type:  ErrorInfoDetailType,
		Value: raw,
		Debug: debug,
	}
}

var defaultErrorMapper = NewErrorMapper()

// MapError translates err using the canonical Society domain error mapper.
func MapError(err error) error {
	return defaultErrorMapper.Map(err)
}
