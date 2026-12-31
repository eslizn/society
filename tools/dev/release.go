package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const rootModulePrefix = "github.com/eslizn/society"

func validateReleaseVersion(ver string) error {
	s := strings.TrimSpace(ver)
	if s == "" {
		return errors.New("version must not be empty (example: v0.1.0)")
	}
	if !strings.HasPrefix(s, "v") {
		return fmt.Errorf("version %q must start with 'v' (example: v0.1.0)", s)
	}
	body := s[1:]
	if idx := strings.IndexByte(body, '+'); idx >= 0 {
		body = body[:idx]
	}
	if idx := strings.IndexByte(body, '-'); idx >= 0 {
		if idx == len(body)-1 {
			return fmt.Errorf("version %q has empty pre-release suffix", s)
		}
		body = body[:idx]
	}
	parts := strings.Split(body, ".")
	if len(parts) != 3 {
		return fmt.Errorf("version %q must follow semver vMAJOR.MINOR.PATCH", s)
	}
	nums := make([]int, 3)
	for i, p := range parts {
		if p == "" {
			return fmt.Errorf("version %q contains empty numeric segment", s)
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return fmt.Errorf("version %q has invalid numeric segment %q", s, p)
		}
		nums[i] = n
	}
	if nums[0] == 0 && nums[1] == 0 && nums[2] == 0 {
		return fmt.Errorf("version %q is placeholder v0.0.0; pick a real release version such as v0.1.0", s)
	}
	if nums[0] >= 2 {
		return fmt.Errorf("version %q requires /v%d module path suffix per Go Semantic Import Versioning (root module is %s); use v0.x.y or v1.x.y unless migrating module paths", s, nums[0], rootModulePrefix)
	}
	return nil
}

func orderedReleaseTags(mods []string, version string) []string {
	var core, mid, providers, root []string
	for _, m := range mods {
		norm := normalizeModPath(m)
		switch {
		case norm == ".":
			root = append(root, version)
		case norm == "./core":
			core = append(core, "core/"+version)
		case norm == "./provider" || strings.HasPrefix(norm, "./provider/"):
			providers = append(providers, strings.TrimPrefix(norm, "./")+"/"+version)
		default:
			mid = append(mid, strings.TrimPrefix(norm, "./")+"/"+version)
		}
	}
	slices.Sort(mid)
	slices.Sort(providers)
	out := make([]string, 0, len(mods))
	out = append(out, core...)
	out = append(out, mid...)
	out = append(out, providers...)
	out = append(out, root...)
	return out
}

func isInternalModule(modPath string) bool {
	return modPath == rootModulePrefix || strings.HasPrefix(modPath, rootModulePrefix+"/")
}

// rewriteInternalRequires updates the version token on every require line
// targeting github.com/eslizn/society or its submodules, leaving replace blocks
// and comments untouched.
func rewriteInternalRequires(content, version string) (string, int) {
	lines := strings.Split(content, "\n")
	inRequire := false
	inReplace := false
	changed := 0

	for i, line := range lines {
		comment := ""
		code := line
		if idx := strings.Index(line, "//"); idx >= 0 {
			code = line[:idx]
			comment = line[idx:]
		}
		trimmed := strings.TrimSpace(code)
		if trimmed == "" {
			continue
		}
		if inReplace {
			if trimmed == ")" {
				inReplace = false
			}
			continue
		}
		if inRequire {
			if trimmed == ")" {
				inRequire = false
				continue
			}
			updated, ok := rewriteRequireEntry(code, version)
			if ok {
				lines[i] = updated + comment
				changed++
			}
			continue
		}
		switch {
		case trimmed == "replace (" || strings.HasPrefix(trimmed, "replace("):
			inReplace = true
		case trimmed == "require (" || strings.HasPrefix(trimmed, "require("):
			inRequire = true
		case strings.HasPrefix(trimmed, "require "):
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "require "))
			if rest == "(" {
				inRequire = true
				continue
			}
			prefixIdx := strings.Index(code, "require ")
			prefix := code[:prefixIdx+len("require ")]
			entry := code[prefixIdx+len("require "):]
			updated, ok := rewriteRequireEntry(entry, version)
			if ok {
				lines[i] = prefix + updated + comment
				changed++
			}
		}
	}
	return strings.Join(lines, "\n"), changed
}

