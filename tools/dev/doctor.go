package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

const (
	doctorPass = "pass"
	doctorFail = "fail"
)

type doctorCheck struct {
	Name    string         `json:"name"`
	Status  string         `json:"status"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

type doctorReport struct {
	OK     bool          `json:"ok"`
	Checks []doctorCheck `json:"checks"`
}

type parsedGoMod struct {
	Path     string
	Module   string
	Requires []string
}

func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "output JSON report")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	rep := runDoctor(root)
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return err
		}
	} else {
		for _, c := range rep.Checks {
			fmt.Printf("[%s] %-20s %s\n", strings.ToUpper(c.Status), c.Name, c.Message)
		}
	}
	if !rep.OK {
		return errors.New("doctor reported ok=false")
	}
	return nil
}

func runDoctor(root string) doctorReport {
	checks := []doctorCheck{
		checkGoVersion(),
		checkWorkspaceModules(root),
		checkModuleDependencies(root),
		checkZeroEnvAST(root),
		checkNoUIOrAdminImports(root),
		checkReleaseMetadata(root),
	}
	ok := true
	for _, c := range checks {
		if c.Status == doctorFail {
			ok = false
			break
		}
	}
	return doctorReport{OK: ok, Checks: checks}
}

func checkGoVersion() doctorCheck {
	ver := runtime.Version()
	trimmed := strings.TrimPrefix(ver, "go")
	parts := strings.Split(trimmed, ".")
	if len(parts) < 2 {
		return doctorCheck{
			Name:    "go_version",
			Status:  doctorFail,
			Message: fmt.Sprintf("unable to parse Go version %q", ver),
		}
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || major < 1 || (major == 1 && minor < 27) {
		return doctorCheck{
			Name:    "go_version",
			Status:  doctorFail,
			Message: fmt.Sprintf("Go runtime %s does not satisfy >= 1.27", ver),
			Details: map[string]any{"version": ver},
		}
	}
	return doctorCheck{
		Name:    "go_version",
		Status:  doctorPass,
		Message: fmt.Sprintf("Go runtime %s satisfies >= 1.27", ver),
		Details: map[string]any{"version": ver, "major": major, "minor": minor},
	}
}

func collectGoMods(root string) ([]string, error) {
	var mods []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == "go.mod" {
			rel, _ := filepath.Rel(root, filepath.Dir(path))
			mods = append(mods, normalizeModPath(rel))
		}
		return nil
	})
	slices.Sort(mods)
	return mods, err
}

func checkWorkspaceModules(root string) doctorCheck {
	workMods, err := parseGoWork(filepath.Join(root, "go.work"))
	if err != nil {
		return doctorCheck{
			Name:    "workspace_modules",
			Status:  doctorFail,
			Message: fmt.Sprintf("failed to parse go.work: %v", err),
		}
	}
	slices.Sort(workMods)
	diskMods, err := collectGoMods(root)
	if err != nil {
		return doctorCheck{
			Name:    "workspace_modules",
			Status:  doctorFail,
			Message: fmt.Sprintf("failed to scan go.mod files: %v", err),
		}
	}
	if !slices.Equal(workMods, diskMods) {
		return doctorCheck{
			Name:    "workspace_modules",
			Status:  doctorFail,
			Message: fmt.Sprintf("go.work modules (%v) do not match go.mod files on disk (%v)", workMods, diskMods),
			Details: map[string]any{"go_work": workMods, "on_disk": diskMods},
		}
	}
	return doctorCheck{
		Name:    "workspace_modules",
		Status:  doctorPass,
		Message: fmt.Sprintf("go.work matches all %d go.mod modules on disk", len(workMods)),
		Details: map[string]any{"modules": workMods},
	}
}

func checkModuleDependencies(root string) doctorCheck {
	modDirs, err := collectGoMods(root)
	if err != nil {
		return doctorCheck{
			Name:    "module_dependencies",
			Status:  doctorFail,
			Message: fmt.Sprintf("failed to scan go.mod files: %v", err),
		}
	}

	forbiddenGlobal := []string{
		"google.golang.org/grpc",
		"connectrpc.com/connect",
		"github.com/argos-io/argos",
		"github.com/eslizn/cbs",
	}

	allowedProviderDeps := map[string]bool{
		"github.com/eslizn/society/core":                true,
		"github.com/eslizn/society/testing/societytest": true,
		"github.com/dop251/goja":                        true,
		"github.com/dlclark/regexp2":                    true,
		"github.com/dlclark/regexp2/v2":                 true,
		"github.com/go-sourcemap/sourcemap":             true,
		"github.com/google/pprof":                       true,
		"golang.org/x/text":                             true,
	}

	var violations []string
	for _, modDir := range modDirs {
		modPath := filepath.Join(root, modDir, "go.mod")
		parsed, err := parseGoModFile(modPath)
		if err != nil {
			violations = append(violations, fmt.Sprintf("%s: parse error: %v", modDir, err))
			continue
		}
		for _, dep := range parsed.Requires {
			banned := false
			for _, prefix := range forbiddenGlobal {
				if dep == prefix || strings.HasPrefix(dep, prefix+"/") {
					violations = append(violations, fmt.Sprintf("%s (%s): forbidden dependency %q", modDir, parsed.Module, dep))
					banned = true
					break
				}
			}
			if banned {
				continue
			}

			switch parsed.Module {
			case "github.com/eslizn/society":
				if dep != "github.com/eslizn/society/core" && dep != "github.com/eslizn/society/sdk" {
					violations = append(violations, fmt.Sprintf("%s: root facade forbids dependency %q", modDir, dep))
				}
			case "github.com/eslizn/society/core":
				violations = append(violations, fmt.Sprintf("%s: core/ must have zero external dependencies, found %q", modDir, dep))
			case "github.com/eslizn/society/sdk":
				if dep != "github.com/eslizn/society/core" {
					violations = append(violations, fmt.Sprintf("%s: sdk/ forbids dependency %q", modDir, dep))
				}
			case "github.com/eslizn/society/testing/societytest":
				if dep != "github.com/eslizn/society/core" {
					violations = append(violations, fmt.Sprintf("%s: testing/societytest forbids dependency %q", modDir, dep))
				}
			case "github.com/eslizn/society/tools/dev":
				violations = append(violations, fmt.Sprintf("%s: tools/dev must have zero dependencies, found %q", modDir, dep))
			case "github.com/eslizn/society/provider":
				if !allowedProviderDeps[dep] {
					violations = append(violations, fmt.Sprintf("%s: %s forbids external dependency %q", modDir, parsed.Module, dep))
				}
			case "github.com/eslizn/society/provider/wechat_personal":
				switch dep {
				case "github.com/eslizn/society",
					"github.com/eslizn/society/sdk",
					"github.com/eslizn/society/provider",
					"github.com/eslizn/society/tools/dev",
					"github.com/dop251/goja":
					violations = append(violations, fmt.Sprintf("%s: isolated %s forbids dependency %q", modDir, parsed.Module, dep))
				}
			}
		}
	}

	if len(violations) > 0 {
		return doctorCheck{
			Name:    "module_dependencies",
			Status:  doctorFail,
			Message: fmt.Sprintf("found %d dependency violation(s) across %d go.mod files", len(violations), len(modDirs)),
			Details: map[string]any{"modules_scanned": len(modDirs), "violations": violations},
		}
	}
	return doctorCheck{
		Name:    "module_dependencies",
		Status:  doctorPass,
		Message: fmt.Sprintf("audited %d go.mod files: zero forbidden dependencies; core/facade/sdk/tck/devtools boundaries intact", len(modDirs)),
		Details: map[string]any{"modules_scanned": len(modDirs)},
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
	return res, scanner.Err()
}

func checkZeroEnvAST(root string) doctorCheck {
	fset := token.NewFileSet()
	var scanned int
	var violations []string

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "node_modules" {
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
					violations = append(violations, fmt.Sprintf("%s:%d: forbidden %s call", rel, pos.Line, fun.Name))
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		return doctorCheck{
			Name:    "zero_env_ast",
			Status:  doctorFail,
			Message: fmt.Sprintf("walk failed: %v", err),
		}
	}
	if len(violations) > 0 {
		return doctorCheck{
			Name:    "zero_env_ast",
			Status:  doctorFail,
			Message: fmt.Sprintf("found %d forbidden env read(s) across %d files", len(violations), scanned),
			Details: map[string]any{"files_scanned": scanned, "violations": violations},
		}
	}
	return doctorCheck{
		Name:    "zero_env_ast",
		Status:  doctorPass,
		Message: fmt.Sprintf("AST-scanned %d non-test .go files: zero os.Getenv / os.LookupEnv calls", scanned),
		Details: map[string]any{"files_scanned": scanned},
	}
}

func checkNoUIOrAdminImports(root string) doctorCheck {
	forbiddenImports := []string{
		"github.com/eslizn/society/core/seam/ui",
		"github.com/eslizn/society/core/seam/script",
		"github.com/eslizn/society/core/seam/scheduler",
		"github.com/eslizn/society/plugin",
		"github.com/eslizn/society/gen/go",
	}

	fset := token.NewFileSet()
	var scanned int
	var violations []string

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		scanned++
		fileAST, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			rel, _ := filepath.Rel(root, path)
			violations = append(violations, fmt.Sprintf("%s: AST parse error: %v", rel, parseErr))
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		for _, imp := range fileAST.Imports {
			impPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			for _, prefix := range forbiddenImports {
				if impPath == prefix || strings.HasPrefix(impPath, prefix+"/") {
					violations = append(violations, fmt.Sprintf("%s: forbidden import %q", rel, impPath))
				}
			}
		}
		return nil
	})
	if err != nil {
		return doctorCheck{
			Name:    "no_ui_or_admin",
			Status:  doctorFail,
			Message: fmt.Sprintf("walk failed: %v", err),
		}
	}
	if len(violations) > 0 {
		return doctorCheck{
			Name:    "no_ui_or_admin",
			Status:  doctorFail,
			Message: fmt.Sprintf("found %d forbidden UI/admin/plugin import(s) across %d files", len(violations), scanned),
			Details: map[string]any{"files_scanned": scanned, "violations": violations},
		}
	}
	return doctorCheck{
		Name:    "no_ui_or_admin",
		Status:  doctorPass,
		Message: fmt.Sprintf("AST-scanned %d .go files: zero UI/admin/plugin/gen imports", scanned),
		Details: map[string]any{"files_scanned": scanned},
	}
}

func checkReleaseMetadata(root string) doctorCheck {
	var issues []string
	licensePath := filepath.Join(root, "LICENSE")
	info, err := os.Stat(licensePath)
	if err != nil {
		issues = append(issues, fmt.Sprintf("missing root LICENSE file: %v", err))
	} else if info.Size() == 0 {
		issues = append(issues, "root LICENSE file is empty")
	}

	modDirs, err := collectGoMods(root)
	if err != nil {
		issues = append(issues, fmt.Sprintf("failed to scan go.mod files: %v", err))
	} else {
		for _, modDir := range modDirs {
			entries, scanErr := scanInternalRequireVersions(filepath.Join(root, modDir, "go.mod"))
			if scanErr != nil {
				issues = append(issues, fmt.Sprintf("%s: failed to scan requires: %v", modDir, scanErr))
				continue
			}
			for _, entry := range entries {
				if strings.HasSuffix(entry, "@v0.0.0") {
					issues = append(issues, fmt.Sprintf("%s: placeholder internal require %s", modDir, entry))
				}
			}
		}
	}

	if len(issues) > 0 {
		return doctorCheck{
			Name:    "release_metadata",
			Status:  doctorFail,
			Message: fmt.Sprintf("found %d release metadata issue(s)", len(issues)),
			Details: map[string]any{"issues": issues},
		}
	}
	return doctorCheck{
		Name:    "release_metadata",
		Status:  doctorPass,
		Message: fmt.Sprintf("LICENSE present and zero v0.0.0 internal requires across %d go.mod files", len(modDirs)),
		Details: map[string]any{"modules_scanned": len(modDirs)},
	}
}
