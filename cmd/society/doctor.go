package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/security"
	gojascript "github.com/eslizn/society/plugin/script/goja"
	cbsstore "github.com/eslizn/society/plugin/storage/cbs"
	"github.com/eslizn/society/plugin/storage/memory"
	"github.com/eslizn/society/provider/mock"
	"github.com/eslizn/society/provider/telegram"
	"github.com/eslizn/society/provider/tiktok"
	wechatoa "github.com/eslizn/society/provider/wechat_oa"
	xprovider "github.com/eslizn/society/provider/x"
)

const (
	doctorStatusPass = "pass"
	doctorStatusWarn = "warn"
	doctorStatusFail = "fail"

	// ExitCodeDoctorFailed is returned by `society doctor` when any check fails.
	ExitCodeDoctorFailed = 5
)

// DoctorOptions configures `society doctor` checks.
type DoctorOptions struct {
	Root       string
	ConfigOpts ConfigLoadOptions
	Store      storage.Store
}

// DoctorCheck represents a single diagnostic result.
type DoctorCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

// DoctorReport is the machine-readable output of `society doctor`.
type DoctorReport struct {
	OK      bool          `json:"ok"`
	Version string        `json:"version"`
	Checks  []DoctorCheck `json:"checks"`
}

// RunDoctor executes all Society v2 architecture, security, storage, provider, and Goja checks.
func RunDoctor(ctx context.Context, opts DoctorOptions) DoctorReport {
	if ctx == nil {
		ctx = context.Background()
	}
	root := strings.TrimSpace(opts.Root)
	if root == "" {
		root = "."
	}

	var checks []DoctorCheck
	add := func(c DoctorCheck) {
		checks = append(checks, c)
	}

	// 1. Go toolchain version >= 1.27.
	add(checkGoVersion(runtime.Version()))

	// 2. Module dependency guardrails (Iron Rule 1).
	add(checkModuleDependencies(root))

	// 3. AST scan for forbidden os.Getenv / os.LookupEnv in non-test Go files (Iron Rule 2).
	add(checkZeroEnvAST(root))

	// 4. CBS Page-1 DDL budget < 3000B (Iron Rule 4).
	add(checkCBSPage1Budget())

	// 5. Config resolution check.
	resolved, cfgErr := LoadConfig(ctx, opts.ConfigOpts)
	if cfgErr != nil {
		add(DoctorCheck{
			Name:    "config",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("failed to resolve config: %v", cfgErr),
		})
	} else {
		add(DoctorCheck{
			Name:    "config",
			Status:  doctorStatusPass,
			Message: fmt.Sprintf("resolved %d config fields cleanly (storage=%s, locale=%s)", len(resolved.Entries), resolved.Config.Storage, resolved.Config.DefaultLocale),
			Details: map[string]any{
				"storage":        resolved.Config.Storage,
				"default_locale": resolved.Config.DefaultLocale,
				"listen":         resolved.Config.Listen,
			},
		})
	}

	var cfg Config
	if resolved != nil {
		cfg = resolved.Config
	}

	// 6. Secret key file presence, validity, and 0600 permissions.
	add(checkSecretKeyFile(cfg.SecretKeyFile))

	// 7. Storage open/ping check (reusing handle for live checks below).
	storageCheck, store, closeStore := checkStorageHealth(ctx, cfg, opts.Store)
	if closeStore != nil {
		defer closeStore()
	}
	add(storageCheck)

	// 8. Built-in providers registration & descriptor check.
	factories := builtinProviderFactories()
	add(checkProviders(factories))

	// 9. Goja JavaScript sandbox readiness check.
	add(checkGojaRuntime(ctx, cfg.GojaTimeout))

	// 10. Live persisted state checks (accounts/credentials, remote nodes, Goja plugins).
	isMemory := opts.Store == nil && (cfg.Storage == "" || cfg.Storage == "memory") && strings.TrimSpace(cfg.DSN) == ""
	add(checkAccountsCredentials(ctx, store, factories, isMemory))
	add(checkRemoteNodes(ctx, store, isMemory))
	add(checkPersistedPlugins(ctx, store, cfg.GojaTimeout, isMemory))

	ok := true
	for _, c := range checks {
		if c.Status == doctorStatusFail {
			ok = false
			break
		}
	}
	return DoctorReport{
		OK:      ok,
		Version: Version,
		Checks:  checks,
	}
}

