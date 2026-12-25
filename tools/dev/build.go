package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const defaultPlatforms = "linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64,windows/arm64"

type targetPlatform struct {
	GOOS   string
	GOARCH string
}

func parsePlatforms(raw string) ([]targetPlatform, error) {
	var out []targetPlatform
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		goos, goarch, ok := strings.Cut(item, "/")
		goos = strings.TrimSpace(goos)
		goarch = strings.TrimSpace(goarch)
		if !ok || goos == "" || goarch == "" {
			return nil, fmt.Errorf("invalid platform %q (expected os/arch)", item)
		}
		out = append(out, targetPlatform{GOOS: goos, GOARCH: goarch})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no valid platforms parsed from %q", raw)
	}
	return out, nil
}

func cmdBuild(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	out := fs.String("out", filepath.Join("bin", "society"), "output binary path")
	goos := fs.String("os", runtime.GOOS, "target GOOS")
	goarch := fs.String("arch", runtime.GOARCH, "target GOARCH")
	cgo := fs.String("cgo", "0", "CGO_ENABLED value")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	target := exeName(strings.TrimSpace(*out), *goos)
	absOut := target
	if !filepath.IsAbs(absOut) {
		absOut = filepath.Join(root, target)
	}
	if err := os.MkdirAll(filepath.Dir(absOut), 0o755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}
	env := withEnv(os.Environ(), map[string]string{
		"CGO_ENABLED": *cgo,
		"GOOS":        *goos,
		"GOARCH":      *goarch,
	})
	fmt.Printf("build: %s/%s (CGO_ENABLED=%s) -> %s\n", *goos, *goarch, *cgo, target)
	return runCmd(ctx, root, env, "go", "build", "-trimpath", "-ldflags=-s -w", "-o", absOut, "./cmd/society")
}

func cmdBuildAll(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("build-all", flag.ContinueOnError)
	outDir := fs.String("out-dir", "dist", "output directory for release binaries")
	platformsRaw := fs.String("platforms", defaultPlatforms, "comma-separated os/arch targets")
	cgo := fs.String("cgo", "0", "CGO_ENABLED value")
	if err := fs.Parse(args); err != nil {
		return err
	}
	platforms, err := parsePlatforms(*platformsRaw)
	if err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	absDir := *outDir
	if !filepath.IsAbs(absDir) {
		absDir = filepath.Join(root, *outDir)
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return fmt.Errorf("create dist dir: %w", err)
	}

	var checksums strings.Builder
	for _, p := range platforms {
		name := exeName(fmt.Sprintf("society-%s-%s", p.GOOS, p.GOARCH), p.GOOS)
		outPath := filepath.Join(absDir, name)
		env := withEnv(os.Environ(), map[string]string{
			"CGO_ENABLED": *cgo,
			"GOOS":        p.GOOS,
			"GOARCH":      p.GOARCH,
		})
		fmt.Printf("=== build-all: %s/%s -> %s ===\n", p.GOOS, p.GOARCH, filepath.Join(*outDir, name))
		if err := runCmd(ctx, root, env, "go", "build", "-trimpath", "-ldflags=-s -w", "-o", outPath, "./cmd/society"); err != nil {
			return fmt.Errorf("build %s/%s: %w", p.GOOS, p.GOARCH, err)
		}
		sum, err := sha256File(outPath)
		if err != nil {
			return err
		}
		checksums.WriteString(fmt.Sprintf("%s  %s\n", sum, name))
	}

	csPath := filepath.Join(absDir, "checksums.txt")
	if err := os.WriteFile(csPath, []byte(checksums.String()), 0o644); err != nil {
		return fmt.Errorf("write checksums.txt: %w", err)
	}
	fmt.Printf("build-all: wrote %d binaries and %s\n", len(platforms), filepath.Join(*outDir, "checksums.txt"))
	return nil
}

func cmdInstall(ctx context.Context, _ []string) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	env := withEnv(os.Environ(), map[string]string{"CGO_ENABLED": "0"})
	return runCmd(ctx, root, env, "go", "install", "-trimpath", "-ldflags=-s -w", "./cmd/society")
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
