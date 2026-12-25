package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func cmdGen(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("gen", flag.ContinueOnError)
	check := fs.Bool("check", false, "validate contracts and verify generated artifacts are up to date")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}

	env := os.Environ()
	if goPathRaw, gpErr := cmdOutput(ctx, root, env, "go", "env", "GOPATH"); gpErr == nil {
		if gp := strings.TrimSpace(goPathRaw); gp != "" {
			env = prependPath(env, filepath.Join(gp, "bin"))
		}
	}

	var toolPaths = make(map[string]string, 3)
	for _, tool := range []string{"protoc", "protoc-gen-go", "argos"} {
		p, ok := lookPathInEnv(tool, env)
		if !ok {
			return fmt.Errorf("required codegen tool %q not found on PATH or GOPATH/bin (install protoc, protoc-gen-go, and argos CLI)", tool)
		}
		toolPaths[tool] = p
	}

	protoRoot := filepath.Join(root, "api", "proto")
	protoDir := filepath.Join(protoRoot, "society", "v1")
	genModDir := filepath.Join(root, "gen", "go")
	outDir := filepath.Join(genModDir, "society", "v1")

	protoFiles, err := collectProtoFiles(protoDir)
	if err != nil {
		return err
	}
	if len(protoFiles) == 0 {
		return fmt.Errorf("no .proto files found in %s", protoDir)
	}

	if *check {
		tmpDir, err := os.MkdirTemp("", "society-gen-check-*")
		if err != nil {
			return fmt.Errorf("create temp dir: %w", err)
		}
		defer func() { _ = os.RemoveAll(tmpDir) }()

		tmpOut := filepath.Join(tmpDir, "society", "v1")
		if err := os.MkdirAll(tmpOut, 0o755); err != nil {
			return err
		}

		protocArgs := []string{
			"-I", protoRoot,
			"--go_out=" + tmpDir,
			"--go_opt=module=github.com/eslizn/society/gen/go",
		}
		protocArgs = append(protocArgs, protoFiles...)
		if err := runCmd(ctx, root, env, toolPaths["protoc"], protocArgs...); err != nil {
			return fmt.Errorf("protoc check failed: %w", err)
		}

		expected := make(map[string]bool, len(protoFiles))
		for _, pf := range protoFiles {
			base := strings.TrimSuffix(filepath.Base(pf), ".proto")
			pb := base + ".pb.go"
			expected[pb] = true
			gotBytes, err := os.ReadFile(filepath.Join(tmpOut, pb))
			if err != nil {
				return fmt.Errorf("missing generated temp artifact %s: %w", pb, err)
			}
			wantBytes, err := os.ReadFile(filepath.Join(outDir, pb))
			if err != nil {
				return fmt.Errorf("missing generated file %s (run 'make gen'): %w", filepath.Join(outDir, pb), err)
			}
			if !bytes.Equal(gotBytes, wantBytes) {
				return fmt.Errorf("generated file %s is out of date (run 'make gen')", filepath.Join(outDir, pb))
			}
		}

		entries, err := os.ReadDir(outDir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".pb.go") && !expected[e.Name()] {
				return fmt.Errorf("stale generated file %s (remove or run 'make gen')", filepath.Join(outDir, e.Name()))
			}
		}

		for _, pf := range protoFiles {
			base := strings.TrimSuffix(filepath.Base(pf), ".proto")
			if err := runCmd(ctx, root, env, toolPaths["argos"], "validate", "-I", protoRoot, "--input", pf); err != nil {
				return fmt.Errorf("argos validate %s: %w", base, err)
			}
			if err := runCmd(ctx, root, env, toolPaths["argos"], "gen",
				"-I", protoRoot,
				"--input", pf,
				"--out", outDir,
				"--pkg", "societyv1",
				"--base", base,
				"--external-types",
				"--check",
			); err != nil {
				return fmt.Errorf("argos gen --check %s: %w", base, err)
			}
		}
		fmt.Printf("OK: all %d proto contracts validated and generated artifacts are up to date.\n", len(protoFiles))
		return nil
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	protocArgs := []string{
		"-I", protoRoot,
		"--go_out=" + genModDir,
		"--go_opt=module=github.com/eslizn/society/gen/go",
	}
	protocArgs = append(protocArgs, protoFiles...)
	if err := runCmd(ctx, root, env, toolPaths["protoc"], protocArgs...); err != nil {
		return fmt.Errorf("protoc failed: %w", err)
	}
	for _, pf := range protoFiles {
		base := strings.TrimSuffix(filepath.Base(pf), ".proto")
		if err := runCmd(ctx, root, env, toolPaths["argos"], "validate", "-I", protoRoot, "--input", pf); err != nil {
			return fmt.Errorf("argos validate %s: %w", base, err)
		}
		if err := runCmd(ctx, root, env, toolPaths["argos"], "gen",
			"-I", protoRoot,
			"--input", pf,
			"--out", outDir,
			"--pkg", "societyv1",
			"--base", base,
			"--external-types",
		); err != nil {
			return fmt.Errorf("argos gen %s: %w", base, err)
		}
	}
	fmt.Printf("Generated Go protobuf and Argos stubs for %d contracts into %s.\n", len(protoFiles), outDir)
	return nil
}

// collectProtoFiles returns types.proto first, then all *_service.proto sorted lexicographically.
func collectProtoFiles(protoDir string) ([]string, error) {
	var files []string
	var services []string

	err := filepath.WalkDir(protoDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != protoDir {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if name == "types.proto" {
			files = append(files, path)
		} else if strings.HasSuffix(name, "_service.proto") {
			services = append(services, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(services)
	return append(files, services...), nil
}
