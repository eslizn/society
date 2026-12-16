package plugins

import (
	"context"
	"encoding/json"

	"app/capabilities"
	"app/i18n"
	"app/schemaform"
)

const (
	CrossPublishModeDraft   = "draft"
	CrossPublishModePublish = "publish"
)

// CrossPublisherConfig holds per-account or per-target defaults applied when
// distributing ContentHub drafts to this account.
type CrossPublisherConfig struct {
	DefaultMode    string `json:"default_mode"`
	Author         string `json:"author"`
	FooterTemplate string `json:"footer_template"`
	AppendTags     bool   `json:"append_tags"`
	MaxLength      int    `json:"max_length"`
	Silent         bool   `json:"silent"`
}

func DecodeCrossPublisherConfig(raw json.RawMessage) CrossPublisherConfig {
	cfg := CrossPublisherConfig{
		DefaultMode: CrossPublishModePublish,
		AppendTags:  true,
	}
	if len(raw) == 0 {
		return cfg
	}
	_ = json.Unmarshal(raw, &cfg)
	if cfg.DefaultMode != CrossPublishModeDraft && cfg.DefaultMode != CrossPublishModePublish {
		cfg.DefaultMode = CrossPublishModePublish
	}

	return cfg
}

type crossPublisherPlugin struct{}

func (crossPublisherPlugin) Key() string   { return CrossPublisherKey }
func (crossPublisherPlugin) Label() string { return "Cross publisher" }
func (crossPublisherPlugin) Description() string {
	return "Cross-platform publishing defaults: draft box vs. direct publish, author signature, hashtags, and length limits."
}
func (crossPublisherPlugin) Category() Category       { return CategoryPublishing }
func (crossPublisherPlugin) Icon() string             { return "news" }
func (crossPublisherPlugin) SchemaVersion() int       { return 1 }
func (crossPublisherPlugin) SupportedScopes() []Scope { return []Scope{ScopeAccount, ScopeTarget} }
func (crossPublisherPlugin) CustomComponent() string  { return "" }

func (crossPublisherPlugin) Evaluate(capCtx capabilities.Context) SupportReport {
	tr := func(s string) string { return i18n.TextL(capCtx.Locale, s) }

	canDirect := capCtx.HasAny(
		capabilities.PublishText,
		capabilities.PublishImage,
		capabilities.PublishVideo,
		capabilities.PublishArticleHTML,
	)
	canDraft := capCtx.Has(capabilities.PublishDraft)

	if !canDirect && !canDraft {
		return SupportReport{
			Level:   SupportUnsupported,
			Summary: tr("Publishing is unavailable for this account or target."),
			Missing: []string{capCtx.Reason(capabilities.PublishText)},
		}
	}

	var limitations []string
	if !canDraft {
		limitations = append(limitations, tr("This platform publishes directly and does not have a remote Draft Box."))
	}
	if !capCtx.Has(capabilities.PublishImage) && !capCtx.Has(capabilities.PublishArticleHTML) {
		limitations = append(limitations, tr("Media attachments are unavailable on this target; only plain text posts can be published."))
	}
	limitations = append(limitations, capCtx.Notes...)

	if capCtx.Has(capabilities.PublishArticleHTML) || (capCtx.Has(capabilities.PublishText) && capCtx.Has(capabilities.PublishImage)) {
		if len(capCtx.Notes) > 0 {
			return SupportReport{
				Level:       SupportPartial,
				Summary:     tr("Content publishing is available with platform-specific limits."),
				Limitations: limitations,
			}
		}

		return SupportReport{
			Level:   SupportFull,
			Summary: tr("Ready to distribute posts and media from Content Hub."),
		}
	}

	return SupportReport{
		Level:       SupportPartial,
		Summary:     tr("Publishing is partially available for this account or target."),
		Limitations: limitations,
	}
}

