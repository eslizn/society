// Command society is the composition root CLI for Society v2.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/storage"
	connectsdk "github.com/eslizn/society/sdk/connect"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	os.Exit(runCLI(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printRootUsage(stdout)
		return 0
	}
	sub := strings.TrimSpace(args[0])
	switch sub {
	case "-h", "--help", "help":
		printRootUsage(stdout)
		return 0
	case "--version", "-v", "version":
		asJSON := len(args) > 1 && (args[1] == "--json" || args[1] == "-json")
		if asJSON {
			writeJSON(stdout, map[string]string{"name": "society", "version": Version})
		} else {
			_, _ = fmt.Fprintf(stdout, "society %s\n", Version)
		}
		return 0
	case "serve":
		return runServeCmd(ctx, args[1:], stdout, stderr)
	case "status":
		return runStatusCmd(ctx, args[1:], stdout, stderr)
	case "config":
		return runConfigCmd(ctx, args[1:], stdout, stderr)
	case "doctor":
		return runDoctorCmd(ctx, args[1:], stdout, stderr)
	case "call":
		return runCallCmd(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n", sub)
		printRootUsage(stderr)
		return 2
	}
}

func printRootUsage(w io.Writer) {
	_, _ = fmt.Fprintf(w, `Society v2 — Multi-Platform IM & Social Media SDK + ConnectRPC Server (%s)

Usage:
  society <command> [flags]

Commands:
  serve    Start the Society v2 server (Web SDUI + ConnectRPC/gRPC/HTTP-JSON + Webhooks/Media + optional MCP/WS)
  status   Check live server health or inspect resolved runtime status
  config   Inspect configuration schema or 5-layer provenance (schema | explain)
  doctor   Run architecture, dependency, zero-env AST, CBS Page-1, security, storage, and Goja diagnostics
  call     Dynamically invoke any ConnectRPC Unary method as JSON

Run 'society <command> --help' for command-specific flags.
`, Version)
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

type commonConfigFlags struct {
	configFile        string
	listen            string
	storage           string
	dsn               string
	secretKeyFile     string
	publicBaseURL     string
	defaultLocale     string
	apiKeys           stringSliceFlag
	requireAPIAuth    bool
	enableExternalAPI bool
	enableMCP         bool
	enableBridgeWS    bool
	wsListen          string
	gojaTimeout       string
	trustProxy        bool
	setArgs           stringSliceFlag
}

func registerCommonConfigFlags(fs *flag.FlagSet, cf *commonConfigFlags) {
	fs.StringVar(&cf.configFile, "config", "", "Path to optional YAML config file")
	fs.StringVar(&cf.listen, "listen", "127.0.0.1:8080", "Multiplexed HTTP/RPC/Web UI listen address")
	fs.StringVar(&cf.storage, "storage", "memory", "Storage driver (memory | cbs)")
	fs.StringVar(&cf.dsn, "dsn", "", "CBS DSN (defaults to .society/society.db when storage=cbs)")
	fs.StringVar(&cf.secretKeyFile, "secret-key-file", "", "Path to SecretBox master key file")
	fs.StringVar(&cf.publicBaseURL, "public-base-url", "", "Public base URL for webhooks and signed media links")
	fs.StringVar(&cf.defaultLocale, "default-locale", "zh-CN", "Default BCP-47 locale")
	fs.Var(&cf.apiKeys, "api-key", "Static API key (repeatable)")
	fs.BoolVar(&cf.requireAPIAuth, "require-api-auth", false, "Require API key authentication on RPC endpoints")
	fs.BoolVar(&cf.enableExternalAPI, "enable-external-api", true, "Enable ConnectRPC/gRPC/HTTP-JSON API endpoints")
	fs.BoolVar(&cf.enableMCP, "enable-mcp", false, "Enable same-port Argos MCP endpoint (/mcp)")
	fs.BoolVar(&cf.enableBridgeWS, "enable-bridge-ws", false, "Enable optional Connect WebSocket bridge listener")
	fs.StringVar(&cf.wsListen, "ws-listen", "127.0.0.1:8081", "Connect WebSocket bridge listen address")
	fs.StringVar(&cf.gojaTimeout, "goja-timeout", "5s", "Goja JS evaluation timeout")
	fs.BoolVar(&cf.trustProxy, "trust-proxy", false, "Trust X-Forwarded-* headers")
	fs.Var(&cf.setArgs, "set", "Override config field (key=value, repeatable)")
}

func (cf *commonConfigFlags) toLoadOptions(fs *flag.FlagSet, probeCBS bool) ConfigLoadOptions {
	flagVals := make(map[string]any)
	// Visit only explicitly provided CLI flags so defaults do not shadow YAML or persisted config.
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "listen":
			flagVals["listen"] = cf.listen
		case "storage":
			flagVals["storage"] = cf.storage
		case "dsn":
			flagVals["dsn"] = cf.dsn
		case "secret-key-file":
			flagVals["secret_key_file"] = cf.secretKeyFile
		case "public-base-url":
			flagVals["public_base_url"] = cf.publicBaseURL
		case "default-locale":
			flagVals["default_locale"] = cf.defaultLocale
		case "api-key":
			flagVals["api_keys"] = []string(cf.apiKeys)
		case "require-api-auth":
			flagVals["require_api_auth"] = cf.requireAPIAuth
		case "enable-external-api":
			flagVals["enable_external_api"] = cf.enableExternalAPI
		case "enable-mcp":
			flagVals["enable_mcp"] = cf.enableMCP
		case "enable-bridge-ws":
			flagVals["enable_bridge_ws"] = cf.enableBridgeWS
		case "ws-listen":
			flagVals["ws_listen"] = cf.wsListen
		case "goja-timeout":
			flagVals["goja_timeout"] = cf.gojaTimeout
		case "trust-proxy":
			flagVals["trust_proxy"] = cf.trustProxy
		}
	})
	return ConfigLoadOptions{
		ConfigFile:       cf.configFile,
		ProbeCBSIfExists: probeCBS,
		FlagValues:       flagVals,
		SetArgs:          []string(cf.setArgs),
	}
}

func runServeCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonConfigFlags
	var asJSON bool
	registerCommonConfigFlags(fs, &cf)
	fs.BoolVar(&asJSON, "json", false, "Emit structured JSON logs and startup event")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stdout, "Usage: society serve [flags]")
		_, _ = fmt.Fprintln(stdout, "\nStart the Society v2 server with zero-config defaults (memory store + mock.memory).")
		_, _ = fmt.Fprintln(stdout, "\nFlags:")
		fs.SetOutput(stdout)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	var handler slog.Handler
	if asJSON {
		handler = slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo})
	} else {
		handler = slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo})
	}
	logger := slog.New(handler)

	rt, err := NewRuntime(ctx, RuntimeOptions{
		Config: cf.toLoadOptions(fs, false),
		Logger: logger,
	})
	if err != nil {
		writeCommandError(stdout, stderr, asJSON, "serve", err)
		return 1
	}

	if err := rt.Start(ctx); err != nil {
		_ = rt.Shutdown(context.Background())
		writeCommandError(stdout, stderr, asJSON, "serve", err)
		return 1
	}

	if asJSON {
		writeJSON(stdout, map[string]any{
			"event":          "started",
			"version":        Version,
			"listen":         rt.Addr(),
			"base_url":       rt.BaseURL(),
			"storage":        rt.Config().Storage,
			"plaintext_mode": rt.Engine().SecretBox().IsPlaintext(),
			"external_api":   rt.WebServer().ExternalAPIEnabled(),
			"mcp":            rt.WebServer().MCPEnabled(),
			"ws_listen":      rt.WSAddr(),
		})
	} else {
		_, _ = fmt.Fprintf(stdout, "Society v2 (%s) listening on %s\n", Version, rt.BaseURL())
	}

	<-ctx.Done()

	drainCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := rt.Shutdown(drainCtx); err != nil {
		logger.Error("graceful shutdown completed with error", "error", err)
		return 1
	}
	return 0
}

type statusReport struct {
	OK             bool     `json:"ok"`
	Mode           string   `json:"mode"`
	Version        string   `json:"version"`
	Endpoint       string   `json:"endpoint"`
	Online         bool     `json:"online"`
	Health         string   `json:"health,omitempty"`
	Storage        string   `json:"storage,omitempty"`
	PlaintextMode  bool     `json:"plaintext_mode,omitempty"`
	ProvidersCount int      `json:"providers_count,omitempty"`
	Providers      []string `json:"providers,omitempty"`
	AccountsCount  int      `json:"accounts_count,omitempty"`
	Error          string   `json:"error,omitempty"`
}

func runStatusCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonConfigFlags
	var endpoint string
	var apiKey string
	var timeout time.Duration
	var asJSON bool
	registerCommonConfigFlags(fs, &cf)
	fs.StringVar(&endpoint, "endpoint", "", "Running Society server endpoint (e.g. http://127.0.0.1:8080)")
	fs.StringVar(&apiKey, "status-api-key", "", "API key for querying running server RPC status")
	fs.DurationVar(&timeout, "timeout", 5*time.Second, "Health probe timeout")
	fs.BoolVar(&asJSON, "json", false, "Output status as JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stdout, "Usage: society status [flags]")
		_, _ = fmt.Fprintln(stdout, "\nCheck running server health or report resolved runtime configuration status.")
		_, _ = fmt.Fprintln(stdout, "\nFlags:")
		fs.SetOutput(stdout)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	resolved, err := LoadConfig(ctx, cf.toLoadOptions(fs, true))
	if err != nil {
		writeCommandError(stdout, stderr, asJSON, "status", err)
		return 1
	}

	explicitEndpoint := strings.TrimSpace(endpoint) != ""
	target := strings.TrimSpace(endpoint)
	if target == "" {
		target = "http://" + resolved.Config.Listen
	}
	if !strings.Contains(target, "://") {
		target = "http://" + target
	}
	target = strings.TrimRight(target, "/")

	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	hc := &http.Client{Timeout: timeout}
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, target+"/healthz", nil)
	if err != nil {
		writeCommandError(stdout, stderr, asJSON, "status", err)
		return 1
	}

	report := statusReport{
		Version:       Version,
		Endpoint:      target,
		Storage:       resolved.Config.Storage,
		PlaintextMode: resolved.Config.SecretKeyFile == "",
	}

	resp, err := hc.Do(req)
	if err != nil {
		report.Online = false
		if explicitEndpoint {
			report.OK = false
			report.Mode = "remote"
			report.Error = err.Error()
			printStatusReport(stdout, report, asJSON)
			return 1
		}
		report.OK = true
		report.Mode = "offline_config"
		report.Health = "unreachable"
		printStatusReport(stdout, report, asJSON)
		return 0
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	report.Mode = "remote"
	report.Health = strings.TrimSpace(string(body))
	report.Online = resp.StatusCode == http.StatusOK
	report.OK = report.Online

	if report.Online {
		dialOpts := []connectsdk.Option{connectsdk.WithTimeout(timeout)}
		tok := strings.TrimSpace(apiKey)
		if tok == "" && len(cf.apiKeys) > 0 {
			tok = cf.apiKeys[0]
		}
		if tok != "" {
			dialOpts = append(dialOpts, connectsdk.WithAPIKey(tok))
		}
		if cli, dialErr := connectsdk.Dial(probeCtx, target, dialOpts...); dialErr == nil {
			if provs, pErr := cli.Providers().List(probeCtx, engine.ProviderFilter{}); pErr == nil {
				report.ProvidersCount = len(provs)
				for _, p := range provs {
					report.Providers = append(report.Providers, p.Type)
				}
			}
			if accs, aErr := cli.Accounts().List(probeCtx, storage.AccountFilter{}); aErr == nil {
				report.AccountsCount = len(accs)
			}
			_ = cli.Close(context.Background())
		}
	}

	printStatusReport(stdout, report, asJSON)
	if !report.OK {
		return 1
	}
	return 0
}

func printStatusReport(w io.Writer, r statusReport, asJSON bool) {
	if asJSON {
		writeJSON(w, r)
		return
	}
	state := "offline"
	if r.Online {
		state = "online"
	}
	_, _ = fmt.Fprintf(w, "Society v2 Status: %s (%s)\n", state, r.Endpoint)
	if r.Health != "" {
		_, _ = fmt.Fprintf(w, "  Health:    %s\n", r.Health)
	}
	if r.Online {
		_, _ = fmt.Fprintf(w, "  Providers: %d (%s)\n", r.ProvidersCount, strings.Join(r.Providers, ", "))
		_, _ = fmt.Fprintf(w, "  Accounts:  %d\n", r.AccountsCount)
	} else {
		_, _ = fmt.Fprintf(w, "  Storage:   %s\n", r.Storage)
		if r.Error != "" {
			_, _ = fmt.Fprintf(w, "  Error:     %s\n", r.Error)
		}
	}
}

func runConfigCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(stdout, `Usage: society config <subcommand> [flags]

Subcommands:
  schema   Export machine-readable JSON Schema for Society v2 configuration
  explain  Show effective 5-layer configuration values, sources, and masked secrets`)
		return 0
	}

	switch args[0] {
	case "schema":
		fs := flag.NewFlagSet("config schema", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var asJSON bool
		fs.BoolVar(&asJSON, "json", true, "Output schema as JSON")
		fs.Usage = func() {
			_, _ = fmt.Fprintln(stdout, "Usage: society config schema [--json]")
			fs.SetOutput(stdout)
			fs.PrintDefaults()
		}
		if err := fs.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		raw, err := ConfigJSONSchema()
		if err != nil {
			writeCommandError(stdout, stderr, asJSON, "config schema", err)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, string(raw))
		return 0

	case "explain":
		fs := flag.NewFlagSet("config explain", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var cf commonConfigFlags
		var asJSON bool
		registerCommonConfigFlags(fs, &cf)
		fs.BoolVar(&asJSON, "json", false, "Output resolved config provenance as JSON")
		fs.Usage = func() {
			_, _ = fmt.Fprintln(stdout, "Usage: society config explain [flags]")
			_, _ = fmt.Fprintln(stdout, "\nShow effective 5-layer configuration (code_default < file < persisted < flag < code_override) with secrets masked.")
			_, _ = fmt.Fprintln(stdout, "\nFlags:")
			fs.SetOutput(stdout)
			fs.PrintDefaults()
		}
		if err := fs.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		resolved, err := LoadConfig(ctx, cf.toLoadOptions(fs, true))
		if err != nil {
			writeCommandError(stdout, stderr, asJSON, "config explain", err)
			return 1
		}
		if asJSON {
			writeJSON(stdout, map[string]any{
				"version": Version,
				"entries": resolved.Entries,
			})
			return 0
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "FIELD\tVALUE\tSOURCE\tLOCATION")
		for _, e := range resolved.Entries {
			valBytes, _ := json.Marshal(e.Value)
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.Path, string(valBytes), e.Source, e.Location)
		}
		_ = tw.Flush()
		return 0

	default:
		_, _ = fmt.Fprintf(stderr, "unknown config subcommand %q (expected schema or explain)\n", args[0])
		return 2
	}
}

func runDoctorCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonConfigFlags
	var root string
	var asJSON bool
	registerCommonConfigFlags(fs, &cf)
	fs.StringVar(&root, "root", ".", "Repository root directory to audit go.mod and Go AST")
	fs.BoolVar(&asJSON, "json", false, "Output diagnostic report as JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stdout, "Usage: society doctor [flags]")
		_, _ = fmt.Fprintln(stdout, "\nRun architecture, dependency, zero-env AST, CBS Page-1, security, storage, provider, and Goja checks.")
		_, _ = fmt.Fprintln(stdout, "\nFlags:")
		fs.SetOutput(stdout)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	report := RunDoctor(ctx, DoctorOptions{
		Root:       root,
		ConfigOpts: cf.toLoadOptions(fs, false),
	})

	if asJSON {
		writeJSON(stdout, report)
	} else {
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "CHECK\tSTATUS\tMESSAGE")
		for _, c := range report.Checks {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", c.Name, strings.ToUpper(c.Status), c.Message)
		}
		_ = tw.Flush()
	}
	if !report.OK {
		return ExitCodeDoctorFailed
	}
	return 0
}

func runCallCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("call", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var endpoint string
	var apiKey string
	var timeout time.Duration
	var asJSON bool
	fs.StringVar(&endpoint, "endpoint", "http://127.0.0.1:8080", "Target Society ConnectRPC server URL")
	fs.StringVar(&apiKey, "api-key", "", "Optional Bearer API key")
	fs.DurationVar(&timeout, "timeout", 15*time.Second, "RPC call timeout")
	fs.BoolVar(&asJSON, "json", true, "Format output as JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stdout, "Usage: society call [flags] <Service/Method> [<json-body>]")
		_, _ = fmt.Fprintln(stdout, "\nDynamically invoke any ConnectRPC Unary RPC method and print JSON output.")
		_, _ = fmt.Fprintln(stdout, "\nFlags:")
		fs.SetOutput(stdout)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	pos := fs.Args()
	if len(pos) < 1 {
		writeCommandError(stdout, stderr, asJSON, "call", errors.New("missing required <Service/Method> argument"))
		return 2
	}
	bodyJSON := "{}"
	if len(pos) >= 2 {
		bodyJSON = pos[1]
	}

	resp, err := InvokeUnaryConnect(ctx, CallOptions{
		Endpoint:   endpoint,
		APIKey:     apiKey,
		FullMethod: pos[0],
		BodyJSON:   bodyJSON,
		Timeout:    timeout,
	})
	if err != nil {
		writeCommandError(stdout, stderr, asJSON, "call", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, string(resp))
	return 0
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeCommandError(stdout, stderr io.Writer, asJSON bool, cmd string, err error) {
	if asJSON {
		writeJSON(stdout, map[string]any{
			"ok":      false,
			"command": cmd,
			"error":   err.Error(),
		})
		return
	}
	_, _ = fmt.Fprintf(stderr, "%s: %v\n", cmd, err)
}