func rewriteRequireEntry(entry, version string) (string, bool) {
	trimmed := strings.TrimSpace(entry)
	fields := strings.Fields(trimmed)
	if len(fields) < 2 {
		return entry, false
	}
	mod := strings.Trim(fields[0], `"`)
	if !isInternalModule(mod) || fields[1] == version {
		return entry, false
	}
	// Preserve leading indentation and inter-field spacing by replacing the first occurrence
	// of the old version token after the module path.
	modPos := strings.Index(entry, fields[0])
	if modPos < 0 {
		return entry, false
	}
	afterMod := modPos + len(fields[0])
	verOffset := strings.Index(entry[afterMod:], fields[1])
	if verOffset < 0 {
		return entry, false
	}
	start := afterMod + verOffset
	end := start + len(fields[1])
	return entry[:start] + version + entry[end:], true
}

func scanInternalRequireVersions(modPath string) ([]string, error) {
	f, err := os.Open(modPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var out []string
	inRequire := false
	inReplace := false
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if inReplace {
			if trimmed == ")" {
				inReplace = false
			}
			continue
		}
		if inRequire {
			if trimmed == ")" {
				inRequire = false
				continue
			}
			fields := strings.Fields(trimmed)
			if len(fields) >= 2 && isInternalModule(strings.Trim(fields[0], `"`)) {
				out = append(out, fmt.Sprintf("%s@%s", strings.Trim(fields[0], `"`), fields[1]))
			}
			continue
		}
		switch {
		case trimmed == "replace (" || strings.HasPrefix(trimmed, "replace("):
			inReplace = true
		case trimmed == "require (" || strings.HasPrefix(trimmed, "require("):
			inRequire = true
		case strings.HasPrefix(trimmed, "require "):
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "require "))
			if rest == "(" {
				inRequire = true
				continue
			}
			fields := strings.Fields(rest)
			if len(fields) >= 2 && isInternalModule(strings.Trim(fields[0], `"`)) {
				out = append(out, fmt.Sprintf("%s@%s", strings.Trim(fields[0], `"`), fields[1]))
			}
		}
	}
	return out, scanner.Err()
}

func detectRootInternalVersion(root string) string {
	entries, err := scanInternalRequireVersions(filepath.Join(root, "go.mod"))
	if err == nil && len(entries) > 0 {
		if _, ver, ok := strings.Cut(entries[0], "@"); ok && ver != "" {
			return ver
		}
	}
	return "v0.1.0"
}

