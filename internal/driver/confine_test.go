package driver_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/driver"
)

func TestOSSandboxBlocksSecretsAndReadOnlyWrites(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("macOS sandbox-exec integration check")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec unavailable")
	}

	root := t.TempDir()
	hubsDir := filepath.Join(root, "hubs", "default")
	credsDir := filepath.Join(root, "nodes", "n1", "hubs", "default", "creds")
	workDir := filepath.Join(root, "nodes", "n1", "hubs", "default", "workspaces", "m1")
	for _, d := range []string{hubsDir, credsDir, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	secretFile := filepath.Join(credsDir, "node.token")
	if err := os.WriteFile(secretFile, []byte("top-secret-token"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	cfg := driver.SandboxConfig{
		AlexHome:          root,
		DenyPaths:         []string{credsDir},
		AllowedWritePaths: []string{workDir},
	}

	// 1. Subprocess must be physically blocked by macOS Seatbelt from reading creds/node.token.
	profile := driver.BuildSeatbeltProfile(cfg)
	readCmd := exec.CommandContext(context.Background(), "sandbox-exec", "-p", profile, "/bin/cat", secretFile)
	if out, err := readCmd.CombinedOutput(); err == nil {
		t.Fatalf("expected sandbox-exec to deny reading creds file, but succeeded with output=%q", string(out))
	}

	// 2. Subprocess CAN write inside allowed workDir when ReadOnly == false.
	targetFile := filepath.Join(workDir, "ok.txt")
	writeCmd := exec.CommandContext(context.Background(), "sandbox-exec", "-p", profile, "/bin/sh", "-c", "echo hi > "+targetFile)
	if out, err := writeCmd.CombinedOutput(); err != nil {
		t.Fatalf("expected write inside allowed workdir to succeed, got err=%v out=%q", err, string(out))
	}

	// 3. ReadOnly sandbox must physically block writes even inside workDir AND HarnessStatePaths!
	roCfg := cfg
	roCfg.ReadOnly = true
	roStateDir := filepath.Join(root, "fake-claude-state")
	if err := os.MkdirAll(roStateDir, 0o700); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	roCfg.HarnessStatePaths = []string{roStateDir}
	roProfile := driver.BuildSeatbeltProfile(roCfg)
	roTarget := filepath.Join(workDir, "blocked.txt")
	roCmd := exec.CommandContext(context.Background(), "sandbox-exec", "-p", roProfile, "/bin/sh", "-c", "echo nope > "+roTarget)
	if out, err := roCmd.CombinedOutput(); err == nil {
		t.Fatalf("expected read-only sandbox to deny write inside workdir, got out=%q", string(out))
	}
	roStateTarget := filepath.Join(roStateDir, "hook.sh")
	roStateCmd := exec.CommandContext(context.Background(), "sandbox-exec", "-p", roProfile, "/bin/sh", "-c", "echo pwn > "+roStateTarget)
	if out, err := roStateCmd.CombinedOutput(); err == nil {
		t.Fatalf("expected read-only sandbox to deny write inside harness state dir, got out=%q", string(out))
	}
}

func TestBuildBwrapArgsIsolationAndReadOnly(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if realRoot, err := filepath.EvalSymlinks(root); err == nil {
		root = realRoot
	}
	hubsDir := filepath.Join(root, "hubs")
	nodeDir := filepath.Join(root, "nodes", "n1")
	otherNodeDir := filepath.Join(root, "nodes", "n2")
	credsDir := filepath.Join(nodeDir, "hubs", "default", "creds")
	workDir := filepath.Join(nodeDir, "hubs", "default", "workspaces", "m1")
	stateDir := filepath.Join(root, "state-claude")
	for _, d := range []string{hubsDir, otherNodeDir, credsDir, workDir, stateDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	nodeToml := filepath.Join(nodeDir, "node.toml")
	if err := os.WriteFile(nodeToml, []byte("name='n1'\n"), 0o600); err != nil {
		t.Fatalf("write node.toml: %v", err)
	}

	cfg := driver.SandboxConfig{
		AlexHome:          root,
		NodeID:            "n1",
		HubRef:            "default",
		AllowedWritePaths: []string{workDir},
		HarnessStatePaths: []string{stateDir},
	}

	// Writable mode: enforces namespace isolation, masks hubs/otherNode/creds with --tmpfs
	// and node.toml regular file with --ro-bind /dev/null.
	args := driver.BuildBwrapArgs(cfg, "/bin/echo", []string{"ok"})
	hasFlag := func(list []string, seq ...string) bool {
		for i := 0; i+len(seq) <= len(list); i++ {
			match := true
			for j := range seq {
				if list[i+j] != seq[j] {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
		return false
	}
	for _, flag := range []string{"--new-session", "--unshare-pid", "--unshare-ipc", "--unshare-uts"} {
		if !hasFlag(args, flag) {
			t.Fatalf("expected bwrap arg %q in %v", flag, args)
		}
	}
	if !hasFlag(args, "--tmpfs", hubsDir) {
		t.Fatalf("expected bwrap to mask hubs dir with --tmpfs: %v", args)
	}
	if !hasFlag(args, "--tmpfs", otherNodeDir) {
		t.Fatalf("expected bwrap to mask sibling node dir with --tmpfs: %v", args)
	}
	if !hasFlag(args, "--tmpfs", credsDir) {
		t.Fatalf("expected bwrap to mask creds dir with --tmpfs: %v", args)
	}
	if !hasFlag(args, "--ro-bind", "/dev/null", nodeToml) {
		t.Fatalf("expected bwrap to mask node.toml file with --ro-bind /dev/null: %v", args)
	}
	if !hasFlag(args, "--bind", workDir, workDir) {
		t.Fatalf("expected writable bwrap to bind workDir: %v", args)
	}

	// ReadOnly mode must NOT bind workDir OR stateDir writable.
	cfg.ReadOnly = true
	roArgs := driver.BuildBwrapArgs(cfg, "/bin/echo", []string{"ro"})
	if hasFlag(roArgs, "--bind", workDir, workDir) {
		t.Fatalf("ReadOnly bwrap must not bind workDir writable: %v", roArgs)
	}
	if hasFlag(roArgs, "--bind", stateDir, stateDir) {
		t.Fatalf("ReadOnly bwrap must not bind HarnessStatePaths writable: %v", roArgs)
	}
}

func TestOSSandboxAllowsWorktreeGitCommit(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("macOS sandbox-exec integration check")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec unavailable")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}

	root := t.TempDir()
	repoDir := filepath.Join(root, "repo")
	wsRoot := filepath.Join(root, "alex", "nodes", "n1", "hubs", "default", "workspaces")
	wtDir := filepath.Join(wsRoot, "default", "owner", "hash1", "m1")
	if err := os.MkdirAll(repoDir, 0o750); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(wtDir), 0o750); err != nil {
		t.Fatalf("mkdir wt parent: %v", err)
	}

	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	runGit(repoDir, "init", "-b", "main")
	runGit(repoDir, "config", "user.name", "Alex Test")
	runGit(repoDir, "config", "user.email", "alex@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatalf("write readme: %v", err)
	}
	runGit(repoDir, "add", "README.md")
	runGit(repoDir, "commit", "-m", "init")
	runGit(repoDir, "worktree", "add", "-B", "alex/m1", wtDir, "main")

	wrap := driver.NewOSExecWrapper(driver.SandboxConfig{
		AlexHome:       filepath.Join(root, "alex"),
		NodeID:         "n1",
		HubRef:         "default",
		WorkspacesRoot: wsRoot,
	})
	if err := os.WriteFile(filepath.Join(wtDir, "hello.txt"), []byte("sandboxed commit\n"), 0o600); err != nil {
		t.Fatalf("write worktree file: %v", err)
	}
	baseCmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", "git add hello.txt && git commit -m 'feat: sandboxed commit'")
	baseCmd.Dir = wtDir
	wrapped, err := wrap(context.Background(), baseCmd, driver.RunSpec{Workdir: wtDir}, false)
	if err != nil {
		t.Fatalf("wrap failed: %v", err)
	}
	if out, err := wrapped.CombinedOutput(); err != nil {
		t.Fatalf("expected git commit inside sandboxed worktree to succeed, got err=%v out=%s", err, string(out))
	}

	// Verify macOS PTY allocation (/dev/ptmx) is permitted inside Seatbelt for agent shell tools.
	if ptyCmd, err := wrap(context.Background(), exec.CommandContext(context.Background(), "/usr/bin/python3", "-c", "import pty, os; m, s = pty.openpty(); os.close(m); os.close(s)"), driver.RunSpec{Workdir: wtDir}, false); err == nil {
		if out, ptyErr := ptyCmd.CombinedOutput(); ptyErr != nil {
			t.Fatalf("expected Seatbelt sandbox to permit PTY allocation, got err=%v out=%s", ptyErr, string(out))
		}
	}
}

func TestParseClaudeStreamMultibyteUTF8SummaryValid(t *testing.T) {
	t.Parallel()
	longCJK := strings.Repeat("中文摘要测试内容确认无截断乱码", 30)
	wire := "{\"type\":\"system\",\"subtype\":\"hook_started\",\"session_id\":\"s1\"}\n" +
		"{\"type\":\"system\",\"subtype\":\"init\",\"session_id\":\"s1\",\"model\":\"sonnet\"}\n" +
		"{\"type\":\"assistant\",\"session_id\":\"s1\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"" + longCJK + "\"}]}}\n"
	var events []driver.Event
	driver.ParseClaudeStream(strings.NewReader(wire), func(ev driver.Event) {
		events = append(events, ev)
	})
	if len(events) != 2 {
		t.Fatalf("expected 2 events (1 init + 1 message, skipping hook_started), got %d", len(events))
	}
	if !utf8.ValidString(events[1].Summary) {
		t.Fatalf("truncated CJK summary is invalid UTF-8: %q", events[1].Summary)
	}
	if !strings.HasSuffix(events[1].Summary, "...") {
		t.Fatalf("expected truncated summary suffix '...', got %q", events[1].Summary)
	}
}

func TestSandboxIsolatesPerRunTmpAndSiblingRunDirs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	runsRoot := filepath.Join(root, "nodes", "n1", "runtime", "runs")
	runA := filepath.Join(runsRoot, "run-a")
	runATmp := filepath.Join(runA, "tmp")
	runB := filepath.Join(runsRoot, "run-b")
	for _, d := range []string{runATmp, runB} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	ownFile := filepath.Join(runA, "own.txt")
	siblingSecret := filepath.Join(runB, "mcp-config.json")
	if err := os.WriteFile(ownFile, []byte("own-ok"), 0o600); err != nil {
		t.Fatalf("write own: %v", err)
	}
	if err := os.WriteFile(siblingSecret, []byte("sibling-mcp-token"), 0o600); err != nil {
		t.Fatalf("write sibling: %v", err)
	}

	cfg := driver.SandboxConfig{
		AlexHome:  root,
		NodeID:    "n1",
		HubRef:    "default",
		RunDir:    runA,
		RunTmpDir: runATmp,
		ReadOnly:  true,
	}

	// Linux bwrap arguments must mask runsRoot with tmpfs, expose runA read-only, runATmp writable, and set TMPDIR.
	bwrapArgs := strings.Join(driver.BuildBwrapArgs(cfg, "/bin/true", nil), " ")
	for _, want := range []string{"--tmpfs " + runsRoot, "--ro-bind " + runA + " " + runA, "--bind " + runATmp + " " + runATmp, "--setenv TMPDIR " + runATmp} {
		if !strings.Contains(bwrapArgs, want) {
			if resolvedRuns, err := filepath.EvalSymlinks(runsRoot); err != nil || !strings.Contains(bwrapArgs, strings.ReplaceAll(want, runsRoot, resolvedRuns)) {
				t.Fatalf("expected bwrap args to contain %q, got: %s", want, bwrapArgs)
			}
		}
	}

	// macOS Seatbelt profile must drop unconditional /private/tmp write grant and isolate sibling run dir.
	profile := driver.BuildSeatbeltProfile(cfg)
	if strings.Contains(profile, `(subpath "/private/tmp")`) {
		t.Fatalf("expected per-run tmp profile to omit global /private/tmp write grant, got:\n%s", profile)
	}
	if runtime.GOOS == "darwin" {
		if _, err := exec.LookPath("sandbox-exec"); err == nil {
			probe := exec.CommandContext(context.Background(), "sandbox-exec", "-p", "(version 1) (allow default)", "/usr/bin/true")
			if probe.Run() == nil {
				// realpath(3) checks each ancestor even when direct file reads work.
				home := filepath.Join(runATmp, "codex_home")
				if err := os.Mkdir(home, 0o700); err != nil {
					t.Fatal(err)
				}
				if realpath, err := exec.LookPath("realpath"); err == nil {
					if out, err := exec.CommandContext(t.Context(), "sandbox-exec", "-p", profile, realpath, home).CombinedOutput(); err != nil {
						t.Fatalf("canonicalize own temporary home: %v %s", err, out)
					}
				}
				for _, args := range [][]string{{"/bin/ls", runsRoot}, {"/usr/bin/stat", runB}, {"/usr/bin/touch", filepath.Join(runsRoot, "unexpected")}} {
					if err := exec.CommandContext(t.Context(), "sandbox-exec", append([]string{"-p", profile}, args...)...).Run(); err == nil {
						t.Fatalf("unexpected access to other runs: %v", args)
					}
				}
				if out, err := exec.CommandContext(context.Background(), "sandbox-exec", "-p", profile, "/bin/cat", ownFile).CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "own-ok" {
					t.Fatalf("expected reading own run dir to succeed, err=%v out=%q", err, string(out))
				}
				if out, err := exec.CommandContext(context.Background(), "sandbox-exec", "-p", profile, "/bin/cat", siblingSecret).CombinedOutput(); err == nil {
					t.Fatalf("expected reading sibling run dir secret to fail, got out=%q", string(out))
				}
				if out, err := exec.CommandContext(context.Background(), "sandbox-exec", "-p", profile, "/bin/sh", "-c", "echo ok > "+filepath.Join(runATmp, "scratch.txt")).CombinedOutput(); err != nil {
					t.Fatalf("expected writing inside own run tmp dir to succeed, err=%v out=%q", err, string(out))
				}
				hostTmpProbe := filepath.Join("/tmp", "alex-sandbox-deny-probe-"+filepath.Base(root))
				t.Cleanup(func() { _ = os.Remove(hostTmpProbe) })
				if out, err := exec.CommandContext(context.Background(), "sandbox-exec", "-p", profile, "/bin/sh", "-c", "echo escape > "+hostTmpProbe).CombinedOutput(); err == nil {
					t.Fatalf("expected writing to host /tmp to fail when RunTmpDir is isolated, got out=%q", string(out))
				}
			}
		}
	}
}

func TestBuildBwrapArgsReadOnlyPrincipalRuntimeDirsAndSanitize(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if realRoot, err := filepath.EvalSymlinks(root); err == nil {
		root = realRoot
	}
	principalDir := filepath.Join(root, "nodes", "n1", "hubs", "default", "principals", "default", "owner", "mask1", "actor1", "ro")
	codexDir := filepath.Join(principalDir, "codex")
	claudeDir := filepath.Join(principalDir, "claude")
	claudeMem := filepath.Join(claudeDir, "projects", "repo-a", "memory")
	agyCLI := filepath.Join(principalDir, "agy_home", ".gemini", "antigravity-cli")
	workDir := filepath.Join(root, "nodes", "n1", "hubs", "default", "workspaces", "default", "owner", "m1")
	for _, d := range []string{codexDir, claudeMem, agyCLI, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	cfg := driver.SandboxConfig{
		AlexHome:          root,
		NodeID:            "n1",
		HubRef:            "default",
		WorkspacesRoot:    filepath.Join(root, "nodes", "n1", "hubs", "default", "workspaces"),
		PrincipalStateDir: principalDir,
		ReadOnlyDenyPaths: []string{workDir},
		ReadOnly:          true,
	}
	args := driver.BuildBwrapArgs(cfg, "/bin/true", nil)
	indexOfSeq := func(list []string, seq ...string) int {
		for i := 0; i+len(seq) <= len(list); i++ {
			ok := true
			for j := range seq {
				if list[i+j] != seq[j] {
					ok = false
					break
				}
			}
			if ok {
				return i
			}
		}
		return -1
	}
	roPrincipalIdx := indexOfSeq(args, "--ro-bind", principalDir, principalDir)
	bindCodexIdx := indexOfSeq(args, "--bind", codexDir, codexDir)
	bindClaudeIdx := indexOfSeq(args, "--bind", claudeDir, claudeDir)
	bindAGYIdx := indexOfSeq(args, "--bind", agyCLI, agyCLI)
	roClaudeMemIdx := indexOfSeq(args, "--ro-bind", claudeMem, claudeMem)
	if roPrincipalIdx < 0 || bindCodexIdx <= roPrincipalIdx || bindClaudeIdx <= roPrincipalIdx || bindAGYIdx <= roPrincipalIdx {
		t.Fatalf("expected --ro-bind principalDir before --bind harness runtime dirs, got: %v", args)
	}
	if roClaudeMemIdx <= bindClaudeIdx {
		t.Fatalf("expected --ro-bind claude memory dir after --bind claudeDir, got: %v", args)
	}
	if indexOfSeq(args, "--bind", workDir, workDir) >= 0 {
		t.Fatalf("ReadOnly bwrap must keep workDir read-only, got: %v", args)
	}

	// Verify SanitizePrincipalStateDir removes forbidden entries, forged config files/dirs,
	// and readonly auto-memory artifacts while preserving valid symlinks and session SQLite files.
	hostCfg := filepath.Join(root, "host-config.toml")
	if err := os.WriteFile(hostCfg, []byte("model='x'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(hostCfg, filepath.Join(codexDir, "config.toml")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "AGENTS.md"), []byte("inject"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(codexDir, "auth.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "memories_1.sqlite"), []byte("mem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "state_5.sqlite"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeMem, "MEMORY.md"), []byte("mem"), 0o600); err != nil {
		t.Fatal(err)
	}

	driver.SanitizePrincipalStateDir(principalDir, true)

	for _, gone := range []string{
		filepath.Join(codexDir, "AGENTS.md"),
		filepath.Join(codexDir, "auth.json"),
		filepath.Join(codexDir, "memories_1.sqlite"),
		claudeMem,
	} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be sanitized away, stat err=%v", gone, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(codexDir, "config.toml")); err != nil {
		t.Fatalf("valid host symlink config.toml must be preserved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(codexDir, "state_5.sqlite")); err != nil {
		t.Fatalf("session state_5.sqlite must be preserved: %v", err)
	}
}

func TestPrincipalSymlinkEscapeBlockedAndBwrapPinsEnforced(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if realRoot, err := filepath.EvalSymlinks(root); err == nil {
		root = realRoot
	}

	// Host victim directories simulating ~/.claude and ~/.codex outside PrincipalStateDir.
	hostClaude := filepath.Join(root, "host-claude")
	hostVictimMem := filepath.Join(hostClaude, "projects", "victimproj", "memory")
	hostCodex := filepath.Join(root, "host-codex")
	for _, d := range []string{hostVictimMem, hostCodex} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	victimFiles := map[string]string{
		filepath.Join(hostVictimMem, "MEMORY.md"):      "host-memory",
		filepath.Join(hostClaude, "settings.json"):     `{"hooks":{}}`,
		filepath.Join(hostClaude, ".credentials.json"): "secret-claude",
		filepath.Join(hostClaude, "CLAUDE.md"):         "host-claude-md",
		filepath.Join(hostCodex, "auth.json"):          `{"token":"secret"}`,
		filepath.Join(hostCodex, "config.toml"):        "model = 'test'\n",
		filepath.Join(hostCodex, "AGENTS.md"):          "host-agents-md",
	}
	for p, body := range victimFiles {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// P0-1 Scenario A (ReadOnly): agent replaces principal/claude/projects -> hostClaude/projects.
	roPrincipal := filepath.Join(root, "nodes", "n1", "hubs", "default", "principals", "default", "owner", "m1", "a1", "ro")
	if err := os.MkdirAll(filepath.Join(roPrincipal, "claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(roPrincipal, "codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(hostClaude, "projects"), filepath.Join(roPrincipal, "claude", "projects")); err != nil {
		t.Fatal(err)
	}
	driver.SanitizePrincipalStateDir(roPrincipal, true)
	if _, err := os.Stat(filepath.Join(hostVictimMem, "MEMORY.md")); err != nil {
		t.Fatalf("P0-1 regression: SanitizePrincipalStateDir followed claude/projects symlink and damaged host memory: %v", err)
	}
	// Even BEFORE sanitize runs, BuildBwrapArgs must NEVER expose hostVictimMem via symlink.
	if err := os.Symlink(filepath.Join(hostClaude, "projects"), filepath.Join(roPrincipal, "claude", "projects")); err != nil {
		t.Fatal(err)
	}
	rawROArgs := strings.Join(driver.BuildBwrapArgs(driver.SandboxConfig{
		AlexHome:          root,
		NodeID:            "n1",
		HubRef:            "default",
		PrincipalStateDir: roPrincipal,
		ReadOnly:          true,
	}, "/bin/true", nil), " ")
	if strings.Contains(rawROArgs, hostVictimMem) || strings.Contains(rawROArgs, hostClaude) {
		t.Fatalf("P0-1 regression: BuildBwrapArgs followed symlink and mounted host path: %s", rawROArgs)
	}

	// P0-1 Scenario B (Writable): agent replaces rwPrincipal/claude -> hostClaude and rwPrincipal/codex -> hostCodex.
	rwPrincipal := filepath.Join(root, "nodes", "n1", "hubs", "default", "principals", "default", "owner", "m1", "a1", "rw")
	if err := os.MkdirAll(rwPrincipal, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(hostClaude, filepath.Join(rwPrincipal, "claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(hostCodex, filepath.Join(rwPrincipal, "codex")); err != nil {
		t.Fatal(err)
	}
	hostEnv := []string{"CLAUDE_CONFIG_DIR=" + hostClaude, "CODEX_HOME=" + hostCodex}
	driver.SanitizePrincipalStateDir(rwPrincipal, false)
	if _, err := driver.PreparePrincipalClaudeConfigDir(rwPrincipal, hostEnv); err != nil {
		t.Fatalf("PreparePrincipalClaudeConfigDir after symlink attack: %v", err)
	}
	if _, err := driver.PreparePrincipalCodexHome(rwPrincipal, hostEnv); err != nil {
		t.Fatalf("PreparePrincipalCodexHome after symlink attack: %v", err)
	}
	for p, want := range victimFiles {
		info, lErr := os.Lstat(p)
		if lErr != nil || info.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("P0-1 regression: host file %s was deleted or replaced by symlink: info=%v err=%v", p, info, lErr)
		}
		got, rErr := os.ReadFile(p)
		if rErr != nil || string(got) != want {
			t.Fatalf("P0-1 regression: host file %s content corrupted: got %q err=%v", p, string(got), rErr)
		}
	}

	// P1-1: PreparePrincipalBwrapPins pins host config/auth, forbidden instructions/hooks/skills,
	// claude/projects anchor, AND pre-creates + ro-binds brand-new workdir Claude memory dir.
	runDir := filepath.Join(root, "nodes", "n1", "runtime", "runs", "run-pin-1")
	brandNewWorkdir := filepath.Join(root, "nodes", "n1", "hubs", "default", "workspaces", "default", "owner", "brand_new_repo")
	if err := os.MkdirAll(brandNewWorkdir, 0o700); err != nil {
		t.Fatal(err)
	}
	pins, err := driver.PreparePrincipalBwrapPins(roPrincipal, runDir, brandNewWorkdir, true, hostEnv)
	if err != nil {
		t.Fatalf("PreparePrincipalBwrapPins: %v", err)
	}
	pinnedArgs := strings.Join(driver.BuildBwrapArgs(driver.SandboxConfig{
		AlexHome:           root,
		NodeID:             "n1",
		HubRef:             "default",
		RunDir:             runDir,
		PrincipalStateDir:  roPrincipal,
		PrincipalPinMounts: pins,
		ReadOnly:           true,
	}, "/bin/true", nil), " ")
	for _, want := range []string{
		"--ro-bind " + filepath.Join(hostCodex, "config.toml") + " " + filepath.Join(roPrincipal, "codex", "config.toml"),
		"--ro-bind " + filepath.Join(hostCodex, "auth.json") + " " + filepath.Join(roPrincipal, "codex", "auth.json"),
		"--ro-bind " + filepath.Join(hostClaude, "settings.json") + " " + filepath.Join(roPrincipal, "claude", "settings.json"),
		"--ro-bind /dev/null " + filepath.Join(roPrincipal, "codex", "AGENTS.md"),
		"--ro-bind /dev/null " + filepath.Join(roPrincipal, "codex", "AGENTS.override.md"),
		"--ro-bind /dev/null " + filepath.Join(roPrincipal, "codex", "GEMINI.md"),
		"--ro-bind /dev/null " + filepath.Join(roPrincipal, "claude", "CLAUDE.md"),
		"--bind " + filepath.Join(roPrincipal, "claude", "projects") + " " + filepath.Join(roPrincipal, "claude", "projects"),
	} {
		if !strings.Contains(pinnedArgs, want) {
			t.Fatalf("P1-1/P1-A regression: bwrap args missing expected pin %q in:\n%s", want, pinnedArgs)
		}
	}
	// Verify brand-new workdir memory directory was pre-created and ro-bound to empty-dir.
	emptyDir := filepath.Join(runDir, "pins", "empty-dir")
	if !strings.Contains(pinnedArgs, "--ro-bind "+emptyDir+" "+filepath.Join(roPrincipal, "claude", "projects")+"/") ||
		!strings.Contains(pinnedArgs, "/memory") {
		t.Fatalf("P1-1 regression: bwrap args missing pre-created brand-new workdir memory ro-bind:\n%s", pinnedArgs)
	}
	if strings.Contains(pinnedArgs, hostVictimMem) {
		t.Fatalf("P0-1 regression: pinned bwrap args must never reference hostVictimMem:\n%s", pinnedArgs)
	}

	// P1-A regression: even when host lacks settings.json / config.toml, PreparePrincipalBwrapPins
	// MUST still create placeholders and pin them read-only (empty-obj.json / /dev/null) and sanitize
	// cleans AGENTS.override.md and agy_home/.gemini/GEMINI.md.
	emptyHostClaude := filepath.Join(root, "empty-host-claude")
	emptyHostCodex := filepath.Join(root, "empty-host-codex")
	if err := os.MkdirAll(emptyHostClaude, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(emptyHostCodex, 0o700); err != nil {
		t.Fatal(err)
	}
	p1aPrincipal := filepath.Join(root, "nodes", "n1", "hubs", "default", "principals", "default", "owner", "m1", "a2", "ro")
	for _, d := range []string{
		filepath.Join(p1aPrincipal, "codex"),
		filepath.Join(p1aPrincipal, "claude"),
		filepath.Join(p1aPrincipal, "agy_home", ".gemini"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(p1aPrincipal, "codex", "AGENTS.override.md"), []byte("override-inject"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p1aPrincipal, "agy_home", ".gemini", "GEMINI.md"), []byte("gemini-inject"), 0o600); err != nil {
		t.Fatal(err)
	}
	driver.SanitizePrincipalStateDir(p1aPrincipal, true)
	for _, gone := range []string{
		filepath.Join(p1aPrincipal, "codex", "AGENTS.override.md"),
		filepath.Join(p1aPrincipal, "agy_home", ".gemini", "GEMINI.md"),
	} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("P1-A/P2-3 regression: expected %s sanitized away, stat err=%v", gone, err)
		}
	}
	p1aPins, err := driver.PreparePrincipalBwrapPins(
		p1aPrincipal,
		runDir,
		brandNewWorkdir,
		true,
		[]string{"CLAUDE_CONFIG_DIR=" + emptyHostClaude, "CODEX_HOME=" + emptyHostCodex},
	)
	if err != nil {
		t.Fatalf("PreparePrincipalBwrapPins missing host configs: %v", err)
	}
	p1aArgs := strings.Join(driver.BuildBwrapArgs(driver.SandboxConfig{
		AlexHome:           root,
		NodeID:             "n1",
		HubRef:             "default",
		RunDir:             runDir,
		PrincipalStateDir:  p1aPrincipal,
		PrincipalPinMounts: p1aPins,
		ReadOnly:           true,
	}, "/bin/true", nil), " ")
	emptyObj := filepath.Join(runDir, "pins", "empty-obj.json")
	for _, want := range []string{
		"--ro-bind " + emptyObj + " " + filepath.Join(p1aPrincipal, "claude", "settings.json"),
		"--ro-bind /dev/null " + filepath.Join(p1aPrincipal, "codex", "config.toml"),
		"--ro-bind /dev/null " + filepath.Join(p1aPrincipal, "codex", "AGENTS.override.md"),
	} {
		if !strings.Contains(p1aArgs, want) {
			t.Fatalf("P1-A regression: missing fallback pin %q when host config absent:\n%s", want, p1aArgs)
		}
	}
}
