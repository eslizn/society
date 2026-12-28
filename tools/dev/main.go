// Command dev is the zero-dependency cross-platform toolchain backing
// Society v2's Makefile on Windows, macOS, and Linux.
//
// It intentionally reads zero environment variables via os.Getenv/os.LookupEnv.
package main

import (
	"bufio"
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := dispatch(ctx, os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "dev: %v\n", err)
		os.Exit(1)
	}
}

func dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		printHelp(os.Stdout)
		return nil
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "help", "-h", "--help":
		printHelp(os.Stdout)
		return nil
	case "env":
		return cmdEnv(ctx)
	case "fmt":
		return cmdFmt(ctx, rest)
	case "tidy":
		return cmdTidy(ctx, rest)
	case "vet":
		return cmdVet(ctx, rest)
	case "test":
		return cmdTest(ctx, rest)
	case "doctor":
		return cmdDoctor(rest)
	case "demo":
		return cmdDemo(ctx)
	case "smoke-published":
		return smokeConsumer(ctx, true)
	case "smoke-consumer":
		return cmdSmokeConsumer(ctx)
	case "release-prepare":
		return cmdReleasePrepare(rest)
	case "release-tags":
		return cmdReleaseTags(ctx, rest)
	case "check":
		return cmdCheck(ctx)
	case "clean":
		return cmdClean()
	default:
		return fmt.Errorf("unknown subcommand %q (run 'make help' for available targets)", sub)
	}
}

func printHelp(w io.Writer) {
	_, _ = fmt.Fprint(w, `Society v2 Pure Go SDK Toolchain (Windows / macOS / Linux)

Usage:
  make <target> [VAR=value ...]

Targets:
  env             Print OS/arch, Go version, GOPATH, and workspace modules
  fmt             Format Go files with gofmt -s -w
  fmt-check       Verify Go files are cleanly formatted
  tidy            Run go mod tidy across workspace modules (or MOD=./core)
  vet             Run go vet across workspace modules (or MOD=./core)
  test            Run go test -count=1 across workspace modules (MOD, RUN, COVER, VERBOSE)
  test-race       Run go test -race -count=1 across workspace modules (MOD, RUN, COVER, VERBOSE)
  doctor          Audit module boundaries, zero-env AST rule, UI imports, and release metadata
  demo            Run examples/sdk-demo/main.go
  smoke-published Verify published modules in a clean cache without local replacements
  smoke-consumer  Build & run an external standalone consumer with GOWORK=off
  release-prepare Align internal github.com/eslizn/society require versions (VERSION=v0.1.0)
  release-tags    Preview or create/push dependency-ordered module tags (VERSION, APPLY, PUSH, REMOTE)
  check           Run full pipeline: fmt-check -> vet -> test-race -> doctor -> demo -> smoke-consumer
  clean           Remove coverage artifacts
  help            Show this help message

Examples:
  make test MOD=./core/engine RUN=Synctest
  make vet MOD=.
  make doctor ARGS="--json"
  make release-prepare VERSION=v0.1.0
  make release-tags VERSION=v0.1.0
`)
}

func cmdEnv(ctx context.Context) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	mods, err := parseGoWork(filepath.Join(root, "go.work"))
	if err != nil {
		return err
	}
	goVer, _ := cmdOutput(ctx, root, nil, "go", "version")
	goPath, _ := cmdOutput(ctx, root, nil, "go", "env", "GOPATH")
	fmt.Printf("Repo Root : %s\n", root)
	fmt.Printf("OS / Arch : %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Printf("Go        : %s\n", strings.TrimSpace(goVer))
	fmt.Printf("GOPATH    : %s\n", strings.TrimSpace(goPath))
	fmt.Printf("Modules   : %d (%s)\n", len(mods), strings.Join(mods, ", "))
	return nil
}

