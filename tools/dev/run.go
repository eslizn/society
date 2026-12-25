package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type fileSig struct {
	size int64
	mod  int64
}

func splitExtraArgs(args []string) (flagArgs, extra []string) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

func cmdServe(ctx context.Context, args []string) error {
	flagArgs, extra := splitExtraArgs(args)
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	listen := fs.String("listen", "", "listen address")
	storage := fs.String("storage", "", "storage driver (memory | cbs)")
	dsn := fs.String("dsn", "", "CBS DSN")
	cfgFile := fs.String("config", "", "YAML config path")
	secretKey := fs.String("secret-key-file", "", "SecretBox master key file")
	enableMCP := fs.Bool("enable-mcp", false, "enable /mcp endpoint")
	enableWS := fs.Bool("enable-bridge-ws", false, "enable RFC 008 WebSocket bridge listener")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	cmdArgs := []string{"run", "./cmd/society", "serve"}
	cmdArgs = appendServeFlags(cmdArgs, *listen, *storage, *dsn, *cfgFile, *secretKey, *enableMCP, *enableWS)
	cmdArgs = append(cmdArgs, fs.Args()...)
	cmdArgs = append(cmdArgs, extra...)
	return runCmd(ctx, root, nil, "go", cmdArgs...)
}

func appendServeFlags(dst []string, listen, storage, dsn, cfgFile, secretKey string, enableMCP, enableWS bool) []string {
	if s := strings.TrimSpace(listen); s != "" {
		dst = append(dst, "--listen", s)
	}
	if s := strings.TrimSpace(storage); s != "" {
		dst = append(dst, "--storage", s)
	}
	if s := strings.TrimSpace(dsn); s != "" {
		dst = append(dst, "--dsn", s)
	}
	if s := strings.TrimSpace(cfgFile); s != "" {
		dst = append(dst, "--config", s)
	}
	if s := strings.TrimSpace(secretKey); s != "" {
		dst = append(dst, "--secret-key-file", s)
	}
	if enableMCP {
		dst = append(dst, "--enable-mcp")
	}
	if enableWS {
		dst = append(dst, "--enable-bridge-ws")
	}
	return dst
}

func cmdDev(ctx context.Context, args []string) error {
	flagArgs, extra := splitExtraArgs(args)
	fs := flag.NewFlagSet("dev", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:8080", "listen address")
	storage := fs.String("storage", "memory", "storage driver (memory | cbs)")
	dsn := fs.String("dsn", "", "CBS DSN")
	cfgFile := fs.String("config", "", "YAML config path")
	secretKey := fs.String("secret-key-file", "", "SecretBox master key file")
	enableMCP := fs.Bool("enable-mcp", false, "enable /mcp endpoint")
	enableWS := fs.Bool("enable-bridge-ws", false, "enable RFC 008 WebSocket bridge listener")
	interval := fs.Duration("interval", 600*time.Millisecond, "file watch polling interval")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	binPath := filepath.Join(os.TempDir(), exeName("society-dev", runtime.GOOS))
	defer func() { _ = os.Remove(binPath) }()

	serveArgs := []string{"serve"}
	serveArgs = appendServeFlags(serveArgs, *listen, *storage, *dsn, *cfgFile, *secretKey, *enableMCP, *enableWS)
	serveArgs = append(serveArgs, fs.Args()...)
	serveArgs = append(serveArgs, extra...)

	buildEnv := withEnv(os.Environ(), map[string]string{"CGO_ENABLED": "0"})
	startProc := func() (*exec.Cmd, error) {
		fmt.Printf("dev: building %s...\n", binPath)
		if err := runCmd(ctx, root, buildEnv, "go", "build", "-o", binPath, "./cmd/society"); err != nil {
			return nil, err
		}
		fmt.Printf("dev: starting %s %s\n", binPath, strings.Join(serveArgs, " "))
		cmd := exec.Command(binPath, serveArgs...)
		cmd.Dir = root
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Stdin = os.Stdin
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd, nil
	}

	stopProc := func(cmd *exec.Cmd) {
		if cmd == nil || cmd.Process == nil {
			return
		}
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		if runtime.GOOS == "windows" {
			_ = cmd.Process.Kill()
		} else {
			_ = cmd.Process.Signal(os.Interrupt)
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}

	prev, _ := scanWorkspaceFiles(root)
	proc, err := startProc()
	if err != nil {
		fmt.Fprintf(os.Stderr, "dev: initial build failed: %v (waiting for changes)\n", err)
	}
	defer stopProc(proc)

	ticker := time.NewTicker(*interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			cur, scanErr := scanWorkspaceFiles(root)
			if scanErr != nil {
				continue
			}
			if !sigsChanged(prev, cur) {
				continue
			}
			prev = cur
			fmt.Println("dev: change detected, reloading...")
			stopProc(proc)
			proc = nil
			nextProc, startErr := startProc()
			if startErr != nil {
				fmt.Fprintf(os.Stderr, "dev: rebuild failed: %v (waiting for next change)\n", startErr)
				continue
			}
			proc = nextProc
		}
	}
}

func scanWorkspaceFiles(root string) (map[string]fileSig, error) {
	out := make(map[string]fileSig)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "node_modules" || name == ".society" || name == "bin" || name == "dist" {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		out[filepath.ToSlash(rel)] = fileSig{size: info.Size(), mod: info.ModTime().UnixNano()}
		return nil
	})
	return out, err
}

func sigsChanged(a, b map[string]fileSig) bool {
	if len(a) != len(b) {
		return true
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || va != vb {
			return true
		}
	}
	return false
}

func cmdSocietyPassthrough(ctx context.Context, subcmd string, args []string) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	cmdArgs := append([]string{"run", "./cmd/society", subcmd}, args...)
	return runCmd(ctx, root, nil, "go", cmdArgs...)
}

func cmdDemo(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	mode := fs.String("mode", "local", "demo mode (local | connect)")
	endpoint := fs.String("endpoint", "", "server endpoint for connect mode")
	apiKey := fs.String("api-key", "", "optional API key for connect mode")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	cmdArgs := []string{"run", "./examples/sdk-demo/main.go", "--mode", *mode}
	if s := strings.TrimSpace(*endpoint); s != "" {
		cmdArgs = append(cmdArgs, "--endpoint", s)
	}
	if s := strings.TrimSpace(*apiKey); s != "" {
		cmdArgs = append(cmdArgs, "--api-key", s)
	}
	return runCmd(ctx, root, nil, "go", cmdArgs...)
}
