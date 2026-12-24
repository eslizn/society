package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/scope"
)

// RiskGuardID is the canonical plugin identifier for RiskGuardPlugin.
const RiskGuardID = "builtin.risk_guard"

// RiskSignal is a typed error signal that callers or drivers may emit onto
// TopicRiskSignal to notify RiskGuardPlugin directly of rate-limit or upstream
// failures on a specific account.
type RiskSignal struct {
	AccountID  string        `json:"account_id"`
	Err        error         `json:"-"`
	Code       string        `json:"code,omitempty"`
	Reason     string        `json:"reason,omitempty"`
	RetryAfter time.Duration `json:"retry_after,omitempty"`
}

// TopicRiskSignal carries typed RiskSignal notifications for RiskGuardPlugin.
var TopicRiskSignal = event.NewTopic[RiskSignal]("builtin.risk_guard.signal")

var riskGuardSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "threshold": { "type": "integer", "minimum": 1, "default": 1, "description": "Number of rate-limit or upstream errors within window before activating cooldown." },
    "window": { "type": ["string", "number"], "default": "5m", "description": "Sliding observation window (Go duration string or seconds)." },
    "cooldown": { "type": ["string", "number"], "default": "5m", "description": "Base cooldown duration applied via SetCooldown." },
    "max_cooldown": { "type": ["string", "number"], "default": "1h", "description": "Maximum cooldown duration cap when backoff_multiplier > 1." },
    "backoff_multiplier": { "type": "number", "minimum": 1, "default": 1, "description": "Multiplier applied to consecutive cooldown triggers within window." },
    "engage_immediately": { "type": "boolean", "default": true, "description": "Immediately enforce CoolingDownUntil so outbound writes pause right away." },
    "account_ids": { "type": "array", "items": { "type": "string" }, "description": "Optional allowlist of account IDs guarded by this plugin (empty = all accounts)." }
  }
}`)

type riskGuardConfig struct {
	Threshold         int          `json:"threshold"`
	Window            flexDuration `json:"window"`
	Cooldown          flexDuration `json:"cooldown"`
	MaxCooldown       flexDuration `json:"max_cooldown"`
	BackoffMultiplier float64      `json:"backoff_multiplier"`
	EngageImmediately *bool        `json:"engage_immediately"`
	AccountIDs        []string     `json:"account_ids"`
}

type accountRiskState struct {
	hits         []time.Time
	triggerCount int
}

// RiskGuardPlugin monitors rate-limit and upstream failure signals across
// TopicSystem, TopicAccountStatus, and TopicRiskSignal and automatically
// triggers configurable risk-control cooldowns via Engine.SetCooldown.
type RiskGuardPlugin struct{}

// NewRiskGuardPlugin constructs a RiskGuardPlugin.
func NewRiskGuardPlugin() *RiskGuardPlugin { return &RiskGuardPlugin{} }

func (p *RiskGuardPlugin) ID() string   { return RiskGuardID }
func (p *RiskGuardPlugin) Name() string { return "Risk Control Guard" }
func (p *RiskGuardPlugin) Description() string {
	return "Listens for rate-limit and upstream errors and automatically triggers configurable account cooldowns."
}
func (p *RiskGuardPlugin) Version() string               { return "1.0.0" }
func (p *RiskGuardPlugin) ConfigSchema() json.RawMessage { return riskGuardSchema }

func (p *RiskGuardPlugin) Mount(sc *scope.Scope, eng *engine.Engine, cfg map[string]any) error {
	if sc == nil || eng == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "risk_guard requires non-nil scope and engine")
	}

	var parsed riskGuardConfig
	if err := decodeConfig(cfg, &parsed); err != nil {
		return err
	}

	threshold := parsed.Threshold
	if threshold == 0 {
		threshold = 1
	}
	if threshold < 0 {
		return domain.WrapError(domain.ErrInvalidArgument, "risk_guard threshold must be >= 1")
	}

	window := parsed.Window.Duration()
	if window == 0 {
		window = 5 * time.Minute
	}
	if window < 0 {
		return domain.WrapError(domain.ErrInvalidArgument, "risk_guard window must not be negative")
	}

	baseCooldown := parsed.Cooldown.Duration()
	if baseCooldown == 0 {
		baseCooldown = 5 * time.Minute
	}
	if baseCooldown < 0 {
		return domain.WrapError(domain.ErrInvalidArgument, "risk_guard cooldown must not be negative")
	}

	maxCooldown := parsed.MaxCooldown.Duration()
	if maxCooldown == 0 {
		maxCooldown = time.Hour
	}
	if maxCooldown < baseCooldown {
		maxCooldown = baseCooldown
	}

	backoff := parsed.BackoffMultiplier
	if backoff == 0 {
		backoff = 1.0
	}
	if backoff < 1.0 {
		return domain.WrapError(domain.ErrInvalidArgument, "risk_guard backoff_multiplier must be >= 1")
	}

	engageImmediately := true
	if parsed.EngageImmediately != nil {
		engageImmediately = *parsed.EngageImmediately
	}

	accountFilter := makeStringSet(parsed.AccountIDs)

	var mu sync.Mutex
	states := make(map[string]*accountRiskState)

	handleRisk := func(ctx context.Context, accountID string, retryAfter time.Duration) error {
		if accountID == "" {
			return nil
		}
		if len(accountFilter) > 0 && !accountFilter[accountID] {
			return nil
		}

		now := eng.Now()
		cutoff := now.Add(-window)

		mu.Lock()
		st := states[accountID]
		if st == nil {
			st = &accountRiskState{}
			states[accountID] = st
		}
		kept := st.hits[:0]
		for _, ts := range st.hits {
			if !ts.Before(cutoff) {
				kept = append(kept, ts)
			}
		}
		kept = append(kept, now)
		st.hits = kept
		if len(st.hits) < threshold {
			mu.Unlock()
			return nil
		}
		st.hits = st.hits[:0]
		st.triggerCount++
		triggers := st.triggerCount
		mu.Unlock()

		dur := baseCooldown
		if backoff > 1.0 && triggers > 1 {
			mult := 1.0
			for i := 1; i < triggers; i++ {
				mult *= backoff
				if time.Duration(float64(baseCooldown)*mult) >= maxCooldown {
					dur = maxCooldown
					break
				}
			}
			if dur < maxCooldown {
				dur = time.Duration(float64(baseCooldown) * mult)
			}
		}
		if retryAfter > dur {
			dur = retryAfter
		}
		if dur > maxCooldown {
			dur = maxCooldown
		}

		callCtx := event.WithPluginOrigin(ctx, RiskGuardID)
		if _, err := eng.SetCooldown(callCtx, accountID, dur); err != nil {
			return err
		}
		if engageImmediately && dur > 0 {
			acc, err := eng.Store().GetAccount(callCtx, accountID)
			if err == nil {
				until := eng.Now().Add(dur)
				if acc.CoolingDownUntil.Before(until) {
					acc.CoolingDownUntil = until
					acc.UpdatedAt = eng.Now()
					_ = eng.Store().UpdateAccount(callCtx, acc)
				}
			}
		}
		return nil
	}

	// 1. Direct typed risk signals.
	event.OnPlugin(eng.EventBus(), sc, RiskGuardID, TopicRiskSignal, func(ctx context.Context, sig RiskSignal) error {
		if !isRiskSignal(sig) {
			return nil
		}
		retryAfter := sig.RetryAfter
		if ra := domain.RetryAfterOf(sig.Err); ra > retryAfter {
			retryAfter = ra
		}
		return handleRisk(ctx, sig.AccountID, retryAfter)
	})

	// 2. System events carrying rate-limit or upstream error metadata.
	event.OnPlugin(eng.EventBus(), sc, RiskGuardID, engine.TopicSystem, func(ctx context.Context, ev domain.EventEnvelope) error {
		matched, retryAfter := detectEnvelopeRisk(ev)
		if !matched {
			return nil
		}
		return handleRisk(ctx, ev.AccountID, retryAfter)
	})

	// 3. Account status degradation/error events caused by rate limits or upstream failures.
	event.OnPlugin(eng.EventBus(), sc, RiskGuardID, engine.TopicAccountStatus, func(ctx context.Context, ev domain.EventEnvelope) error {
		if ev.Account == nil {
			return nil
		}
		if ev.Account.Status != domain.AccountStatusDegraded && ev.Account.Status != domain.AccountStatusError {
			return nil
		}
		matched, retryAfter := detectEnvelopeRisk(ev)
		if !matched && isRiskText(ev.Account.StatusMessage) {
			matched = true
		}
		if !matched {
			return nil
		}
		accountID := ev.AccountID
		if accountID == "" {
			accountID = ev.Account.AccountID
		}
		return handleRisk(ctx, accountID, retryAfter)
	})

	return nil
}

func isRiskSignal(sig RiskSignal) bool {
	if sig.Err != nil {
		if errors.Is(sig.Err, domain.ErrRateLimited) || errors.Is(sig.Err, domain.ErrUpstreamTemporary) {
			return true
		}
		if isRiskText(sig.Err.Error()) {
			return true
		}
	}
	return isRiskText(sig.Code) || isRiskText(sig.Reason)
}

func detectEnvelopeRisk(ev domain.EventEnvelope) (bool, time.Duration) {
	var matched bool
	var retryAfter time.Duration

	for k, v := range ev.Extras {
		kl := strings.ToLower(k)
		if strings.HasSuffix(kl, "retry_after") || strings.HasSuffix(kl, "retry_after_seconds") {
			if d := parseAnyDuration(v); d > retryAfter {
				retryAfter = d
			}
			continue
		}
		if isRiskText(fmt.Sprint(v)) {
			matched = true
		}
	}

	if trimmed := strings.TrimSpace(ev.PayloadJSON); trimmed != "" {
		var payload map[string]any
		if err := json.Unmarshal([]byte(trimmed), &payload); err == nil {
			for k, v := range payload {
				kl := strings.ToLower(k)
				switch kl {
				case "retry_after", "retry_after_seconds":
					if d := parseAnyDuration(v); d > retryAfter {
						retryAfter = d
					}
				case "status_code", "http_status":
					switch code := v.(type) {
					case float64:
						if int(code) == 429 || int(code) == 502 || int(code) == 503 || int(code) == 504 {
							matched = true
						}
					}
				default:
					if isRiskText(fmt.Sprint(v)) {
						matched = true
					}
				}
			}
		} else if isRiskText(trimmed) {
			matched = true
		}
	}

	return matched, retryAfter
}

func parseAnyDuration(v any) time.Duration {
	switch val := v.(type) {
	case time.Duration:
		return val
	case float64:
		if val > 0 {
			return time.Duration(val * float64(time.Second))
		}
	case int:
		if val > 0 {
			return time.Duration(val) * time.Second
		}
	case int64:
		if val > 0 {
			return time.Duration(val) * time.Second
		}
	case string:
		if d, err := time.ParseDuration(strings.TrimSpace(val)); err == nil && d > 0 {
			return d
		}
	}
	return 0
}

func isRiskText(s string) bool {
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	patterns := []string{
		"rate limited",
		"rate_limited",
		"ratelimit",
		"rate-limit",
		"too many requests",
		"http 429",
		"429",
		"upstream temporary",
		"upstream_temporary",
		"upstream error",
		"risk_control",
		"risk control",
		"flood wait",
		"flood_wait",
		"temporarily unavailable",
	}
	for _, pat := range patterns {
		if strings.Contains(low, pat) {
			return true
		}
	}
	return false
}