func checkGoVersion(raw string) DoctorCheck {
	major, minor, ok := parseGoMajorMinor(raw)
	if !ok {
		return DoctorCheck{
			Name:    "go_version",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("unable to parse Go runtime version %q (requires >= go1.27)", raw),
		}
	}
	if major > 1 || (major == 1 && minor >= 27) {
		return DoctorCheck{
			Name:    "go_version",
			Status:  doctorStatusPass,
			Message: fmt.Sprintf("Go runtime %s satisfies >= 1.27", raw),
			Details: map[string]any{"version": raw, "major": major, "minor": minor},
		}
	}
	return DoctorCheck{
		Name:    "go_version",
		Status:  doctorStatusFail,
		Message: fmt.Sprintf("Go runtime %s is below minimum required 1.27", raw),
		Details: map[string]any{"version": raw, "major": major, "minor": minor},
	}
}

func parseGoMajorMinor(v string) (major, minor int, ok bool) {
	s := strings.TrimPrefix(strings.TrimSpace(v), "go")
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, false
	}
	// Trim any prerelease suffix from minor (e.g. "27rc1").
	minorStr := parts[1]
	digitsEnd := 0
	for digitsEnd < len(minorStr) && minorStr[digitsEnd] >= '0' && minorStr[digitsEnd] <= '9' {
		digitsEnd++
	}
	if digitsEnd == 0 {
		return 0, 0, false
	}
	min, err := strconv.Atoi(minorStr[:digitsEnd])
	if err != nil {
		return 0, 0, false
	}
	return maj, min, true
}

type parsedGoMod struct {
	Path     string
	Module   string
	Requires []string
}

