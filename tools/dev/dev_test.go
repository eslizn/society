package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseGoWorkRealWorkspace(t *testing.T) {
	mods, err := parseGoWork(filepath.Join("..", "..", "go.work"))
	if err != nil {
		t.Fatalf("parseGoWork: %v", err)
	}
	want := []string{
		".",
		"./core",
		"./provider/dianping_personal",
		"./provider/douyin_open",
		"./provider/douyin_personal",
		"./provider/mock",
		"./provider/telegram",
		"./provider/tiktok",
		"./provider/wechat_oa",
		"./provider/wechat_personal",
		"./provider/x",
		"./provider/x_guest",
		"./provider/x_personal",
		"./provider/xiaohongshu_personal",
		"./provider/xueqiu_personal",
		"./sdk",
		"./testing/societytest",
		"./tools/dev",
	}
	if !slices.Equal(mods, want) {
		t.Fatalf("go.work modules = %v, want %v", mods, want)
	}
}

func TestNormalizeModPath(t *testing.T) {
	cases := map[string]string{
		"":              ".",
		".":             ".",
		"./":            ".",
		"core":          "./core",
		"./core":        "./core",
		`provider\mock`: "./provider/mock",
	}
	for in, want := range cases {
		if got := normalizeModPath(in); got != want {
			t.Errorf("normalizeModPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRunDoctorRealWorkspace(t *testing.T) {
	root := filepath.Join("..", "..")
	rep := runDoctor(root)
	if !rep.OK {
		t.Fatalf("expected runDoctor OK=true on workspace, got: %+v", rep)
	}
}

func TestValidateReleaseVersion(t *testing.T) {
	for _, ok := range []string{"v0.1.0", "v1.0.0", "v0.1.0-rc.1", "v1.2.3+build.1"} {
		if err := validateReleaseVersion(ok); err != nil {
			t.Errorf("validateReleaseVersion(%q) unexpected error: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "0.1.0", "v0.0.0", "v2.0.0", "v0.1", "v1.0.0-"} {
		if err := validateReleaseVersion(bad); err == nil {
			t.Errorf("validateReleaseVersion(%q) expected error, got nil", bad)
		}
	}
}

func TestOrderedReleaseTags(t *testing.T) {
	mods, err := parseGoWork(filepath.Join("..", "..", "go.work"))
	if err != nil {
		t.Fatalf("parseGoWork: %v", err)
	}
	tags := orderedReleaseTags(mods, "v0.1.0")
	if len(tags) != 18 {
		t.Fatalf("got %d tags, want 18: %v", len(tags), tags)
	}
	if tags[0] != "core/v0.1.0" {
		t.Fatalf("first tag = %q, want core/v0.1.0", tags[0])
	}
	if tags[len(tags)-1] != "v0.1.0" {
		t.Fatalf("last tag = %q, want v0.1.0", tags[len(tags)-1])
	}
}

func TestRewriteInternalRequires(t *testing.T) {
	in := `module github.com/eslizn/society/provider/mock

go 1.27

require github.com/eslizn/society/core v0.0.0 // core dep

require (
	github.com/eslizn/society/testing/societytest v0.0.0
	example.com/external v1.2.3
)

replace (
	github.com/eslizn/society/core => ../../core
)
`
	got, n := rewriteInternalRequires(in, "v0.1.0")
	if n != 2 {
		t.Fatalf("changed = %d, want 2\n%s", n, got)
	}
	if !strings.Contains(got, "github.com/eslizn/society/core v0.1.0 // core dep") {
		t.Fatalf("single-line require not rewritten:\n%s", got)
	}
	if !strings.Contains(got, "github.com/eslizn/society/testing/societytest v0.1.0") {
		t.Fatalf("block require not rewritten:\n%s", got)
	}
	if !strings.Contains(got, "example.com/external v1.2.3") {
		t.Fatalf("external require should remain untouched:\n%s", got)
	}
	if !strings.Contains(got, "github.com/eslizn/society/core => ../../core") {
		t.Fatalf("replace block should remain untouched:\n%s", got)
	}
}

func TestPublishedConsumerOmitsReplacements(t *testing.T) {
	req := []string{"github.com/eslizn/society/core v0.1.0"}
	repl := []string{"github.com/eslizn/society/core => /local/core"}
	published := consumerModule(req, repl, true)
	if strings.Contains(published, "replace") || strings.Contains(published, "/local/") || !strings.Contains(published, req[0]) {
		t.Fatal(published)
	}
	if !strings.Contains(consumerModule(req, repl, false), repl[0]) {
		t.Fatal("local smoke lost replacements")
	}
}
