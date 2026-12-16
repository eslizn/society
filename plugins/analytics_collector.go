package plugins

import (
	"context"
	"encoding/json"

	"app/capabilities"
	"app/i18n"
	"app/schemaform"
)

// AnalyticsCollectorConfig controls scheduled metric snapshot collection and
// retention for accounts with analytics:account or analytics:post capabilities.
type AnalyticsCollectorConfig struct {
	CollectAccountMetrics bool `json:"collect_account_metrics"`
	CollectPostMetrics    bool `json:"collect_post_metrics"`
	IntervalHours         int  `json:"interval_hours"`
	RetentionDays         int  `json:"retention_days"`
}

func DecodeAnalyticsCollectorConfig(raw json.RawMessage) AnalyticsCollectorConfig {
	cfg := AnalyticsCollectorConfig{
		CollectAccountMetrics: true,
		CollectPostMetrics:    true,
		IntervalHours:         6,
		RetentionDays:         90,
	}
	if len(raw) == 0 {
		return cfg
	}
	var wire struct {
		CollectAccountMetrics *bool `json:"collect_account_metrics"`
		CollectPostMetrics    *bool `json:"collect_post_metrics"`
		IntervalHours         any   `json:"interval_hours"`
		RetentionDays         int   `json:"retention_days"`
	}
	if err := json.Unmarshal(raw, &wire); err == nil {
		if wire.CollectAccountMetrics != nil {
			cfg.CollectAccountMetrics = *wire.CollectAccountMetrics
		}
		if wire.CollectPostMetrics != nil {
			cfg.CollectPostMetrics = *wire.CollectPostMetrics
		}
		if wire.RetentionDays > 0 {
			cfg.RetentionDays = wire.RetentionDays
		}
		switch v := wire.IntervalHours.(type) {
		case float64:
			cfg.IntervalHours = int(v)
		case string:
			switch v {
			case "1":
				cfg.IntervalHours = 1
			case "12":
				cfg.IntervalHours = 12
			case "24":
				cfg.IntervalHours = 24
			default:
				cfg.IntervalHours = 6
			}
		}
	}
	if cfg.IntervalHours <= 0 {
		cfg.IntervalHours = 6
	}
	if cfg.RetentionDays < 7 {
		cfg.RetentionDays = 7
	}
	if cfg.RetentionDays > 365 {
		cfg.RetentionDays = 365
	}

	return cfg
}

type analyticsCollectorPlugin struct{}

func (analyticsCollectorPlugin) Key() string   { return AnalyticsCollectorKey }
func (analyticsCollectorPlugin) Label() string { return "Analytics collector" }
func (analyticsCollectorPlugin) Description() string {
	return "Scheduled follower, view, and engagement metric snapshots feeding the cross-platform Analytics dashboard."
}
func (analyticsCollectorPlugin) Category() Category       { return CategoryAnalytics }
func (analyticsCollectorPlugin) Icon() string             { return "chartBar" }
func (analyticsCollectorPlugin) SchemaVersion() int       { return 1 }
func (analyticsCollectorPlugin) SupportedScopes() []Scope { return []Scope{ScopeAccount} }
func (analyticsCollectorPlugin) CustomComponent() string  { return "" }

func (analyticsCollectorPlugin) Evaluate(capCtx capabilities.Context) SupportReport {
	tr := func(s string) string { return i18n.TextL(capCtx.Locale, s) }

	canAccount := capCtx.Has(capabilities.AnalyticsAccount)
	canPost := capCtx.Has(capabilities.AnalyticsPost)

	if !canAccount && !canPost {
		reason := capCtx.Reason(capabilities.AnalyticsAccount)
		if reason == "" {
			reason = tr("This platform or account tier does not expose analytics metrics.")
		}

		return SupportReport{
			Level:   SupportUnsupported,
			Summary: tr("Analytics collection is unavailable for this account."),
			Missing: []string{reason},
		}
	}

	if canAccount && canPost {
		return SupportReport{
			Level:   SupportFull,
			Summary: tr("Account follower growth and individual post insights are available."),
		}
	}

	var limitations []string
	if !canPost {
		limitations = append(limitations, tr("Post-level engagement breakdowns are unavailable on this platform; account-level follower snapshots are supported."))
	}
	if !canAccount {
		limitations = append(limitations, tr("Account follower counts are unavailable on this platform; post-level metrics are supported."))
	}

	return SupportReport{
		Level:       SupportPartial,
		Summary:     tr("Partial analytics metrics are available for this account."),
		Limitations: limitations,
	}
}

