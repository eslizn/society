package main

import (
	"context"
	"flag"
	"fmt"
	"os"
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

func cmdCheck(ctx context.Context) error {
	steps := []struct {
		name string
		fn   func() error
	}{
		{"fmt --check", func() error { return cmdFmt(ctx, []string{"--check"}) }},
		{"vet", func() error { return cmdVet(ctx, nil) }},
		{"test --race", func() error { return cmdTest(ctx, []string{"--race"}) }},
		{"doctor", func() error { return cmdDoctor([]string{"--json"}) }},
		{"demo", func() error { return cmdDemo(ctx) }},
		{"smoke-consumer", func() error { return cmdSmokeConsumer(ctx) }},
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
