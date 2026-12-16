package bootstrap

import (
	"strings"

	"github.com/eslizn/society/panel"
	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"app/admin"
	"app/commands"
	_ "app/connectors/instagram"
	_ "app/connectors/remote"
	_ "app/connectors/telegram"
	_ "app/connectors/wechat_oa"
	_ "app/connectors/x"
	"app/database/migrations"
	"app/database/schema"
	"app/database/seeders"
	"app/i18n"
	"app/jobs"
	"app/listeners"
	appmiddleware "app/middleware"
	"app/models"
	"app/resources"
	"app/routes"
	"app/services"
	"app/workflows"
)

func Options() laravel.Options {
	var trustedProxies []string

	return laravel.Options{
		Configure: func(cfg *config.Config, env *config.Env) {
			if strings.TrimSpace(env.String("APP_NAME", "")) == "" {
				cfg.App.Name = "Society"
			}
			trustedProxies = splitCSV(env.String("TRUSTED_PROXIES", ""))
		},
		Packages: []laravel.Package{
			panel.New(admin.Register),
		},
		Routes: laravel.Routes{
			Web:      routes.Web,
			API:      routes.API,
			Channels: routes.Channels,
			Health:   "/up",
		},
		Middleware: func(m *laravel.Middleware, cfg *config.Config) {
			if len(trustedProxies) > 0 {
				m.Proxies = trustedProxies
			}

			m.Web.Append(auth.Session[models.User]{})
			m.Web.Append(appmiddleware.Locale{})

			m.Web.Append(inertia.Middleware{
				Share:     share,
				ErrorPage: "Error",
			})
			m.Web.Append(appmiddleware.LocaleViewData{})
		},
		Views: resources.Views,

		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: migrations.All,
		Schema:     schema.Dumps,
		Seeders:    seeders.All,

		Commands:  commands.All,
		Schedule:  commands.Schedule,
		Listeners: listeners.All,
		Jobs:      jobs.All,
		Workflows: workflows.All,

		Services: laravel.BuildServices(services.New),
	}
}

func splitCSV(raw string) []string {
	var items []string
	for part := range strings.SplitSeq(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			items = append(items, trimmed)
		}
	}

	return items
}

func share(r *web.Request) (inertia.Props, error) {
	return inertia.Props{
		"name":   config.From(r).App.Name,
		"status": r.Session().Get("status"),
		"i18n":   i18n.StateFrom(r),
	}, nil
}