func (analyticsCollectorPlugin) Schema(capCtx capabilities.Context) schemaform.Schema {
	tr := func(s string) string { return i18n.TextL(capCtx.Locale, s) }
	canAccount := capCtx.Has(capabilities.AnalyticsAccount)
	canPost := capCtx.Has(capabilities.AnalyticsPost)

	minRetention := 7
	maxRetention := 365

	return schemaform.Schema{
		Sections: []schemaform.Section{
			{
				Key:         "collection",
				Title:       tr("Collection scope & cadence"),
				Description: tr("Choose which metrics are pulled on each scheduled sync and how long daily snapshots are kept."),
				Icon:        "chartBar",
				Fields: []schemaform.Field{
					{
						Key:            "collect_account_metrics",
						Type:           schemaform.FieldToggle,
						Label:          tr("Collect account follower & reach metrics"),
						Description:    tr("Records daily followers, following, post counts, and impressions."),
						Default:        canAccount,
						Disabled:       !canAccount,
						DisabledReason: capCtx.Reason(capabilities.AnalyticsAccount),
					},
					{
						Key:            "collect_post_metrics",
						Type:           schemaform.FieldToggle,
						Label:          tr("Collect recent post engagement metrics"),
						Description:    tr("Tracks likes, comments, views, and shares across recent published posts."),
						Default:        canPost,
						Disabled:       !canPost,
						DisabledReason: capCtx.Reason(capabilities.AnalyticsPost),
					},
					{
						Key:         "interval_hours",
						Type:        schemaform.FieldSelect,
						Label:       tr("Sync cadence"),
						Description: tr("How often the scheduler pulls fresh snapshots from the platform API."),
						Default:     "6",
						Required:    true,
						Options: []schemaform.Option{
							{Value: "1", Label: tr("Every 1 hour")},
							{Value: "6", Label: tr("Every 6 hours")},
							{Value: "12", Label: tr("Every 12 hours")},
							{Value: "24", Label: tr("Daily (24 hours)")},
						},
					},
					{
						Key:         "retention_days",
						Type:        schemaform.FieldNumber,
						Label:       tr("Snapshot retention (days)"),
						Description: tr("Older metric snapshots and inbound audit logs are pruned automatically."),
						Default:     90,
						Required:    true,
						Min:         &minRetention,
						Max:         &maxRetention,
					},
				},
			},
		},
	}
}

func (p analyticsCollectorPlugin) Validate(capCtx capabilities.Context, raw, prev json.RawMessage) (json.RawMessage, error) {
	// Normalize interval_hours string/int input so SelectField strings and numeric JSON both validate cleanly.
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err == nil && obj != nil {
		if v, ok := obj["interval_hours"]; ok {
			switch val := v.(type) {
			case float64:
				switch int(val) {
				case 1:
					obj["interval_hours"] = "1"
				case 12:
					obj["interval_hours"] = "12"
				case 24:
					obj["interval_hours"] = "24"
				default:
					obj["interval_hours"] = "6"
				}
				if encoded, err := json.Marshal(obj); err == nil {
					raw = encoded
				}
			}
		}
	}

	return schemaform.ValidateForLocale(capCtx.Locale, p.Schema(capCtx), raw, prev)
}

func (analyticsCollectorPlugin) Plan(_ context.Context, _ Event, _ json.RawMessage, _ capabilities.Context) ([]PlannedAction, error) {
	return nil, nil
}
