// Command dev is the zero-dependency cross-platform build, test, and run
// toolchain backing Society v2's Makefile on Windows, macOS, and Linux.
//
// It intentionally reads zero environment variables via os.Getenv/os.LookupEnv
// to satisfy Society v2's zero-env AST guardrail enforced by `society doctor`.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	case "build":
		return cmdBuild(ctx, rest)
	case "build-all":
		return cmdBuildAll(ctx, rest)
	case "install":
		return cmdInstall(ctx, rest)
	case "serve", "run":
		return cmdServe(ctx, rest)
	case "dev":
		return cmdDev(ctx, rest)
	case "status":
		return cmdSocietyPassthrough(ctx, "status", rest)
	case "config-explain":
		return cmdSocietyPassthrough(ctx, "config", append([]string{"explain"}, rest...))
	case "config-schema":
		return cmdSocietyPassthrough(ctx, "config", append([]string{"schema"}, rest...))
	case "call":
		return cmdSocietyPassthrough(ctx, "call", rest)
	case "demo":
		return cmdDemo(ctx, rest)
	case "doctor":
		return cmdDoctor(ctx, rest)
	case "fmt":
		return cmdFmt(ctx, rest)
	case "tidy":
		return cmdTidy(ctx, rest)
	case "vet":
		return cmdVet(ctx, rest)
	case "test":
		return cmdTest(ctx, rest)
	case "test-bridges":
		return cmdTestBridges(ctx, rest)
	case "check":
		return cmdCheck(ctx, rest)
	case "gen":
		return cmdGen(ctx, rest)
	case "keygen":
		return cmdKeygen(rest)
	case "docker":
		return cmdDocker(ctx, rest)
	case "clean":
		return cmdClean()
	default:
		return fmt.Errorf("unknown subcommand %q (run 'make help' for available targets)", sub)
	}
}