func cmdFmt(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("fmt", flag.ContinueOnError)
	check := fs.Bool("check", false, "verify formatting without modifying files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	files, err := collectFormatFiles(root)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	if *check {
		gofmtArgs := append([]string{"-s", "-l"}, files...)
		out, err := cmdOutput(ctx, root, nil, "gofmt", gofmtArgs...)
		if err != nil {
			return fmt.Errorf("gofmt -s -l: %w", err)
		}
		if trimmed := strings.TrimSpace(out); trimmed != "" {
			return fmt.Errorf("unformatted Go files (run 'make fmt'):\n%s", trimmed)
		}
		fmt.Printf("fmt-check: %d Go files cleanly formatted\n", len(files))
		return nil
	}
	gofmtArgs := append([]string{"-s", "-w"}, files...)
	if err := runCmd(ctx, root, nil, "gofmt", gofmtArgs...); err != nil {
		return fmt.Errorf("gofmt -s -w: %w", err)
	}
	fmt.Printf("fmt: formatted %d Go files\n", len(files))
	return nil
}

func collectFormatFiles(root string) ([]string, error) {
	var files []string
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
		if strings.HasSuffix(d.Name(), ".go") {
			rel, _ := filepath.Rel(root, path)
			files = append(files, rel)
		}
		return nil
	})
	slices.Sort(files)
	return files, err
}

func cmdTidy(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("tidy", flag.ContinueOnError)
	mod := fs.String("module", "", "optional single module path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	mods, err := selectModules(root, *mod)
	if err != nil {
		return err
	}
	for _, m := range mods {
		fmt.Printf("=== go mod tidy %s ===\n", m)
		if err := runCmd(ctx, root, nil, "go", "-C", m, "mod", "tidy"); err != nil {
			return fmt.Errorf("go mod tidy %s: %w", m, err)
		}
	}
	return nil
}

func cmdDemo(ctx context.Context) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	return runCmd(ctx, root, nil, "go", "run", "./examples/sdk-demo/main.go")
}

func cmdClean() error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	for _, rel := range []string{"coverage.out", "coverage.txt", "coverage.html"} {
		p := filepath.Join(root, rel)
		if err := os.RemoveAll(p); err != nil {
			return fmt.Errorf("remove %s: %w", p, err)
		}
	}
	fmt.Println("clean: removed coverage artifacts")
	return nil
}

// -----------------------------------------------------------------------------
// Shared cross-platform helpers (zero os.Getenv / os.LookupEnv usage)
// -----------------------------------------------------------------------------

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not locate go.work in current or parent directories")
		}
		dir = parent
	}
}

func parseGoWork(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var mods []string
	inUse := false
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if inUse {
			if line == ")" {
				inUse = false
				continue
			}
			fields := strings.Fields(line)
			if len(fields) > 0 {
				mods = append(mods, normalizeModPath(fields[0]))
			}
			continue
		}
		if line == "use (" || strings.HasPrefix(line, "use(") {
			inUse = true
			continue
		}
		if strings.HasPrefix(line, "use ") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[1] != "(" {
				mods = append(mods, normalizeModPath(fields[1]))
			} else if len(fields) >= 2 && fields[1] == "(" {
				inUse = true
			}
		}
	}
	return mods, scanner.Err()
}

func normalizeModPath(raw string) string {
	s := strings.Trim(raw, `"`)
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, `\`, `/`)
	if s == "" || s == "." || s == "./" {
		return "."
	}
	s = strings.TrimPrefix(s, "./")
	return "./" + s
}

func selectModules(root, filter string) ([]string, error) {
	mods, err := parseGoWork(filepath.Join(root, "go.work"))
	if err != nil {
		return nil, err
	}
	filter = strings.TrimSpace(filter)
	if filter == "" {
		return mods, nil
	}
	want := normalizeModPath(filter)
	for _, m := range mods {
		if m == want {
			return []string{m}, nil
		}
	}
	return nil, fmt.Errorf("module %q not found in go.work (available: %s)", filter, strings.Join(mods, ", "))
}

func runCmd(ctx context.Context, dir string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

func cmdOutput(ctx context.Context, dir string, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	return out.String(), err
}
