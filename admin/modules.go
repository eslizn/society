package admin

import (
	"context"
	"encoding/json"
	"time"

	"github.com/eslizn/telegram/panel"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/modules"
)

// modulePageSpec binds one registered module key to its Inertia page component,
// view props builder, and form/JSON config decoder.
type modulePageSpec struct {
	Component string
	Props     func(definition modules.Definition, row models.BotModule) inertia.Props
	Decode    func(r *web.Request) (enabled bool, configJSON []byte, err error)
}

var moduleSpecs = map[string]modulePageSpec{
	modules.FileReplyKey: {
		Component: "Panel/ModuleFileReply",
		Props:     fileReplyProps,
		Decode:    decodeFileReplyForm,
	},
}

type fileReplyView struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Enabled     bool     `json:"enabled"`
	Kinds       []string `json:"kinds"`
	Silent      bool     `json:"silent"`
	UpdatedAt   string   `json:"updated_at"`
}

func fileReplyProps(definition modules.Definition, row models.BotModule) inertia.Props {
	view := fileReplyView{
		Key:         definition.Key,
		Label:       definition.Label,
		Description: definition.Description,
		Kinds:       modules.MediaKinds(),
	}
	if row.ID != 0 {
		config := modules.DecodeFileReplyConfig(row.ConfigJSON)
		view.Enabled = row.Enabled
		view.Kinds = config.Kinds
		view.Silent = config.Silent
		view.UpdatedAt = row.UpdatedAt.Format(time.RFC3339Nano)
	}

	return inertia.Props{
		"module":      view,
		"media_kinds": modules.MediaKinds(),
	}
}

type fileReplyForm struct {
	Enabled bool     `json:"enabled"`
	Kinds   []string `json:"kinds"`
	Silent  bool     `json:"silent"`
}

func decodeFileReplyForm(r *web.Request) (bool, []byte, error) {
	form, err := r.Bind[fileReplyForm]()
	if err != nil {
		return false, nil, err
	}

	kinds := form.Kinds
	if kinds == nil {
		kinds = []string{}
	}
	raw, err := json.Marshal(modules.FileReplyConfig{Kinds: kinds, Silent: form.Silent})
	if err != nil {
		return false, nil, err
	}

	return form.Enabled, raw, nil
}

func botModulePage(p *panel.Panel, r *web.Request, key string) *web.Response {
	definition, ok := modules.Lookup(key)
	if !ok {
		return web.Abort(404)
	}
	spec, ok := moduleSpecs[definition.Key]
	if !ok {
		return web.Abort(404)
	}

	bot, denied := currentBot(r)
	if denied != nil {
		return denied
	}

	row, _, err := moduleRow(r, bot.ID, definition.Key)
	if err != nil {
		return web.Fail(err)
	}

	props := spec.Props(definition, row)
	if props == nil {
		props = inertia.Props{}
	}
	props["bot"] = botContextOf(*bot, webhookBaseOf(r))

	return p.Render(r, spec.Component, definition.Label, props)
}

type moduleKeyForm struct {
	ModuleKey string `json:"module_key"`
}

func (f *moduleKeyForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.ModuleKey, rule.Required))
}

func saveModule(r *web.Request) *web.Response {
	bot, denied := ownedBot(r)
	if denied != nil {
		return denied
	}

	keyForm, err := r.Validate[moduleKeyForm]()
	if err != nil {
		return web.Fail(err)
	}

	definition, ok := modules.Lookup(keyForm.ModuleKey)
	if !ok {
		return backError(r, botPageURL("bot_overview", bot.ID), "Module not found", "Unknown module.")
	}
	spec, ok := moduleSpecs[definition.Key]
	if !ok {
		return backError(r, botPageURL("bot_overview", bot.ID), "Module not found", "Unknown module.")
	}

	fallback := botPageURL(modulePageKey(definition.Key), bot.ID)

	enabled, raw, err := spec.Decode(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := definition.Validate(raw); err != nil {
		return backError(r, fallback, "Configuration not saved", err.Error())
	}

	if err := db.Transaction(r, func(ctx context.Context) error {
		row, found, err := moduleRow(ctx, bot.ID, definition.Key)
		if err != nil {
			return err
		}

		saved := models.BotModule{
			BotID:         bot.ID,
			ModuleKey:     definition.Key,
			SchemaVersion: definition.SchemaVersion,
			Enabled:       enabled,
			ConfigJSON:    string(raw),
		}
		if found {
			saved.ID = row.ID
			saved.CreatedAt = row.CreatedAt
			if err := model.Save(ctx, &saved); err != nil {
				return err
			}
		} else if err := model.Create(ctx, &saved); err != nil {
			return err
		}

		if !enabled {
			return actions.CancelPendingForModule(ctx, bot.ID, definition.Key)
		}

		return nil
	}); err != nil {
		return web.Fail(err)
	}

	return backWith(r, fallback, "Module settings saved")
}