func cmdReleasePrepare(args []string) error {
	fs := flag.NewFlagSet("release-prepare", flag.ContinueOnError)
	version := fs.String("version", "", "target release version (e.g. v0.1.0)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := validateReleaseVersion(*version); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	mods, err := parseGoWork(filepath.Join(root, "go.work"))
	if err != nil {
		return err
	}
	slices.Sort(mods)

	totalChanges := 0
	var updatedFiles []string
	for _, m := range mods {
		modFile := filepath.Join(root, m, "go.mod")
		raw, err := os.ReadFile(modFile)
		if err != nil {
			return fmt.Errorf("read %s: %w", modFile, err)
		}
		updated, count := rewriteInternalRequires(string(raw), *version)
		if count > 0 {
			if err := os.WriteFile(modFile, []byte(updated), 0o644); err != nil {
				return fmt.Errorf("write %s: %w", modFile, err)
			}
			rel, _ := filepath.Rel(root, modFile)
			updatedFiles = append(updatedFiles, fmt.Sprintf("%s (%d)", filepath.ToSlash(rel), count))
			totalChanges += count
		}
	}
	fmt.Printf("release-prepare: aligned internal requires to %s (%d entries across %d go.mod files)\n", *version, totalChanges, len(updatedFiles))
	for _, f := range updatedFiles {
		fmt.Printf("  - %s\n", f)
	}
	return nil
}

func cmdReleaseTags(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("release-tags", flag.ContinueOnError)
	version := fs.String("version", "", "target release version (e.g. v0.1.0)")
	apply := fs.Bool("apply", false, "create annotated git tags locally")
	push := fs.Bool("push", false, "push created tags to remote (requires --apply)")
	remote := fs.String("remote", "origin", "git remote name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := validateReleaseVersion(*version); err != nil {
		return err
	}
	if *push && !*apply {
		return errors.New("--push requires --apply")
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	mods, err := parseGoWork(filepath.Join(root, "go.work"))
	if err != nil {
		return err
	}

	var mismatches []string
	for _, m := range mods {
		entries, err := scanInternalRequireVersions(filepath.Join(root, m, "go.mod"))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry, "@"+*version) {
				mismatches = append(mismatches, fmt.Sprintf("%s: %s (want %s)", m, entry, *version))
			}
		}
	}
	if len(mismatches) > 0 {
		return fmt.Errorf("internal module require versions do not match %s (run 'make release-prepare VERSION=%s'):\n  %s", *version, *version, strings.Join(mismatches, "\n  "))
	}

	tags := orderedReleaseTags(mods, *version)
	if !*apply {
		fmt.Printf("release-tags (dry-run) for %s (%d tags in dependency order):\n", *version, len(tags))
		for _, t := range tags {
			fmt.Printf("  git tag -a %s -m \"Release %s\"\n", t, t)
		}
		fmt.Printf("\nPush command:\n  git push %s %s\n", *remote, strings.Join(tags, " "))
		return nil
	}

	status, err := cmdOutput(ctx, root, nil, "git", "status", "--porcelain")
	if err != nil {
		return fmt.Errorf("git status: %w", err)
	}
	if strings.TrimSpace(status) != "" {
		return errors.New("working tree is not clean; commit or stash changes before tagging")
	}

	for _, t := range tags {
		fmt.Printf("creating tag %s\n", t)
		if err := runCmd(ctx, root, nil, "git", "tag", "-a", t, "-m", "Release "+t); err != nil {
			return fmt.Errorf("git tag %s: %w", t, err)
		}
	}
	if *push {
		pushArgs := append([]string{"push", *remote}, tags...)
		if err := runCmd(ctx, root, nil, "git", pushArgs...); err != nil {
			return fmt.Errorf("git push %s: %w", *remote, err)
		}
	}
	return nil
}

func cmdSmokeConsumer(ctx context.Context) error { return smokeConsumer(ctx, false) }