func checkModuleDependencies(root string) DoctorCheck {
	var modFiles []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "node_modules" || name == ".society" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == "go.mod" {
			modFiles = append(modFiles, path)
		}
		return nil
	})
	if err != nil {
		return DoctorCheck{
			Name:    "module_dependencies",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("failed to scan go.mod files under %q: %v", root, err),
		}
	}
	if len(modFiles) == 0 {
		return DoctorCheck{
			Name:    "module_dependencies",
			Status:  doctorStatusWarn,
			Message: fmt.Sprintf("no go.mod files found under %q", root),
		}
	}

	var violations []string
	for _, mf := range modFiles {
		parsed, parseErr := parseGoModFile(mf)
		if parseErr != nil {
			violations = append(violations, fmt.Sprintf("%s: parse error: %v", mf, parseErr))
			continue
		}
		rel, _ := filepath.Rel(root, mf)
		if rel == "" {
			rel = mf
		}
		for _, dep := range parsed.Requires {
			// Global Iron Rule 1 ban: ZERO grpc-go or connect-go anywhere.
			if dep == "google.golang.org/grpc" || strings.HasPrefix(dep, "google.golang.org/grpc/") ||
				dep == "connectrpc.com/connect" || strings.HasPrefix(dep, "connectrpc.com/connect/") {
				violations = append(violations, fmt.Sprintf("%s (%s): forbidden RPC framework dependency %q", rel, parsed.Module, dep))
				continue
			}

			// Module-specific isolation boundaries.
			switch parsed.Module {
			case "github.com/eslizn/society/core":
				if dep != "github.com/argos-io/argos/core" {
					violations = append(violations, fmt.Sprintf("%s: core/ forbids dependency %q", rel, dep))
				}
			case "github.com/eslizn/society/sdk":
				if dep != "github.com/eslizn/society/core" {
					violations = append(violations, fmt.Sprintf("%s: sdk/ forbids dependency %q", rel, dep))
				}
			case "github.com/eslizn/society/gen/go":
				if dep != "github.com/argos-io/argos/core" && dep != "google.golang.org/protobuf" {
					violations = append(violations, fmt.Sprintf("%s: gen/go/ forbids dependency %q", rel, dep))
				}
			case "github.com/eslizn/society/sdk/connect":
				if !isAllowedSDKConnectDep(dep) {
					violations = append(violations, fmt.Sprintf("%s: sdk/connect/ forbids dependency %q", rel, dep))
				}
			case "github.com/eslizn/society/provider/mock",
				"github.com/eslizn/society/provider/remote",
				"github.com/eslizn/society/provider/tiktok":
				if dep != "github.com/eslizn/society/core" && dep != "github.com/eslizn/society/testing/societytest" {
					violations = append(violations, fmt.Sprintf("%s: %s forbids external dependency %q", rel, parsed.Module, dep))
				}
			case "github.com/eslizn/society/testing/societytest":
				if dep != "github.com/eslizn/society/core" {
					violations = append(violations, fmt.Sprintf("%s: testing/societytest forbids dependency %q", rel, dep))
				}
			case "github.com/eslizn/society/tools/dev":
				violations = append(violations, fmt.Sprintf("%s: tools/dev forbids external dependency %q", rel, dep))
			case "github.com/eslizn/society/plugin":
				if dep == "github.com/dop251/goja" || strings.HasPrefix(dep, "github.com/dop251/goja/") ||
					dep == "github.com/eslizn/cbs" || strings.HasPrefix(dep, "github.com/eslizn/cbs/") {
					violations = append(violations, fmt.Sprintf("%s: root plugin/ forbids isolated sub-module dependency %q", rel, dep))
				} else if !isAllowedRootPluginDep(dep) {
					violations = append(violations, fmt.Sprintf("%s: root plugin/ forbids unexpected third-party dependency %q", rel, dep))
				}
			}
		}
	}

	if len(violations) > 0 {
		return DoctorCheck{
			Name:    "module_dependencies",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("found %d dependency boundary violation(s) across %d go.mod files", len(violations), len(modFiles)),
			Details: map[string]any{"modules_scanned": len(modFiles), "violations": violations},
		}
	}
	return DoctorCheck{
		Name:    "module_dependencies",
		Status:  doctorStatusPass,
		Message: fmt.Sprintf("audited %d go.mod files: zero forbidden dependencies (no grpc-go/connect-go; core/sdk/mock/remote/societytest/plugin boundaries intact)", len(modFiles)),
		Details: map[string]any{"modules_scanned": len(modFiles)},
	}
}

func isAllowedRootPluginDep(dep string) bool {
	allowedPrefixes := []string{
		"github.com/eslizn/society/core",
		"github.com/eslizn/society/gen/go",
		"github.com/argos-io/argos/core",
		"github.com/argos-io/argos/plugin",
		"github.com/argos-io/argos/plugin/codec/proto",
		"github.com/argos-io/argos/testing/argostest",
		"google.golang.org/protobuf",
	}
	for _, p := range allowedPrefixes {
		if dep == p {
			return true
		}
	}
	return false
}

func isAllowedSDKConnectDep(dep string) bool {
	switch dep {
	case "github.com/eslizn/society/core",
		"github.com/eslizn/society/sdk",
		"github.com/eslizn/society/gen/go",
		"github.com/argos-io/argos/core",
		"github.com/argos-io/argos/plugin",
		"github.com/argos-io/argos/plugin/codec/proto",
		"github.com/argos-io/argos/testing/argostest",
		"google.golang.org/protobuf":
		return true
	default:
		return false
	}
}