func (crossPublisherPlugin) Schema(capCtx capabilities.Context) schemaform.Schema {
	tr := func(s string) string { return i18n.TextL(capCtx.Locale, s) }
	canDraft := capCtx.Has(capabilities.PublishDraft)
	canDirect := capCtx.HasAny(
		capabilities.PublishText,
		capabilities.PublishImage,
		capabilities.PublishVideo,
		capabilities.PublishArticleHTML,
	)

	defaultMode := CrossPublishModePublish
	if canDraft {
		defaultMode = CrossPublishModeDraft
	}

	maxAuthor := 64
	maxFooter := 500
	minLen := 0
	maxLen := 20000

	fields := []schemaform.Field{
		{
			Key:         "default_mode",
			Type:        schemaform.FieldSelect,
			Label:       tr("Default publish mode"),
			Description: tr("Choose whether Content Hub saves to the remote Draft Box or publishes immediately by default."),
			Default:     defaultMode,
			Required:    true,
			Options: []schemaform.Option{
				{
					Value:          CrossPublishModeDraft,
					Label:          tr("Save to Draft Box"),
					Description:    tr("Upload media and create a draft for manual review before publishing."),
					Disabled:       !canDraft,
					DisabledReason: tr("This platform does not expose a remote Draft Box API."),
				},
				{
					Value:          CrossPublishModePublish,
					Label:          tr("Publish immediately"),
					Description:    tr("Publish directly to the selected channel, feed, or account."),
					Disabled:       !canDirect,
					DisabledReason: capCtx.Reason(capabilities.PublishText),
				},
			},
		},
	}

	if capCtx.Has(capabilities.PublishArticleHTML) {
		fields = append(fields, schemaform.Field{
			Key:         "author",
			Type:        schemaform.FieldText,
			Label:       tr("Default article author"),
			Description: tr("Shown as the author byline on Official Account drafts and published articles."),
			Placeholder: tr("Editorial Team"),
			Max:         &maxAuthor,
		})
	}

	fields = append(fields,
		schemaform.Field{
			Key:         "append_tags",
			Type:        schemaform.FieldToggle,
			Label:       tr("Append hashtags"),
			Description: tr("Automatically include content tags as hashtags when distributing posts."),
			Default:     true,
		},
		schemaform.Field{
			Key:         "footer_template",
			Type:        schemaform.FieldTextarea,
			Label:       tr("Footer signature"),
			Description: tr("Optional call-to-action or attribution appended at the bottom of published content."),
			Placeholder: tr("Follow us for daily updates."),
			Max:         &maxFooter,
		},
		schemaform.Field{
			Key:         "max_length",
			Type:        schemaform.FieldNumber,
			Label:       tr("Max text length (0 = platform default)"),
			Description: tr("Optionally truncate long body copy to fit shorter social feeds."),
			Default:     0,
			Min:         &minLen,
			Max:         &maxLen,
		},
	)

	if capCtx.Has(capabilities.RuntimeBotAPI) {
		fields = append(fields, schemaform.Field{
			Key:         "silent",
			Type:        schemaform.FieldToggle,
			Label:       tr("Send silently"),
			Description: tr("Deliver channel and group posts without notification sound."),
			Default:     false,
		})
	}

	return schemaform.Schema{
		Sections: []schemaform.Section{
			{
				Key:         "publishing",
				Title:       tr("Publishing defaults"),
				Description: tr("These defaults pre-fill distribution options when sending drafts from Content Hub to this account."),
				Icon:        "news",
				Fields:      fields,
			},
		},
	}
}

func (p crossPublisherPlugin) Validate(capCtx capabilities.Context, raw, prev json.RawMessage) (json.RawMessage, error) {
	return schemaform.ValidateForLocale(capCtx.Locale, p.Schema(capCtx), raw, prev)
}

func (crossPublisherPlugin) Plan(_ context.Context, _ Event, _ json.RawMessage, _ capabilities.Context) ([]PlannedAction, error) {
	return nil, nil
}
