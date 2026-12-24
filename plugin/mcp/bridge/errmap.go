package bridge

import (
	"errors"
	"fmt"

	argoserr "github.com/argos-io/argos/core/errors"
	"github.com/eslizn/society/core/domain"
)

// mapDomainError translates Society core/domain sentinel and *DomainError values
// into canonical Argos *errors.Error values suitable for MCP tool error responses.
func mapDomainError(err error) error {
	if err == nil {
		return nil
	}
	var existing *argoserr.Error
	if errors.As(err, &existing) {
		return existing
	}

	code := argoserr.CodeInternal
	defaultRemediation := ""
	retryable := domain.IsRetryable(err)

	switch {
	case errors.Is(err, domain.ErrInvalidArgument), errors.Is(err, domain.ErrPluginValidationFailed):
		code = argoserr.CodeInvalidArgument
	case errors.Is(err, domain.ErrNotFound):
		code = argoserr.CodeNotFound
	case errors.Is(err, domain.ErrAlreadyExists):
		code = argoserr.CodeAlreadyExists
	case errors.Is(err, domain.ErrPermissionDenied), errors.Is(err, domain.ErrSSRFBlocked):
		code = argoserr.CodePermissionDenied
	case errors.Is(err, domain.ErrAuthRequired):
		code = argoserr.CodeUnauthenticated
		defaultRemediation = "Complete account authentication via StartAuth / SubmitAuth."
	case errors.Is(err, domain.ErrWriteDisabled):
		code = argoserr.CodeFailedPrecondition
		defaultRemediation = "Account write_enabled is false; enable writes before invoking mutating operations."
	case errors.Is(err, domain.ErrAccountNotReady), errors.Is(err, domain.ErrCursorExpired), errors.Is(err, domain.ErrMaxReentrancyDepth):
		code = argoserr.CodeFailedPrecondition
	case errors.Is(err, domain.ErrIdempotencyConflict):
		code = argoserr.CodeAborted
	case errors.Is(err, domain.ErrCooldownActive):
		code = argoserr.CodeResourceExhausted
		retryable = true
		defaultRemediation = "Account is currently in cooldown; retry after the cooldown window expires."
	case errors.Is(err, domain.ErrRateLimited):
		code = argoserr.CodeResourceExhausted
		retryable = true
	case errors.Is(err, domain.ErrPayloadTooLarge):
		code = argoserr.CodeInvalidArgument
	case errors.Is(err, domain.ErrUnsupportedCapability):
		code = argoserr.CodeUnimplemented
		defaultRemediation = "Call get_capabilities to inspect active capabilities for this account."
	case errors.Is(err, domain.ErrUpstreamTemporary), errors.Is(err, domain.ErrRemoteNodeOffline):
		code = argoserr.CodeUnavailable
		retryable = true
	}

	msg := err.Error()
	remediation := defaultRemediation
	if de, ok := domain.AsDomainError(err); ok {
		if de.Message != "" {
			msg = de.Message
		}
		if de.Remediation != "" {
			remediation = de.Remediation
		}
		retryable = retryable || de.Retryable
	}

	ae := argoserr.Wrap(code, msg, err).WithDomain(argoserr.DomainBusiness).WithRetryable(retryable)
	if remediation != "" {
		ae = ae.WithRemediation(remediation)
	}
	return ae
}

func mapApprovalError(toolName string, err error) error {
	if err == nil {
		return nil
	}
	var existing *argoserr.Error
	if errors.As(err, &existing) {
		return existing
	}
	if _, ok := domain.AsDomainError(err); ok {
		return mapDomainError(err)
	}
	return argoserr.Wrap(
		argoserr.CodePermissionDenied,
		fmt.Sprintf("approval required for destructive tool %q: %s", toolName, err.Error()),
		err,
	).WithDomain(argoserr.DomainBusiness).
		WithRemediation("Obtain operator approval before executing destructive MCP tools as an agent.")
}
