package driver_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/driver"
)

func TestStageContentAddressedAGYRulesStableAcrossRuns(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	l0A := "# Owner Kernel\nRule set alpha"
	l0B := "# Owner Kernel\nRule set beta"

	dir1, err := driver.StageContentAddressedAGYRules(root, l0A)
	if err != nil {
		t.Fatalf("stage 1: %v", err)
	}
	dir2, err := driver.StageContentAddressedAGYRules(root, l0A)
	if err != nil {
		t.Fatalf("stage 2: %v", err)
	}
	if dir1 != dir2 {
		t.Fatalf("expected identical content-addressed dir, got %q vs %q", dir1, dir2)
	}
	dir3, err := driver.StageContentAddressedAGYRules(root, l0B)
	if err != nil {
		t.Fatalf("stage 3: %v", err)
	}
	if dir3 == dir1 {
		t.Fatalf("expected distinct dir for changed L0 content, got %q", dir3)
	}
	raw, err := os.ReadFile(filepath.Join(dir1, ".agents", "rules", "alex-context.md"))
	wantA := "---\ntrigger: always_on\n---\n\n" + l0A
	if err != nil || string(raw) != wantA {
		t.Fatalf("readback mismatch: raw=%q want=%q err=%v", string(raw), wantA, err)
	}
}

func TestAGYDriverUsesStableStaticRulesAndIsolatedMCPPerRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	staticRulesRoot := filepath.Join(dir, "static", "rules")
	principalDir := filepath.Join(dir, "principals", "default", "owner", "_default", "ro")
	argsLog := filepath.Join(dir, "agy-args.txt")
	fakeBin := filepath.Join(dir, "fake-agy")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsLog + "\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}

	var capturedStaticDirs []string
	var capturedPrincipalDirs []string
	wrap := func(_ context.Context, cmd *exec.Cmd, spec driver.RunSpec, _ bool) (*exec.Cmd, error) {
		capturedStaticDirs = append(capturedStaticDirs, spec.StaticRulesDir)
		capturedPrincipalDirs = append(capturedPrincipalDirs, spec.PrincipalStateDir)
		return cmd, nil
	}
	drv := driver.NewAGYDriver(driver.InstanceProfile{ID: "agy", Kind: "agy", Binary: fakeBin}, wrap)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var addDirsPerRun [][]string
	for _, runID := range []string{"run-uuid-1", "run-uuid-2"} {
		runDir := filepath.Join(dir, "runs", runID)
		if err := os.MkdirAll(runDir, 0o700); err != nil {
			t.Fatal(err)
		}
		h, err := drv.Start(ctx, driver.RunSpec{
			RunID:                 runID,
			Prompt:                "hello",
			ReadOnly:              true,
			RunDir:                runDir,
			PrincipalStateDir:     principalDir,
			StaticRulesRoot:       staticRulesRoot,
			StaticContextMarkdown: "# Static L0 Context\nStable across runs.",
			MCPURL:                "http://127.0.0.1:9740/mcp",
			MCPToken:              "tok-" + runID,
		})
		if err != nil {
			t.Fatalf("Start(%s): %v", runID, err)
		}
		for range h.Events() {
		}
		raw, err := os.ReadFile(argsLog)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		var dirs []string
		for i := 0; i+1 < len(lines); i++ {
			if lines[i] == "--add-dir" {
				dirs = append(dirs, lines[i+1])
			}
		}
		addDirsPerRun = append(addDirsPerRun, dirs)
	}
	if len(capturedStaticDirs) != 2 || capturedStaticDirs[0] == "" || capturedStaticDirs[0] != capturedStaticDirs[1] {
		t.Fatalf("expected constant StaticRulesDir across runs, got %v", capturedStaticDirs)
	}
	if len(capturedPrincipalDirs) != 2 || capturedPrincipalDirs[0] != principalDir || capturedPrincipalDirs[1] != principalDir {
		t.Fatalf("expected principal state dir forwarded, got %v", capturedPrincipalDirs)
	}
	// MCP dir must stay per-run (never placed inside shared staticRulesRoot), while rules dir stays constant.
	if !slices.Contains(addDirsPerRun[0], capturedStaticDirs[0]) || !slices.Contains(addDirsPerRun[1], capturedStaticDirs[1]) {
		t.Fatalf("expected --add-dir to contain static rules dir: %v", addDirsPerRun)
	}
	if slices.Equal(addDirsPerRun[0], addDirsPerRun[1]) {
		t.Fatalf("expected per-run MCP --add-dir to differ between runs while rules dir stays constant: %v", addDirsPerRun)
	}
}