func parseGoModFile(path string) (parsedGoMod, error) {
	f, err := os.Open(path)
	if err != nil {
		return parsedGoMod{}, err
	}
	defer func() { _ = f.Close() }()

	res := parsedGoMod{Path: path}
	scanner := bufio.NewScanner(f)
	inRequire := false
	inReplace := false

	for scanner.Scan() {
		line := scanner.Text()
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if inRequire {
			if line == ")" {
				inRequire = false
				continue
			}
			fields := strings.Fields(line)
			if len(fields) >= 1 {
				res.Requires = append(res.Requires, strings.Trim(fields[0], `"`))
			}
			continue
		}
		if inReplace {
			if line == ")" {
				inReplace = false
			}
			continue
		}

		switch {
		case strings.HasPrefix(line, "module "):
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				res.Module = strings.Trim(fields[1], `"`)
			}
		case line == "require (" || strings.HasPrefix(line, "require("):
			inRequire = true
		case strings.HasPrefix(line, "require "):
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[1] != "(" {
				res.Requires = append(res.Requires, strings.Trim(fields[1], `"`))
			} else if len(fields) >= 2 && fields[1] == "(" {
				inRequire = true
			}
		case line == "replace (" || strings.HasPrefix(line, "replace("):
			inReplace = true
		}
	}
	if err := scanner.Err(); err != nil {
		return parsedGoMod{}, err
	}
	return res, nil
}

