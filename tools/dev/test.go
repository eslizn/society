package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func cmdVet(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("vet", flag.ContinueOnError)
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
		fmt.Printf("=== go vet %s ===\n", m)
		if err := runCmd(ctx, root, nil, "go", "-C", m, "vet", "./..."); err != nil {
			return fmt.Errorf("go vet %s: %w", m, err)
		}
	}
	return nil
}

func cmdTest(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	race := fs.Bool("race", false, "enable Go race detector (-race)")
	mod := fs.String("module", "", "optional single module path")
	runPat := fs.String("run", "", "test name regex (-run)")
	cover := fs.Bool("cover", false, "enable coverage output (-cover)")
	verbose := fs.Bool("verbose", false, "verbose test output (-v)")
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
		tArgs := []string{"-C", m, "test", "-count=1"}
		if *race {
			tArgs = append(tArgs, "-race")
		}
		if *verbose {
			tArgs = append(tArgs, "-v")
		}
		if *cover {
			tArgs = append(tArgs, "-cover")
		}
		if s := strings.TrimSpace(*runPat); s != "" {
			tArgs = append(tArgs, "-run", s)
		}
		tArgs = append(tArgs, "./...")
		fmt.Printf("=== go %s ===\n", strings.Join(tArgs, " "))
		if err := runCmd(ctx, root, nil, "go", tArgs...); err != nil {
			if *race && runtime.GOOS == "windows" {
				fmt.Fprintln(os.Stderr, "hint: -race on Windows requires CGO_ENABLED=1 and a MinGW/gcc compiler; run 'make test' instead if no C compiler is installed")
			}
			return fmt.Errorf("go test %s: %w", m, err)
		}
	}
	return nil
}

func cmdTestBridges(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("test-bridges", flag.ContinueOnError)
	bin := fs.String("bin", "", "existing society binary path (builds one if empty)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	binPath := strings.TrimSpace(*bin)
	if binPath == "" {
		tmpDir, err := os.MkdirTemp("", "society-bridge-e2e-*")
		if err != nil {
			return fmt.Errorf("create temp dir for bridge E2E binary: %w", err)
		}
		defer func() { _ = os.RemoveAll(tmpDir) }()
		binPath = filepath.Join(tmpDir, exeName("society", runtime.GOOS))
		if err := cmdBuild(ctx, []string{"--out", binPath}); err != nil {
			return err
		}
	} else if !filepath.IsAbs(binPath) {
		binPath = filepath.Join(root, binPath)
	}

	pyCmd, pyArgs := detectPython3(ctx, os.Environ())
	if pyCmd == "" {
		return errors.New("python3 not found on PATH (tried python3, python, py -3)")
	}
	nodePath, ok := lookPathInEnv("node", os.Environ())
	if !ok {
		return errors.New("node not found on PATH (Node.js 22+ required)")
	}

	fmt.Printf("=== Python bridge E2E (%s) ===\n", pyCmd)
	allPyArgs := append(append([]string{}, pyArgs...), "-B", filepath.Join("bridges", "python", "test_bridge_e2e.py"), binPath)
	if err := runCmd(ctx, root, nil, pyCmd, allPyArgs...); err != nil {
		return fmt.Errorf("python bridge E2E failed: %w", err)
	}

	fmt.Printf("=== TypeScript/Node bridge E2E (%s) ===\n", nodePath)
	if err := runCmd(ctx, root, nil, nodePath, filepath.Join("bridges", "typescript", "test_bridge_e2e.mjs"), binPath); err != nil {
		return fmt.Errorf("typescript bridge E2E failed: %w", err)
	}
	return nil
}

func detectPython3(ctx context.Context, env []string) (string, []string) {
	if p, ok := lookPathInEnv("python3", env); ok && isPython3(ctx, p) {
		return p, nil
	}
	if p, ok := lookPathInEnv("python", env); ok && isPython3(ctx, p) {
		return p, nil
	}
	if p, ok := lookPathInEnv("py", env); ok && isPython3(ctx, p, "-3") {
		return p, []string{"-3"}
	}
	return "", nil
}

func isPython3(ctx context.Context, exe string, prefix ...string) bool {
	args := append(prefix, "-c", "import sys; sys.exit(0 if sys.version_info[0]==3 else 1)")
	cmd := exec.CommandContext(ctx, exe, args...)
	return cmd.Run() == nil
}

func cmdCheck(ctx context.Context, _ []string) error {
	steps := []struct {
		name string
		fn   func() error
	}{
		{"fmt --check", func() error { return cmdFmt(ctx, []string{"--check"}) }},
		{"vet", func() error { return cmdVet(ctx, nil) }},
		{"test --race", func() error { return cmdTest(ctx, []string{"--race"}) }},
		{"doctor", func() error { return cmdDoctor(ctx, nil) }},
		{"test-bridges", func() error { return cmdTestBridges(ctx, nil) }},
	}
	for _, s := range steps {
		fmt.Printf("\n>>> check step: %s\n", s.name)
		if err := s.fn(); err != nil {
			return fmt.Errorf("check step %q failed: %w", s.name, err)
		}
	}
	fmt.Println("\ncheck: all verification steps passed")
	return nil
}