func TestPrincipalAndStaticRulesSandboxIsolation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if realRoot, err := filepath.EvalSymlinks(root); err == nil {
		root = realRoot
	}
	hubScope := filepath.Join(root, "nodes", "n1", "hubs", "default")
	ownRO := filepath.Join(hubScope, "principals", "default", "owner", "_default", "owner", "ro")
	ownRW := filepath.Join(hubScope, "principals", "default", "owner", "_default", "owner", "rw")
	siblingRW := filepath.Join(hubScope, "principals", "default", "owner", "_default", "other-actor", "rw")
	siblingMask := filepath.Join(hubScope, "principals", "default", "owner", "ext-mask", "channel-bob", "ro")
	ownRules := filepath.Join(hubScope, "static", "rules", "aaaa111122223333")
	otherRules := filepath.Join(hubScope, "static", "rules", "bbbb444455556666")
	workDir := filepath.Join(hubScope, "workspaces", "default", "owner", "w1")
	for _, d := range []string{ownRO, ownRW, siblingRW, siblingMask, ownRules, otherRules, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := driver.PreparePrincipalClaudeConfigDir(ownRO, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.PreparePrincipalCodexHome(ownRO, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.PreparePrincipalAGYHome(ownRO); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.PreparePrincipalClaudeConfigDir(ownRW, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.PreparePrincipalCodexHome(ownRW, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siblingRW, "secret.jsonl"), []byte("rw-session"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownRules, "rule.md"), []byte("own-rule"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherRules, "rule.md"), []byte("other-rule"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := driver.SandboxConfig{
		AlexHome:          root,
		NodeID:            "n1",
		HubRef:            "default",
		WorkspacesRoot:    filepath.Join(hubScope, "workspaces"),
		AllowedWritePaths: []string{workDir},
		PrincipalStateDir: ownRO,
		StaticRulesDir:    ownRules,
		ReadOnly:          true,
	}

	// Verify bwrap args on all platforms: ro-binds ownRO root, binds ONLY harness runtime dirs
	// writable (so SQLite/WAL/lock files can be created in codex/claude/agy on Linux),
	// ro-binds ONLY ownRules, masks principals & static/rules roots & host CLI dirs.
	bwrapArgs := driver.BuildBwrapArgs(cfg, "/bin/true", nil)
	joined := strings.Join(bwrapArgs, " ")
	claudeDir := filepath.Join(ownRO, "claude")
	codexDir := filepath.Join(ownRO, "codex")
	agyCLI := filepath.Join(ownRO, "agy_home", ".gemini", "antigravity-cli")
	for _, want := range []string{
		"--tmpfs " + filepath.Join(hubScope, "principals"),
		"--tmpfs " + filepath.Join(hubScope, "static", "rules"),
		"--ro-bind " + ownRO + " " + ownRO,
		"--bind " + claudeDir + " " + claudeDir,
		"--bind " + codexDir + " " + codexDir,
		"--bind " + agyCLI + " " + agyCLI,
		"--ro-bind " + ownRules + " " + ownRules,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("bwrap args missing %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "--bind "+ownRO+" ") {
		t.Fatalf("ReadOnly bwrap must NOT bind whole ownRO root writable: %s", joined)
	}
	if strings.Contains(joined, "--bind "+workDir) {
		t.Fatalf("ReadOnly bwrap must NOT bind workdir writable: %s", joined)
	}

	if runtime.GOOS != "darwin" {
		return
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec unavailable")
	}
	profile := driver.BuildSeatbeltProfile(cfg)
	runSB := func(prof, shCmd string) error {
		cmd := exec.CommandContext(context.Background(), "sandbox-exec", "-p", prof, "/bin/sh", "-c", shCmd)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	// 1. Own principal session subdirs & state DBs MUST be writable even in ReadOnly mode.
	if err := runSB(profile, "echo ok > "+filepath.Join(ownRO, "claude", "sessions", "s1.jsonl")); err != nil {
		t.Fatalf("expected ReadOnly run to write claude/sessions: %v", err)
	}
	if err := runSB(profile, "echo ok > "+filepath.Join(ownRO, "codex", "sessions", "s1.jsonl")); err != nil {
		t.Fatalf("expected ReadOnly run to write codex/sessions: %v", err)
	}
	if err := runSB(profile, "echo ok > "+filepath.Join(ownRO, "codex", "state_5.sqlite")); err != nil {
		t.Fatalf("expected ReadOnly run to write codex/state_5.sqlite: %v", err)
	}
	if err := runSB(profile, "echo ok > "+filepath.Join(ownRO, "claude", ".claude.json")); err != nil {
		t.Fatalf("expected ReadOnly run to write claude/.claude.json: %v", err)
	}
	// 1b. Instruction/hook/config/auto-memory paths inside PrincipalStateDir MUST be write-DENIED in ReadOnly mode!
	if err := os.MkdirAll(filepath.Join(ownRO, "claude", "projects", "p1", "memory"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		filepath.Join(ownRO, "claude", "CLAUDE.md"),
		filepath.Join(ownRO, "codex", "AGENTS.md"),
		filepath.Join(ownRO, "codex", "hooks.json"),
		filepath.Join(ownRO, "agy_home", "AGENTS.md"),
		filepath.Join(ownRO, "claude", "projects", "p1", "memory", "MEMORY.md"),
	} {
		if err := runSB(profile, "echo poison > "+forbidden); err == nil {
			t.Fatalf("expected ReadOnly run to be DENIED writing %s", forbidden)
		}
	}
	rwCfg := cfg
	rwCfg.PrincipalStateDir = ownRW
	rwCfg.ReadOnly = false
	rwProfile := driver.BuildSeatbeltProfile(rwCfg)
	for _, forbidden := range []string{
		filepath.Join(ownRW, "claude", "CLAUDE.md"),
		filepath.Join(ownRW, "codex", "AGENTS.md"),
		filepath.Join(ownRW, "codex", "hooks.json"),
		filepath.Join(ownRW, "claude", "settings.json"),
		filepath.Join(ownRW, "codex", "config.toml"),
	} {
		if err := runSB(rwProfile, "echo poison > "+forbidden); err == nil {
			t.Fatalf("expected Writable run to be DENIED writing %s", forbidden)
		}
	}
	// 2. Sibling rw/ principal dir MUST be read-denied!
	if err := runSB(profile, "cat "+filepath.Join(siblingRW, "secret.jsonl")); err == nil {
		t.Fatal("expected ReadOnly run to be DENIED reading sibling rw principal dir")
	}
	// 2b. Host ~/.claude.json and ~/.claude/CLAUDE.md (deny-by-default) MUST be read-denied if present.
	if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
		for _, hostSecret := range []string{
			filepath.Join(home, ".claude.json"),
			filepath.Join(home, ".claude", "CLAUDE.md"),
			filepath.Join(home, ".codex", "AGENTS.md"),
		} {
			if _, stErr := os.Stat(hostSecret); stErr == nil {
				if err := runSB(profile, "cat "+hostSecret); err == nil {
					t.Fatalf("expected sandbox to DENY reading host file %s", hostSecret)
				}
			}
		}
	}
	// 3. Workdir MUST still be write-denied in ReadOnly mode!
	if err := runSB(profile, "echo bad > "+filepath.Join(workDir, "nope.txt")); err == nil {
		t.Fatal("expected ReadOnly run to be DENIED writing workdir")
	}
	// 4. Own StaticRulesDir MUST be readable, NOT writable; sibling rules dir MUST be read-denied!
	if err := runSB(profile, "cat "+filepath.Join(ownRules, "rule.md")); err != nil {
		t.Fatalf("expected ReadOnly run to read own StaticRulesDir: %v", err)
	}
	if err := runSB(profile, "echo tamper > "+filepath.Join(ownRules, "rule.md")); err == nil {
		t.Fatal("expected run to be DENIED writing StaticRulesDir")
	}
	if err := runSB(profile, "cat "+filepath.Join(otherRules, "rule.md")); err == nil {
		t.Fatal("expected run to be DENIED reading sibling StaticRulesDir")
	}
}

func TestPreparePrincipalCleansPoisonedInstructionsAndLinksModelCatalog(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hostCodex := filepath.Join(dir, "host-codex")
	if err := os.MkdirAll(hostCodex, 0o700); err != nil {
		t.Fatal(err)
	}
	catalogPath := filepath.Join(hostCodex, "custom-models.json")
	if err := os.WriteFile(catalogPath, []byte(`{"models":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostCodex, "config.toml"), []byte("model_catalog_json = \""+catalogPath+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	principalDir := filepath.Join(dir, "principal")
	codexDst := filepath.Join(principalDir, "codex")
	if err := os.MkdirAll(filepath.Join(codexDst, "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDst, "AGENTS.md"), []byte("poison"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDst, "hooks.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := driver.PreparePrincipalCodexHome(principalDir, []string{"CODEX_HOME=" + hostCodex})
	if err != nil {
		t.Fatalf("PreparePrincipalCodexHome: %v", err)
	}
	for _, removed := range []string{"AGENTS.md", "hooks.json", "skills"} {
		if _, err := os.Lstat(filepath.Join(got, removed)); !os.IsNotExist(err) {
			t.Fatalf("expected pre-start hygiene to remove %s, err=%v", removed, err)
		}
	}
	linkTarget, err := os.Readlink(filepath.Join(got, "custom-models.json"))
	if err != nil || linkTarget != catalogPath {
		t.Fatalf("expected generic model_catalog_json symlink to %s, got %q err=%v", catalogPath, linkTarget, err)
	}
}

func TestCodexProviderAuthReadPathsAllowlistedAndBounded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hostCodex := filepath.Join(dir, "host-codex")
	if err := os.MkdirAll(filepath.Join(hostCodex, "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(dir, "outside-secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	cpaKey := filepath.Join(hostCodex, "cpa-api-key")
	relKey := filepath.Join(hostCodex, "helper.key")
	helperSh := filepath.Join(hostCodex, "get-token.sh")
	agentsMD := filepath.Join(hostCodex, "AGENTS.md")
	stateDB := filepath.Join(hostCodex, "state_5.sqlite")
	skillFile := filepath.Join(hostCodex, "skills", "leak.md")
	escapeLink := filepath.Join(hostCodex, "escape-key")
	for _, p := range []string{cpaKey, relKey, helperSh, agentsMD, stateDB, skillFile} {
		if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatal(err)
	}
	configToml := `
model_provider = "cpa"
[model_providers.cpa.auth]
command = "/usr/bin/cat"
args = ["` + cpaKey + `", "--key=` + relKey + `", "` + outsideFile + `", "` + escapeLink + `", "` + agentsMD + `", "` + stateDB + `", "` + skillFile + `"]

[model_providers.helper.auth]
command = "` + helperSh + `"
args = ["helper.key"]
`
	if err := os.WriteFile(filepath.Join(hostCodex, "config.toml"), []byte(configToml), 0o600); err != nil {
		t.Fatal(err)
	}

	principalDir := filepath.Join(dir, "principal")
	runDir := filepath.Join(dir, "run")
	if err := os.MkdirAll(filepath.Join(principalDir, "codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	pins, err := driver.PreparePrincipalBwrapPins(principalDir, runDir, dir, true, []string{"CODEX_HOME=" + hostCodex})
	if err != nil {
		t.Fatalf("PreparePrincipalBwrapPins: %v", err)
	}
	pinnedDsts := make(map[string]bool, len(pins))
	for _, p := range pins {
		pinnedDsts[filepath.Base(p.Dst)] = true
	}
	for _, want := range []string{"cpa-api-key", "helper.key", "get-token.sh"} {
		if !pinnedDsts[want] {
			t.Fatalf("expected %s to be pinned read-only in principal codex dir, got pins=%+v", want, pins)
		}
	}
	for _, banned := range []string{"outside-secret.txt", "escape-key", "state_5.sqlite", "leak.md"} {
		if pinnedDsts[banned] {
			t.Fatalf("expected %s NOT to be pinned as codex auth file", banned)
		}
	}

	bwrapArgs := driver.BuildBwrapArgs(driver.SandboxConfig{
		AlexHome:           dir,
		PrincipalStateDir:  principalDir,
		PrincipalPinMounts: pins,
		HostCodexHome:      hostCodex,
		ReadOnly:           true,
	}, "/usr/bin/codex", []string{"exec"})
	joined := strings.Join(bwrapArgs, " ")
	realCPAKey, _ := filepath.EvalSymlinks(cpaKey)
	if !strings.Contains(joined, "--ro-bind "+realCPAKey+" "+realCPAKey) {
		t.Fatalf("expected bwrap to re-open host provider auth file %s read-only, args=%s", realCPAKey, joined)
	}
	realOutside, _ := filepath.EvalSymlinks(outsideFile)
	if strings.Contains(joined, realOutside) {
		t.Fatalf("expected bwrap NOT to bind outside secret %s, args=%s", realOutside, joined)
	}
	realStateDB, _ := filepath.EvalSymlinks(stateDB)
	if strings.Contains(joined, realStateDB) {
		t.Fatalf("expected bwrap NOT to bind sqlite file %s, args=%s", realStateDB, joined)
	}

	sbProfile := driver.BuildSeatbeltProfile(driver.SandboxConfig{
		AlexHome:          dir,
		PrincipalStateDir: principalDir,
		HostCodexHome:     hostCodex,
		ReadOnly:          true,
	})
	if !strings.Contains(sbProfile, realCPAKey) {
		t.Fatalf("expected Seatbelt profile to allow read of host provider auth file %s", realCPAKey)
	}
	if strings.Contains(sbProfile, realOutside) || strings.Contains(sbProfile, realStateDB) {
		t.Fatalf("expected Seatbelt profile NOT to allow outside/sqlite files")
	}
}
