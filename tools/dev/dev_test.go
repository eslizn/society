package main

import (
	"path/filepath"
	"slices"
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
