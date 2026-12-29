package wechatpersonal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/provider/wechat_personal/internal/client"
	"github.com/eslizn/society/provider/wechat_personal/internal/driver"
	"github.com/eslizn/society/provider/wechat_personal/internal/model"
	"github.com/eslizn/society/provider/wechat_personal/internal/state/msgxml"
)

func preserveDomainSentinel(err error) (error, bool) {
	if _, ok := domain.AsDomainError(err); ok {
		return err, true
	}
	for _, s := range []error{
		domain.ErrUnsupportedCapability,
		domain.ErrAccountNotReady,
		domain.ErrWriteDisabled,
		domain.ErrCooldownActive,
		domain.ErrAuthRequired,
		domain.ErrIdempotencyConflict,
		domain.ErrCursorExpired,
		domain.ErrPermissionDenied,
		domain.ErrNotFound,
		domain.ErrAlreadyExists,
		domain.ErrInvalidArgument,
		domain.ErrRateLimited,
		domain.ErrPayloadTooLarge,
		domain.ErrMaxReentrancyDepth,
		domain.ErrUpstreamTemporary,
	} {
		if errors.Is(err, s) {
			return domain.WrapError(s, err.Error()), true
		}
	}
	return nil, false
}

func readBoundedBody(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = 16 * 1024 * 1024
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, domain.WrapError(domain.ErrPayloadTooLarge, fmt.Sprintf("response body exceeded %d bytes", limit))
	}
	return data, nil
}

// uncertainNativeError returns a non-retryable domain error signaling that a
// native state-mutating RPC failed ambiguously after submission. Callers must
// not automatically retry the action.
func uncertainNativeError(op string, err error) error {
	msg := fmt.Sprintf("native %s outcome is uncertain", op)
	if err != nil {
		msg += ": " + err.Error()
	}
	return domain.WrapError(
		domain.ErrUpstreamTemporary,
		msg,
		domain.WithDetail("needs_review", true),
		domain.WithDetail("operation", op),
		domain.WithRetryable(false, 0),
		domain.WithRemediation("Do NOT automatically retry this mutation; inspect the conversation, room, or contact state manually first."),
	)
}

// mapNativeError maps internal/driver, internal/client, internal/model, and
// internal/state/msgxml errors into platform-agnostic core/domain sentinel errors.
func mapNativeError(err error) error {
	if err == nil {
		return nil
	}
	if preserved, ok := preserveDomainSentinel(err); ok {
		return preserved
	}
	if errors.Is(err, context.Canceled) {
		return domain.WrapError(domain.ErrUpstreamTemporary, "native request canceled", domain.WithRetryable(false, 0))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return domain.WrapError(domain.ErrUpstreamTemporary, "native request timed out", domain.WithRetryable(true, 0))
	}

	var driverRej *driver.ServiceRejected
	if errors.As(err, &driverRej) {
		return mapNativeServiceCode(driverRej.Service, driverRej.Code, driverRej.Error())
	}
	var clientRej *client.ServiceRejected
	if errors.As(err, &clientRej) {
		return mapNativeServiceCode(clientRej.Service, clientRej.Code, clientRej.Error())
	}
	var lanErr *client.LANError
	if errors.As(err, &lanErr) {
		return domain.WrapError(
			domain.ErrAuthRequired,
			lanErr.Error(),
			domain.WithDetail("lan_reason", lanErr.Reason),
		)
	}

	switch {
	case errors.Is(err, driver.ErrSessionStopped),
		errors.Is(err, client.ErrAccountStopped),
		errors.Is(err, client.ErrLoginExpired),
		errors.Is(err, client.ErrLoginTerminal),
		errors.Is(err, client.ErrLoginNotApproved):
		return domain.WrapError(domain.ErrAuthRequired, err.Error())
	case errors.Is(err, client.ErrLANChallengeUnsupported):
		return domain.WrapError(
			domain.ErrUnsupportedCapability,
			err.Error(),
			domain.WithRemediation("Set enable_lan_login=true in account config to allow the temporary local LAN risk-check listener."),
		)
	case errors.Is(err, driver.ErrFriendSearchRequired),
		errors.Is(err, client.ErrFriendTicketMissing):
		return domain.WrapError(domain.ErrInvalidArgument, err.Error())
	case errors.Is(err, driver.ErrContactUnavailable),
		errors.Is(err, client.ErrContactUnavailable),
		errors.Is(err, model.ErrNotCached),
		errors.Is(err, model.ErrImageQualityUnavailable):
		return domain.WrapError(domain.ErrNotFound, err.Error())
	case errors.Is(err, driver.ErrMediaUpload),
		errors.Is(err, client.ErrMediaUpload):
		return domain.WrapError(
			domain.ErrUpstreamTemporary,
			err.Error(),
			domain.WithRetryable(true, 0),
			domain.WithDetail("media_upload_failed", true),
		)
	case errors.Is(err, model.ErrResourceLimit),
		errors.Is(err, msgxml.ErrResourceLimit):
		return domain.WrapError(domain.ErrPayloadTooLarge, err.Error())
	case errors.Is(err, client.ErrInvalidQuery),
		errors.Is(err, model.ErrInvalidQuery),
		errors.Is(err, model.ErrInvalidMetadata),
		errors.Is(err, msgxml.ErrInvalidMetadata):
		return domain.WrapError(domain.ErrInvalidArgument, err.Error())
	case errors.Is(err, model.ErrUnavailable),
		errors.Is(err, model.ErrUnsupportedImage),
		errors.Is(err, model.ErrUnsupportedFile),
		errors.Is(err, model.ErrUnsupportedMedia),
		errors.Is(err, msgxml.ErrUnsupported):
		return domain.WrapError(domain.ErrUnsupportedCapability, err.Error())
	default:
		return domain.WrapError(domain.ErrUpstreamTemporary, err.Error(), domain.WithRetryable(true, 0))
	}
}

func mapNativeServiceCode(service string, code int32, msg string) error {
	opts := []domain.ErrorOption{
		domain.WithDetail("service", service),
		domain.WithDetail("service_code", code),
	}
	switch code {
	case -13, -100, -2023, -301:
		return domain.WrapError(domain.ErrAuthRequired, msg, opts...)
	case -24, -34, -44:
		opts = append(opts, domain.WithRetryable(true, 5*time.Second))
		return domain.WrapError(domain.ErrRateLimited, msg, opts...)
	case -22, -46, -120, -124:
		return domain.WrapError(domain.ErrPermissionDenied, msg, opts...)
	default:
		opts = append(opts, domain.WithRetryable(false, 0))
		return domain.WrapError(domain.ErrUpstreamTemporary, msg, opts...)
	}
}
