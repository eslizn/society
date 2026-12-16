package connectors

import (
	"errors"
	"fmt"
	"time"
)

// RateLimitError signals an upstream 429/FloodWait response; the delivery
// pipeline defers the task without consuming terminal failure status.
type RateLimitError struct {
	RetryAfter time.Duration
	Err        error
}

func (e *RateLimitError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("rate limited (retry after %s): %v", e.RetryAfter, e.Err)
	}

	return fmt.Sprintf("rate limited (retry after %s)", e.RetryAfter)
}

func (e *RateLimitError) Unwrap() error { return e.Err }

// RetryLaterError signals a transient pre-send failure (such as checking
// upstream source metadata) that can safely retry after Delay.
type RetryLaterError struct {
	Delay time.Duration
	Err   error
}

func (e *RetryLaterError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("retry after %s: %v", e.Delay, e.Err)
	}

	return fmt.Sprintf("retry after %s", e.Delay)
}

func (e *RetryLaterError) Unwrap() error { return e.Err }

// AuthExpiredError indicates the account's token, cookie, or session has
// expired or been revoked and requires operator re-authentication.
type AuthExpiredError struct {
	Code string
	Err  error
}

func (e *AuthExpiredError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("auth expired (%s): %v", e.Code, e.Err)
	}

	return fmt.Sprintf("auth expired (%s)", e.Code)
}

func (e *AuthExpiredError) Unwrap() error { return e.Err }

// RiskChallengeError indicates an anti-spam / captcha / risk-control challenge
// requiring temporary account cooldown and operator inspection.
type RiskChallengeError struct {
	Cooldown time.Duration
	Code     string
	Err      error
}

func (e *RiskChallengeError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("risk challenge (%s): %v", e.Code, e.Err)
	}

	return fmt.Sprintf("risk challenge (%s)", e.Code)
}

func (e *RiskChallengeError) Unwrap() error { return e.Err }

// PermanentError signals an explicit upstream rejection that must not be retried.
type PermanentError struct {
	Code string
	Err  error
}

func (e *PermanentError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("permanent failure (%s): %v", e.Code, e.Err)
	}

	return fmt.Sprintf("permanent failure (%s)", e.Code)
}

func (e *PermanentError) Unwrap() error { return e.Err }

// InconclusiveError signals that an outbound send failed with an ambiguous
// transport/5xx error so delivery cannot be confirmed and must not blindly retry.
type InconclusiveError struct {
	Code string
	Err  error
}

func (e *InconclusiveError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("delivery unknown (%s): %v", e.Code, e.Err)
	}

	return fmt.Sprintf("delivery unknown (%s)", e.Code)
}

func (e *InconclusiveError) Unwrap() error { return e.Err }

func IsRateLimit(err error) (time.Duration, bool) {
	var rl *RateLimitError
	if errors.As(err, &rl) {
		return rl.RetryAfter, true
	}

	return 0, false
}

func IsRetryLater(err error) (time.Duration, bool) {
	var rl *RetryLaterError
	if errors.As(err, &rl) {
		return rl.Delay, true
	}

	return 0, false
}

func IsAuthExpired(err error) (string, bool) {
	var ae *AuthExpiredError
	if errors.As(err, &ae) {
		code := ae.Code
		if code == "" {
			code = "auth_expired"
		}
		return code, true
	}

	return "", false
}

func IsRiskChallenge(err error) (*RiskChallengeError, bool) {
	var rc *RiskChallengeError
	if errors.As(err, &rc) {
		return rc, true
	}

	return nil, false
}

func IsPermanent(err error) (string, bool) {
	var pe *PermanentError
	if errors.As(err, &pe) {
		code := pe.Code
		if code == "" {
			code = "rejected"
		}
		return code, true
	}

	return "", false
}

func IsInconclusive(err error) (string, bool) {
	var ie *InconclusiveError
	if errors.As(err, &ie) {
		code := ie.Code
		if code == "" {
			code = "delivery_unknown"
		}
		return code, true
	}

	return "", false
}