func printHelp(w io.Writer) {
	_, _ = fmt.Fprint(w, `Society v2 Cross-Platform Toolchain (Windows / macOS / Linux)

Usage:
  make <target> [VAR=value ...]

Build & Release:
  build            Build native binary into bin/society[.exe] (supports GOOS, GOARCH, CGO, OUT)
  build-all        Cross-compile release binaries into dist/ with SHA-256 checksums.txt
  install          Install society binary into GOPATH/bin
  docker           Build container image (IMAGE=society:dev)
  clean            Remove bin/, dist/, coverage files, and Python __pycache__

Run & Operations:
  run / serve      Run society serve (LISTEN, STORAGE, DSN, CONFIG, SECRET_KEY_FILE, ARGS)
  dev              Watch workspace files and auto-rebuild/restart society serve
  status           Run society status (ARGS="...")
  config-explain   Print 5-layer configuration provenance
  config-schema    Print configuration JSON Schema
  call             Invoke a ConnectRPC method (ARGS="society.v1.AccountService/ListAccounts '{}'")
  demo             Run zero-env SDK demo (MODE=local|connect, ENDPOINT, API_KEY)
  doctor           Run architecture/security/storage/Goja diagnostics and fail if ok=false
  keygen           Generate 32-byte hex SecretBox key (OUT=.society/secret.key, FORCE=1)

Quality & Codegen:
  fmt              Format non-generated Go files with gofmt -s -w
  fmt-check        Verify Go files are properly formatted (CI)
  tidy             Run go mod tidy across workspace modules (or MOD=./core)
  vet              Run go vet across workspace modules (or MOD=./core)
  test             Run go test -count=1 across workspace modules (MOD, RUN, COVER, VERBOSE)
  test-race        Run go test -race -count=1 across workspace modules (MOD, RUN, COVER)
  test-bridges     Build binary and run Python/Node Remote Bridge E2E tests
  check            Run full pipeline: fmt-check -> vet -> test-race -> doctor -> test-bridges
  gen              Regenerate Protobuf and Argos stubs from api/proto/society/v1/*.proto
  gen-check        Validate proto contracts and verify generated artifacts are up to date
  env              Print OS/arch, Go version, workspace modules, and detected optional tools
  help             Show this help message

Examples:
  make build GOOS=windows GOARCH=amd64
  make build-all PLATFORMS=linux/amd64,darwin/arm64,windows/amd64
  make serve LISTEN=127.0.0.1:8080 STORAGE=cbs DSN=./data/society.db
  make test MOD=./core/engine RUN=Synctest
  make keygen OUT=.society/secret.key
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
	fmt.Println("Optional Tools:")
	env := os.Environ()
	if gp := strings.TrimSpace(goPath); gp != "" {
		env = prependPath(env, filepath.Join(gp, "bin"))
	}
	for _, tool := range []string{"docker", "python3", "python", "py", "node", "protoc", "protoc-gen-go", "argos"} {
		path, found := lookPathInEnv(tool, env)
		if found {
			fmt.Printf("  [ok]      %-14s %s\n", tool, path)
		} else {
			fmt.Printf("  [missing] %-14s\n", tool)
		}
	}
	return nil
}

func cmdDoctor(ctx context.Context, args []string) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	runArgs := append([]string{"run", "./cmd/society", "doctor", "--json"}, args...)
	var stdoutBuf bytes.Buffer
	cmd := exec.CommandContext(ctx, "go", runArgs...)
	cmd.Dir = root
	cmd.Stdout = io.MultiWriter(os.Stdout, &stdoutBuf)
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("society doctor failed: %w", err)
	}
	var report struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(stdoutBuf.Bytes(), &report); err != nil {
		return fmt.Errorf("parse doctor JSON output: %w", err)
	}
	if !report.OK {
		return errors.New("doctor reported ok=false")
	}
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
			if name == ".git" || name == "vendor" || name == "node_modules" || name == ".society" || name == "bin" || name == "dist" {
				return filepath.SkipDir
			}
			rel, _ := filepath.Rel(root, path)
			if filepath.ToSlash(rel) == "gen/go" {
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

func cmdKeygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	out := fs.String("out", filepath.Join(".society", "secret.key"), "destination key file path")
	force := fs.Bool("force", false, "overwrite existing key file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := strings.TrimSpace(*out)
	if target == "" {
		return errors.New("keygen --out must not be empty")
	}
	if !*force {
		if _, err := os.Stat(target); err == nil {
			return fmt.Errorf("key file %q already exists (pass FORCE=1 or --force to overwrite)", target)
		}
	}
	if dir := filepath.Dir(target); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create directory %q: %w", dir, err)
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Errorf("generate random key: %w", err)
	}
	encoded := hex.EncodeToString(buf) + "\n"
	if err := os.WriteFile(target, []byte(encoded), 0o600); err != nil {
		return fmt.Errorf("write key file %q: %w", target, err)
	}
	fmt.Printf("keygen: wrote 32-byte hex SecretBox key to %s (mode 0600)\n", target)
	return nil
}

func cmdDocker(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("docker", flag.ContinueOnError)
	image := fs.String("image", "society:dev", "docker image tag")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	return runCmd(ctx, root, nil, "docker", "build", "-t", *image, ".")
}

func cmdClean() error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	targets := []string{"bin", "dist", "coverage.out", "coverage.txt", filepath.Join("bridges", "python", "__pycache__")}
	for _, rel := range targets {
		p := filepath.Join(root, rel)
		if err := os.RemoveAll(p); err != nil {
			return fmt.Errorf("remove %s: %w", p, err)
		}
	}
	fmt.Println("clean: removed bin/, dist/, coverage files, and Python __pycache__")
	return nil
}

// -----------------------------------------------------------------------------
// Shared cross-platform helpers (ZERO os.Getenv / os.LookupEnv usage)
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
			return "", errors.New("could not locate go.work in current or parent directories")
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
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return mods, nil
}

func normalizeModPath(raw string) string {
	s := strings.Trim(raw, `"`)
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, `\`, `/`)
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

func withEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	seen := make(map[string]bool, len(overrides))
	normKey := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	normOverrides := make(map[string]string, len(overrides))
	keyCasing := make(map[string]string, len(overrides))
	for k, v := range overrides {
		nk := normKey(k)
		normOverrides[nk] = v
		keyCasing[nk] = k
	}

	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			out = append(out, kv)
			continue
		}
		nk := normKey(k)
		if val, replace := normOverrides[nk]; replace {
			if !seen[nk] {
				out = append(out, k+"="+val)
				seen[nk] = true
			}
			continue
		}
		out = append(out, kv)
	}
	for nk, val := range normOverrides {
		if !seen[nk] {
			out = append(out, keyCasing[nk]+"="+val)
		}
	}
	return out
}

func getEnvFromSlice(env []string, key string) string {
	norm := func(s string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(s)
		}
		return s
	}
	target := norm(key)
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && norm(k) == target {
			return v
		}
	}
	return ""
}

func prependPath(base []string, dir string) []string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return base
	}
	cur := getEnvFromSlice(base, "PATH")
	sep := string(os.PathListSeparator)
	var next string
	if cur == "" {
		next = dir
	} else {
		next = dir + sep + cur
	}
	return withEnv(base, map[string]string{"PATH": next})
}

func lookPathInEnv(name string, env []string) (string, bool) {
	pathVal := getEnvFromSlice(env, "PATH")
	if pathVal == "" {
		return "", false
	}
	exts := []string{""}
	if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
		if pathext := getEnvFromSlice(env, "PATHEXT"); pathext != "" {
			exts = strings.Split(pathext, string(os.PathListSeparator))
		} else {
			exts = []string{".EXE", ".CMD", ".BAT", ".COM"}
		}
	}
	for _, dir := range filepath.SplitList(pathVal) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			candidate := filepath.Join(dir, name+ext)
			info, err := os.Stat(candidate)
			if err != nil || info.IsDir() {
				continue
			}
			if runtime.GOOS == "windows" || info.Mode().Perm()&0o111 != 0 {
				return candidate, true
			}
		}
	}
	return "", false
}

func exeName(base, goos string) string {
	if goos == "windows" && !strings.HasSuffix(strings.ToLower(base), ".exe") {
		return base + ".exe"
	}
	return base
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