func smokeConsumer(ctx context.Context, published bool) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	mods, err := parseGoWork(filepath.Join(root, "go.work"))
	if err != nil {
		return err
	}
	ver := detectRootInternalVersion(root)

	tmpDir, err := os.MkdirTemp("", "society-smoke-consumer-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	var requires []string
	var replaces []string
	for _, m := range mods {
		norm := normalizeModPath(m)
		if !published && (norm == "./tools/dev" || norm == "./testing/societytest") {
			if norm == "./testing/societytest" {
				replaces = append(replaces, fmt.Sprintf("\t%s => %s", rootModulePrefix+"/testing/societytest", filepath.ToSlash(filepath.Join(root, "testing", "societytest"))))
			}
			continue
		}
		modName := rootModulePrefix
		targetDir := root
		if norm != "." {
			rel := strings.TrimPrefix(norm, "./")
			modName = rootModulePrefix + "/" + rel
			targetDir = filepath.Join(root, filepath.FromSlash(rel))
		}
		requires = append(requires, fmt.Sprintf("\t%s %s", modName, ver))
		replaces = append(replaces, fmt.Sprintf("\t%s => %s", modName, filepath.ToSlash(targetDir)))
	}
	slices.Sort(requires)
	slices.Sort(replaces)

	goMod := consumerModule(requires, replaces, published)
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte(goMod), 0o644); err != nil {
		return fmt.Errorf("write smoke go.mod: %w", err)
	}

	mainGo := `package main

import (
	"context"
	"fmt"
	"os"

	"github.com/eslizn/society"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	dianpingpersonal "github.com/eslizn/society/provider/dianping_personal"
	doubanpersonal "github.com/eslizn/society/provider/douban_personal"
	douyinopen "github.com/eslizn/society/provider/douyin_open"
	douyinpersonal "github.com/eslizn/society/provider/douyin_personal"
	"github.com/eslizn/society/provider/mock"
	telegrambot "github.com/eslizn/society/provider/telegram_bot"
	telegrammtproto "github.com/eslizn/society/provider/telegram_mtproto"
	tiktokapi "github.com/eslizn/society/provider/tiktok_api"
	wechatoa "github.com/eslizn/society/provider/wechat_oa"
	wechatpersonal "github.com/eslizn/society/provider/wechat_personal"
	weibopersonal "github.com/eslizn/society/provider/weibo_personal"
	xapi "github.com/eslizn/society/provider/x_api"
	xweb "github.com/eslizn/society/provider/x_web"
	xiaohongshupersonal "github.com/eslizn/society/provider/xiaohongshu_personal"
	xueqiupersonal "github.com/eslizn/society/provider/xueqiu_personal"
)

func main() {
	ctx := context.Background()
	client, err := society.New(society.WithProvider(
		mock.NewFactory(),
		telegrambot.NewFactory(),
		telegrammtproto.NewFactory(),
		wechatoa.NewFactory(),
		wechatpersonal.NewFactory(),
		xapi.NewFactory(),
		xweb.NewFactory(),
		tiktokapi.NewFactory(),
		douyinopen.NewFactory(),
		douyinpersonal.NewFactory(),
		xiaohongshupersonal.NewFactory(),
		xueqiupersonal.NewFactory(),
		dianpingpersonal.NewFactory(),
		weibopersonal.NewFactory(),
		doubanpersonal.NewFactory(),
	))
	if err != nil {
		fmt.Fprintf(os.Stderr, "society.New: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = client.Close(ctx) }()

	provs, err := client.Providers().List(ctx, engine.ProviderFilter{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Providers.List: %v\n", err)
		os.Exit(1)
	}
	if len(provs) != 15 {
		fmt.Fprintf(os.Stderr, "expected 15 providers, got %d\n", len(provs))
		os.Exit(1)
	}
	if _, err := client.Accounts().Create(ctx, engine.CreateAccountRequest{
		AccountID:    "smoke-mock",
		ProviderID:   "mock.memory",
		WriteEnabled: true,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "Accounts.Create: %v\n", err)
		os.Exit(1)
	}
	acc, err := client.Account(ctx, "smoke-mock")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Account: %v\n", err)
		os.Exit(1)
	}
	if err := acc.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "Start: %v\n", err)
		os.Exit(1)
	}
	if _, err := acc.Messaging().SendText(ctx, domain.ConversationSubject("smoke-room"), "consumer smoke ok"); err != nil {
		fmt.Fprintf(os.Stderr, "SendText: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("smoke-consumer: OK (%d providers loaded, version %s, GOWORK=off)\n", len(provs), "` + ver + `")
}
`
	if err := os.WriteFile(filepath.Join(tmpDir, "main.go"), []byte(mainGo), 0o644); err != nil {
		return fmt.Errorf("write smoke main.go: %w", err)
	}

	env := append(os.Environ(), "GOWORK=off")
	if published {
		// Isolate dependency selection from the checkout, cached copies and GOFLAGS.
		cache, err := os.MkdirTemp("", "society-published-cache-*")
		if err != nil {
			return fmt.Errorf("create module cache: %w", err)
		}
		defer os.RemoveAll(cache)
		env = append(env, "GOMODCACHE="+cache, "GOFLAGS=-modcacherw -buildvcs=false")
		if err := runCmd(ctx, tmpDir, env, "go", "mod", "download", "all"); err != nil {
			return fmt.Errorf("download release modules: %w", err)
		}
		if err := runCmd(ctx, tmpDir, env, "go", "mod", "verify"); err != nil {
			return fmt.Errorf("verify release modules: %w", err)
		}
		fmt.Printf("smoke-published: %d modules, no local replacements\n", len(requires))
	} else {
		if err := runCmd(ctx, tmpDir, env, "go", "mod", "tidy"); err != nil {
			return fmt.Errorf("external consumer go mod tidy failed: %w", err)
		}
	}
	if err := runCmd(ctx, tmpDir, env, "go", "build", "./..."); err != nil {
		return fmt.Errorf("external consumer go build failed: %w", err)
	}
	if err := runCmd(ctx, tmpDir, env, "go", "run", "."); err != nil {
		return fmt.Errorf("external consumer go run failed: %w", err)
	}
	return nil
}

func consumerModule(requires, replaces []string, published bool) string {
	mod := "module example.com/society-smoke-consumer\n\ngo 1.27\n\nrequire (\n" + strings.Join(requires, "\n") + "\n)\n"
	if !published {
		mod += "\nreplace (\n" + strings.Join(replaces, "\n") + "\n)\n"
	}
	return mod
}