func checkZeroEnvAST(root string) DoctorCheck {
	fset := token.NewFileSet()
	var scanned int
	var violations []string

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "node_modules" || name == ".society" {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		scanned++
		fileAST, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			rel, _ := filepath.Rel(root, path)
			violations = append(violations, fmt.Sprintf("%s: AST parse error: %v", rel, parseErr))
			return nil
		}

		osAliases := map[string]bool{}
		dotImportOS := false
		for _, imp := range fileAST.Imports {
			impPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil || impPath != "os" {
				continue
			}
			if imp.Name == nil {
				osAliases["os"] = true
			} else if imp.Name.Name == "." {
				dotImportOS = true
			} else if imp.Name.Name != "_" {
				osAliases[imp.Name.Name] = true
			}
		}
		if len(osAliases) == 0 && !dotImportOS {
			return nil
		}

		rel, _ := filepath.Rel(root, path)
		if rel == "" {
			rel = path
		}
		ast.Inspect(fileAST, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch fun := call.Fun.(type) {
			case *ast.SelectorExpr:
				ident, ok := fun.X.(*ast.Ident)
				if ok && osAliases[ident.Name] && (fun.Sel.Name == "Getenv" || fun.Sel.Name == "LookupEnv") {
					pos := fset.Position(call.Pos())
					violations = append(violations, fmt.Sprintf("%s:%d: forbidden %s.%s call", rel, pos.Line, ident.Name, fun.Sel.Name))
				}
			case *ast.Ident:
				if dotImportOS && (fun.Name == "Getenv" || fun.Name == "LookupEnv") {
					pos := fset.Position(call.Pos())
					violations = append(violations, fmt.Sprintf("%s:%d: forbidden dot-imported os.%s call", rel, pos.Line, fun.Name))
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		return DoctorCheck{
			Name:    "zero_env_ast",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("failed to AST-scan Go files under %q: %v", root, err),
		}
	}
	if scanned == 0 {
		return DoctorCheck{
			Name:    "zero_env_ast",
			Status:  doctorStatusWarn,
			Message: fmt.Sprintf("no non-test .go files found under %q", root),
		}
	}
	if len(violations) > 0 {
		return DoctorCheck{
			Name:    "zero_env_ast",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("found %d forbidden os.Getenv/os.LookupEnv call(s) across %d files", len(violations), scanned),
			Details: map[string]any{"files_scanned": scanned, "violations": violations},
		}
	}
	return DoctorCheck{
		Name:    "zero_env_ast",
		Status:  doctorStatusPass,
		Message: fmt.Sprintf("AST-scanned %d non-test .go files: zero os.Getenv / os.LookupEnv calls", scanned),
		Details: map[string]any{"files_scanned": scanned},
	}
}

func checkCBSPage1Budget() DoctorCheck {
	stmts := cbsstore.SchemaStatements()
	ddlBytes := cbsstore.SchemaDDLBytes()
	budget := cbsstore.MaxPage1DDLBytes
	tableCount := 0
	for _, stmt := range stmts {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "CREATE TABLE") {
			tableCount++
		}
	}
	details := map[string]any{
		"ddl_bytes":          ddlBytes,
		"page1_budget_bytes": budget,
		"table_count":        tableCount,
		"object_count":       len(stmts),
	}
	if ddlBytes >= budget {
		return DoctorCheck{
			Name:    "cbs_page1_ddl",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("CBS DDL size %dB exceeds Page-1 budget (%dB)", ddlBytes, budget),
			Details: details,
		}
	}
	return DoctorCheck{
		Name:    "cbs_page1_ddl",
		Status:  doctorStatusPass,
		Message: fmt.Sprintf("CBS compact DDL is %dB (< %dB Page-1 budget)", ddlBytes, budget),
		Details: details,
	}
}

func checkSecretKeyFile(path string) DoctorCheck {
	path = strings.TrimSpace(path)
	if path == "" {
		return DoctorCheck{
			Name:    "secret_key_file",
			Status:  doctorStatusWarn,
			Message: "no --secret-key-file configured; SecretBox runs in development plaintext mode (not recommended for production)",
			Details: map[string]any{"mode": "plaintext_dev"},
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return DoctorCheck{
			Name:    "secret_key_file",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("secret key file %q not accessible: %v", path, err),
		}
	}
	if info.IsDir() {
		return DoctorCheck{
			Name:    "secret_key_file",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("secret key path %q is a directory, expected a key file", path),
		}
	}
	if _, err := security.LoadSecretBoxFromFile(path); err != nil {
		return DoctorCheck{
			Name:    "secret_key_file",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("secret key file %q failed validation: %v", path, err),
		}
	}
	perm := info.Mode().Perm()
	if perm&0o077 != 0 {
		return DoctorCheck{
			Name:    "secret_key_file",
			Status:  doctorStatusWarn,
			Message: fmt.Sprintf("secret key file %q has permissive mode %04o; recommend chmod 0600", path, perm),
			Details: map[string]any{"path": path, "mode": fmt.Sprintf("%04o", perm), "recommended": "0600"},
		}
	}
	return DoctorCheck{
		Name:    "secret_key_file",
		Status:  doctorStatusPass,
		Message: fmt.Sprintf("secret key file %q loaded cleanly (mode %04o)", path, perm),
		Details: map[string]any{"path": path, "mode": fmt.Sprintf("%04o", perm)},
	}
}

func checkStorageHealth(ctx context.Context, cfg Config, injected storage.Store) (DoctorCheck, storage.Store, func()) {
	if injected != nil {
		if err := injected.Ping(ctx); err != nil {
			return DoctorCheck{
				Name:    "storage",
				Status:  doctorStatusFail,
				Message: fmt.Sprintf("injected store ping failed: %v", err),
			}, injected, nil
		}
		return DoctorCheck{
			Name:    "storage",
			Status:  doctorStatusPass,
			Message: "injected storage healthy",
			Details: map[string]any{"driver": "injected"},
		}, injected, nil
	}

	driver := cfg.Storage
	if driver == "" {
		driver = "memory"
	}
	// If user passed explicit --dsn without overriding --storage, test CBS directly on that DSN.
	if driver == "memory" && strings.TrimSpace(cfg.DSN) != "" {
		driver = "cbs"
	}
	switch driver {
	case "memory":
		st := memory.New()
		if err := st.Ping(ctx); err != nil {
			_ = st.Close()
			return DoctorCheck{
				Name:    "storage",
				Status:  doctorStatusFail,
				Message: fmt.Sprintf("memory store ping failed: %v", err),
			}, nil, nil
		}
		return DoctorCheck{
			Name:    "storage",
			Status:  doctorStatusPass,
			Message: "memory storage healthy (zero-config default)",
			Details: map[string]any{"driver": "memory", "dsn": ":memory:"},
		}, st, func() { _ = st.Close() }
	case "cbs":
		dsn := strings.TrimSpace(cfg.DSN)
		if dsn == "" {
			dsn = ":memory:"
		}
		cs, err := cbsstore.Open(ctx, dsn)
		if err != nil {
			return DoctorCheck{
				Name:    "storage",
				Status:  doctorStatusFail,
				Message: fmt.Sprintf("CBS open failed: %v", err),
			}, nil, nil
		}
		if err := cs.Ping(ctx); err != nil {
			_ = cs.Close()
			return DoctorCheck{
				Name:    "storage",
				Status:  doctorStatusFail,
				Message: fmt.Sprintf("CBS ping failed: %v", err),
			}, nil, nil
		}
		info, err := cs.Info(ctx)
		if err != nil {
			_ = cs.Close()
			return DoctorCheck{
				Name:    "storage",
				Status:  doctorStatusFail,
				Message: fmt.Sprintf("CBS info failed: %v", err),
			}, nil, nil
		}
		if info.SQLiteSchemaBytes >= cbsstore.MaxPage1DDLBytes {
			return DoctorCheck{
				Name:    "storage",
				Status:  doctorStatusFail,
				Message: fmt.Sprintf("CBS sqlite_schema size %dB exceeds Page-1 budget (%dB)", info.SQLiteSchemaBytes, cbsstore.MaxPage1DDLBytes),
				Details: info,
			}, cs, func() { _ = cs.Close() }
		}
		return DoctorCheck{
			Name:    "storage",
			Status:  doctorStatusPass,
			Message: fmt.Sprintf("CBS storage healthy (kind=%s, dsn=%s, schema_v=%d, sqlite_schema=%dB)", info.BackendKind, info.RedactedDSN, info.SchemaVersion, info.SQLiteSchemaBytes),
			Details: info,
		}, cs, func() { _ = cs.Close() }
	default:
		return DoctorCheck{
			Name:    "storage",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("unsupported storage driver %q", driver),
		}, nil, nil
	}
}

func builtinProviderFactories() []provider.ProviderFactory {
	return []provider.ProviderFactory{
		mock.NewFactory(),
		telegram.NewBotFactory(),
		telegram.NewMTProtoFactory(),
		wechatoa.NewFactory(),
		xprovider.NewFactory(),
		tiktok.NewFactory(),
	}
}

func checkProviders(factories []provider.ProviderFactory) DoctorCheck {
	names := make([]string, 0, len(factories))
	for _, f := range factories {
		desc := f.Descriptor()
		if err := provider.ValidateProviderType(desc.Type); err != nil {
			return DoctorCheck{
				Name:    "providers",
				Status:  doctorStatusFail,
				Message: fmt.Sprintf("invalid provider type %q: %v", desc.Type, err),
			}
		}
		names = append(names, desc.Type)
	}
	return DoctorCheck{
		Name:    "providers",
		Status:  doctorStatusPass,
		Message: fmt.Sprintf("%d built-in providers ready: %s", len(names), strings.Join(names, ", ")),
		Details: map[string]any{"providers": names},
	}
}

func checkGojaRuntime(ctx context.Context, timeout time.Duration) DoctorCheck {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	rt := gojascript.New(gojascript.Options{
		EvalTimeout: timeout,
	})
	defer func() { _ = rt.Close(context.Background()) }()

	res, err := rt.Validate(ctx, domain.PluginRecord{
		PluginID:   "doctor.smoke",
		Name:       "Doctor Smoke",
		Kind:       domain.PluginKindJS,
		SourceCode: `function apply(ctx) { console.info("ok"); }`,
	})
	if err != nil || !res.Valid {
		return DoctorCheck{
			Name:    "goja_runtime",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("Goja sandbox smoke validation failed: err=%v diagnostics=%v", err, res.Diagnostics),
		}
	}
	return DoctorCheck{
		Name:    "goja_runtime",
		Status:  doctorStatusPass,
		Message: fmt.Sprintf("Goja JavaScript sandbox ready (eval_timeout=%s)", timeout),
		Details: map[string]any{"eval_timeout": timeout.String()},
	}
}

func checkAccountsCredentials(ctx context.Context, st storage.Store, factories []provider.ProviderFactory, isMemory bool) DoctorCheck {
	if st == nil {
		return DoctorCheck{
			Name:    "accounts_credentials",
			Status:  doctorStatusWarn,
			Message: "storage unavailable; skipped persisted accounts credential check",
		}
	}
	accounts, err := st.ListAccounts(ctx, storage.AccountFilter{})
	if err != nil {
		return DoctorCheck{
			Name:    "accounts_credentials",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("failed to list persisted accounts: %v", err),
		}
	}
	if len(accounts) == 0 {
		msg := "0 persisted accounts"
		if isMemory {
			msg = "0 persisted accounts (memory mode)"
		}
		return DoctorCheck{
			Name:    "accounts_credentials",
			Status:  doctorStatusPass,
			Message: msg,
			Details: map[string]any{"accounts_checked": 0},
		}
	}

	descByType := make(map[string]provider.ProviderDescriptor, len(factories))
	for _, f := range factories {
		desc := f.Descriptor()
		descByType[desc.Type] = desc
	}
	remoteProviders := make(map[string]bool)
	if nodes, nErr := st.ListRemoteNodes(ctx, storage.RemoteNodeFilter{}); nErr == nil {
		for _, n := range nodes {
			for _, pid := range n.ProviderIDs {
				remoteProviders[pid] = true
			}
		}
	}

	var issues []map[string]any
	for _, acc := range accounts {
		desc, isBuiltin := descByType[acc.ProviderID]
		if !isBuiltin {
			if !remoteProviders[acc.ProviderID] {
				issues = append(issues, map[string]any{
					"account_id":  acc.AccountID,
					"provider_id": acc.ProviderID,
					"issue":       "provider_not_registered",
				})
			}
			continue
		}
		var schema struct {
			Required []string `json:"required"`
		}
		if len(desc.ConfigSchema) > 0 {
			_ = json.Unmarshal(desc.ConfigSchema, &schema)
		}
		var missing []string
		for _, reqKey := range schema.Required {
			v, ok := acc.Config[reqKey]
			if !ok || v == nil {
				missing = append(missing, reqKey)
				continue
			}
			if s, isStr := v.(string); isStr && strings.TrimSpace(s) == "" {
				missing = append(missing, reqKey)
			}
		}
		if len(missing) > 0 {
			// Never include config values; report key names only.
			issues = append(issues, map[string]any{
				"account_id":   acc.AccountID,
				"provider_id":  acc.ProviderID,
				"missing_keys": missing,
			})
		}
	}
	if len(issues) > 0 {
		return DoctorCheck{
			Name:    "accounts_credentials",
			Status:  doctorStatusWarn,
			Message: fmt.Sprintf("%d of %d persisted account(s) have missing credentials or unregistered providers", len(issues), len(accounts)),
			Details: map[string]any{"accounts_checked": len(accounts), "issues": issues},
		}
	}
	return DoctorCheck{
		Name:    "accounts_credentials",
		Status:  doctorStatusPass,
		Message: fmt.Sprintf("all %d persisted account(s) have registered providers and required credential keys present", len(accounts)),
		Details: map[string]any{"accounts_checked": len(accounts)},
	}
}

func checkRemoteNodes(ctx context.Context, st storage.Store, isMemory bool) DoctorCheck {
	if st == nil {
		return DoctorCheck{
			Name:    "remote_nodes",
			Status:  doctorStatusWarn,
			Message: "storage unavailable; skipped remote bridge node check",
		}
	}
	nodes, err := st.ListRemoteNodes(ctx, storage.RemoteNodeFilter{})
	if err != nil {
		return DoctorCheck{
			Name:    "remote_nodes",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("failed to list persisted remote bridge nodes: %v", err),
		}
	}
	if len(nodes) == 0 {
		msg := "0 persisted remote bridge nodes"
		if isMemory {
			msg = "0 persisted remote bridge nodes (memory mode)"
		}
		return DoctorCheck{
			Name:    "remote_nodes",
			Status:  doctorStatusPass,
			Message: msg,
			Details: map[string]any{"total": 0, "online": 0, "offline": []string{}},
		}
	}

	var offlineIDs []string
	online := 0
	for _, n := range nodes {
		if n.Status == domain.BridgeNodeStatusOffline {
			offlineIDs = append(offlineIDs, n.NodeID)
		} else if n.Status == domain.BridgeNodeStatusOnline {
			online++
		}
	}
	if len(offlineIDs) > 0 {
		return DoctorCheck{
			Name:    "remote_nodes",
			Status:  doctorStatusWarn,
			Message: fmt.Sprintf("%d of %d persisted remote bridge node(s) offline: %s", len(offlineIDs), len(nodes), strings.Join(offlineIDs, ", ")),
			Details: map[string]any{"total": len(nodes), "online": online, "offline": offlineIDs},
		}
	}
	return DoctorCheck{
		Name:    "remote_nodes",
		Status:  doctorStatusPass,
		Message: fmt.Sprintf("%d/%d persisted remote bridge node(s) online", online, len(nodes)),
		Details: map[string]any{"total": len(nodes), "online": online, "offline": []string{}},
	}
}

func checkPersistedPlugins(ctx context.Context, st storage.Store, timeout time.Duration, isMemory bool) DoctorCheck {
	if st == nil {
		return DoctorCheck{
			Name:    "persisted_plugins",
			Status:  doctorStatusWarn,
			Message: "storage unavailable; skipped persisted JS plugin validation",
		}
	}
	plugins, err := st.ListPlugins(ctx, storage.PluginFilter{Kind: domain.PluginKindJS})
	if err != nil {
		return DoctorCheck{
			Name:    "persisted_plugins",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("failed to list persisted JS plugins: %v", err),
		}
	}
	if len(plugins) == 0 {
		msg := "0 persisted JS plugins"
		if isMemory {
			msg = "0 persisted JS plugins (memory mode)"
		}
		return DoctorCheck{
			Name:    "persisted_plugins",
			Status:  doctorStatusPass,
			Message: msg,
			Details: map[string]any{"checked": 0},
		}
	}

	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	rt := gojascript.New(gojascript.Options{EvalTimeout: timeout})
	defer func() { _ = rt.Close(context.Background()) }()

	var enabledInvalid []map[string]any
	var disabledInvalid []map[string]any
	for _, rec := range plugins {
		res, valErr := rt.Validate(ctx, rec)
		if valErr == nil && res.Valid {
			continue
		}
		entry := map[string]any{
			"plugin_id":   rec.PluginID,
			"enabled":     rec.Enabled,
			"diagnostics": res.Diagnostics,
		}
		if valErr != nil {
			entry["error"] = valErr.Error()
		}
		if rec.Enabled {
			enabledInvalid = append(enabledInvalid, entry)
		} else {
			disabledInvalid = append(disabledInvalid, entry)
		}
	}
	if len(enabledInvalid) > 0 {
		return DoctorCheck{
			Name:    "persisted_plugins",
			Status:  doctorStatusFail,
			Message: fmt.Sprintf("%d enabled JS plugin(s) failed validation (%d disabled invalid)", len(enabledInvalid), len(disabledInvalid)),
			Details: map[string]any{"checked": len(plugins), "enabled_invalid": enabledInvalid, "disabled_invalid": disabledInvalid},
		}
	}
	if len(disabledInvalid) > 0 {
		return DoctorCheck{
			Name:    "persisted_plugins",
			Status:  doctorStatusWarn,
			Message: fmt.Sprintf("%d disabled JS plugin(s) failed validation", len(disabledInvalid)),
			Details: map[string]any{"checked": len(plugins), "disabled_invalid": disabledInvalid},
		}
	}
	return DoctorCheck{
		Name:    "persisted_plugins",
		Status:  doctorStatusPass,
		Message: fmt.Sprintf("all %d persisted JS plugin(s) validated cleanly", len(plugins)),
		Details: map[string]any{"checked": len(plugins)},
	}
}
