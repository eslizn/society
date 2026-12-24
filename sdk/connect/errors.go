package connectsdk

import (
	"encoding/json"
	stderrors "errors"
	"time"

	argoserr "github.com/argos-io/argos/core/errors"
	"github.com/eslizn/society/core/domain"
)

const errorInfoDetailType = "society.v1.ErrorInfo"

type wireErrorInfo struct {
	Sentinel     string         `json:"sentinel,omitempty"`
	Remediation  string         `json:"remediation,omitempty"`
	Retryable    bool           `json:"retryable,omitempty"`
	RetryAfterMs int64          `json:"retry_after_ms,omitempty"`
	Details      map[string]any `json:"details,omitempty"`
}

var sentinelByName = map[string]error{
	"ErrUnsupportedCapability":  domain.ErrUnsupportedCapability,
	"ErrAccountNotReady":        domain.ErrAccountNotReady,
	"ErrWriteDisabled":          domain.ErrWriteDisabled,
	"ErrCooldownActive":         domain.ErrCooldownActive,
	"ErrAuthRequired":           domain.ErrAuthRequired,
	"ErrCursorExpired":          domain.ErrCursorExpired,
	"ErrRemoteNodeOffline":      domain.ErrRemoteNodeOffline,
	"ErrMaxReentrancyDepth":     domain.ErrMaxReentrancyDepth,
	"ErrIdempotencyConflict":    domain.ErrIdempotencyConflict,
	"ErrPermissionDenied":       domain.ErrPermissionDenied,
	"ErrNotFound":               domain.ErrNotFound,
	"ErrAlreadyExists":          domain.ErrAlreadyExists,
	"ErrInvalidArgument":        domain.ErrInvalidArgument,
	"ErrPluginValidationFailed": domain.ErrPluginValidationFailed,
	"ErrSSRFBlocked":            domain.ErrSSRFBlocked,
	"ErrPayloadTooLarge":        domain.ErrPayloadTooLarge,
	"ErrRateLimited":            domain.ErrRateLimited,
	"ErrUpstreamTemporary":      domain.ErrUpstreamTemporary,
}

// fromRPCError translates an Argos ConnectRPC error back into the matching
// *domain.DomainError (preserving exact sentinel identity, Remediation,
// Retryable, RetryAfter, and structured Details) so local and remote SDK
// callers observe identical domain error semantics.
func fromRPCError(err error) error {
	if err == nil {
		return nil
	}
	var ae *argoserr.Error
	if !stderrors.As(err, &ae) || ae == nil {
		return err
	}

	var info wireErrorInfo
	var hasInfo bool
	for _, d := range ae.Details {
		if d.Type != errorInfoDetailType {
			continue
		}
		if len(d.Value) > 0 && json.Unmarshal(d.Value, &info) == nil {
			hasInfo = true
			break
		}
		if len(d.Debug) > 0 {
			if raw, mErr := json.Marshal(d.Debug); mErr == nil && json.Unmarshal(raw, &info) == nil {
				hasInfo = true
				break
			}
		}
	}

	var sentinel error
	if hasInfo && info.Sentinel != "" {
		sentinel = sentinelByName[info.Sentinel]
	}
	if sentinel == nil {
		sentinel = fallbackSentinelForCode(ae.Code)
	}
	if sentinel == nil {
		return err
	}

	opts := make([]domain.ErrorOption, 0, 3)
	remediation := ae.Remediation
	if hasInfo && info.Remediation != "" {
		remediation = info.Remediation
	}
	if remediation != "" {
		opts = append(opts, domain.WithRemediation(remediation))
	}

	retryable := ae.Retryable
	retryAfter := ae.RetryAfter
	if hasInfo {
		if info.Retryable {
			retryable = true
		}
		if info.RetryAfterMs > 0 {
			retryAfter = time.Duration(info.RetryAfterMs) * time.Millisecond
		}
	}
	if retryable || retryAfter > 0 {
		opts = append(opts, domain.WithRetryable(retryable, retryAfter))
	}
	if hasInfo && len(info.Details) > 0 {
		opts = append(opts, domain.WithDetails(info.Details))
	}

	return domain.WrapError(sentinel, ae.Message, opts...)
}

func fallbackSentinelForCode(code argoserr.Code) error {
	switch code {
	case argoserr.CodeUnimplemented:
		return domain.ErrUnsupportedCapability
	case argoserr.CodeNotFound:
		return domain.ErrNotFound
	case argoserr.CodeAlreadyExists:
		return domain.ErrAlreadyExists
	case argoserr.CodeInvalidArgument, argoserr.CodeOutOfRange:
		return domain.ErrInvalidArgument
	case argoserr.CodePermissionDenied, argoserr.CodeUnauthenticated:
		return domain.ErrPermissionDenied
	case argoserr.CodeFailedPrecondition:
		return domain.ErrAccountNotReady
	case argoserr.CodeResourceExhausted:
		return domain.ErrRateLimited
	case argoserr.CodeUnavailable, argoserr.CodeDeadlineExceeded:
		return domain.ErrUpstreamTemporary
	default:
		return nil
	}
}
