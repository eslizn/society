package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseGoWorkRealWorkspace(t *testing.T) {
	mods, err := parseGoWork(filepath.Join("..", "..", "go.work"))
	if err != nil {
		t.Fatalf("parseGoWork: %v", err)
	}
	if len(mods) != 17 {
		t.Fatalf("expected 17 workspace modules, got %d: %v", len(mods), mods)
	}
	foundDev := false
	foundTikTok := false
	for _, m := range mods {
		if m == "./tools/dev" {
			foundDev = true
		}
		if m == "./provider/tiktok" {
			foundTikTok = true
		}
	}
	if !foundDev || !foundTikTok {
		t.Fatalf("expected ./tools/dev and ./provider/tiktok in go.work modules, got %v", mods)
	}
}

func TestWithEnvAndPrependPath(t *testing.T) {
	base := []string{"FOO=1", "PATH=/usr/bin"}
	updated := withEnv(base, map[string]string{"FOO": "2", "BAR": "baz"})
	if got := getEnvFromSlice(updated, "FOO"); got != "2" {
		t.Fatalf("expected FOO=2, got %q", got)
	}
	if got := getEnvFromSlice(updated, "BAR"); got != "baz" {
		t.Fatalf("expected BAR=baz, got %q", got)
	}
	if runtime.GOOS == "windows" {
		winUpdated := withEnv([]string{"Path=C:\\Windows"}, map[string]string{"PATH": "C:\\Go\\bin"})
		if got := getEnvFromSlice(winUpdated, "path"); got != "C:\\Go\\bin" {
			t.Fatalf("expected case-insensitive Path override, got %q", got)
		}
	}

	prepended := prependPath(base, "/custom/bin")
	wantPrefix := "/custom/bin" + string(os.PathListSeparator)
	if got := getEnvFromSlice(prepended, "PATH"); !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("expected PATH to start with %q, got %q", wantPrefix, got)
	}
}

func TestExeNameAndParsePlatforms(t *testing.T) {
	if got := exeName("bin/society", "windows"); got != "bin/society.exe" {
		t.Fatalf("expected .exe suffix on windows, got %q", got)
	}
	if got := exeName("bin/society.EXE", "windows"); got != "bin/society.EXE" {
		t.Fatalf("should not double-append .exe, got %q", got)
	}
	if got := exeName("bin/society", "linux"); got != "bin/society" {
		t.Fatalf("unexpected suffix on linux: %q", got)
	}

	plats, err := parsePlatforms("linux/amd64, darwin/arm64, windows/amd64")
	if err != nil {
		t.Fatalf("parsePlatforms: %v", err)
	}
	if len(plats) != 3 || plats[1].GOOS != "darwin" || plats[2].GOARCH != "amd64" {
		t.Fatalf("unexpected platforms: %+v", plats)
	}
	if _, err := parsePlatforms("invalid"); err == nil {
		t.Fatalf("expected error for malformed platform")
	}
}

func TestCmdKeygenAndOverwriteGuard(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "sub", "secret.key")

	if err := cmdKeygen([]string{"--out", keyPath}); err != nil {
		t.Fatalf("cmdKeygen: %v", err)
	}
	raw, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	hexKey := strings.TrimSpace(string(raw))
	if len(hexKey) != 64 {
		t.Fatalf("expected 64 hex chars (32 bytes), got len=%d (%q)", len(hexKey), hexKey)
	}

	// Second call without --force must fail.
	if err := cmdKeygen([]string{"--out", keyPath}); err == nil {
		t.Fatalf("expected keygen to refuse overwriting existing key without --force")
	}
	// With --force it must succeed and generate a new key.
	if err := cmdKeygen([]string{"--out", keyPath, "--force"}); err != nil {
		t.Fatalf("cmdKeygen --force: %v", err)
	}
	raw2, _ := os.ReadFile(keyPath)
	if strings.TrimSpace(string(raw2)) == hexKey {
		t.Fatalf("expected --force keygen to generate a fresh random key")
	}
}

func TestCollectProtoFilesOrder(t *testing.T) {
	protoDir := filepath.Join("..", "..", "api", "proto", "society", "v1")
	files, err := collectProtoFiles(protoDir)
	if err != nil {
		t.Fatalf("collectProtoFiles: %v", err)
	}
	if len(files) != 10 {
		t.Fatalf("expected 10 proto contracts, got %d: %v", len(files), files)
	}
	if filepath.Base(files[0]) != "types.proto" {
		t.Fatalf("expected types.proto first, got %s", filepath.Base(files[0]))
	}
}

func TestScanWorkspaceFilesDetectsChanges(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(f, []byte("package p\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	before, err := scanWorkspaceFiles(dir)
	if err != nil {
		t.Fatalf("scanWorkspaceFiles before: %v", err)
	}
	if sigsChanged(before, before) {
		t.Fatalf("identical snapshots should not report change")
	}

	if err := os.WriteFile(f, []byte("package p\nvar X = 1\n"), 0o644); err != nil {
		t.Fatalf("WriteFile update: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(f, future, future)

	after, err := scanWorkspaceFiles(dir)
	if err != nil {
		t.Fatalf("scanWorkspaceFiles after: %v", err)
	}
	if !sigsChanged(before, after) {
		t.Fatalf("expected file update to trigger sigsChanged=true")
	}
}
