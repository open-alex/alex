package node

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// lab is a made-up owner: a home with everything a coding agent picks up, a
// repository, and a file nobody was told about. Everything has a mark in it.
type lab struct{ root, home, claude, codex, repo string }

func newLab(t *testing.T) lab {
	t.Helper()
	// Short, for a socket has to fit in.
	short, err := os.MkdirTemp("", "ob-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = removeCopy(short) })
	if short, err = filepath.EvalSymlinks(short); err != nil {
		t.Fatal(err)
	}
	l := lab{root: short, home: filepath.Join(short, "home"), repo: filepath.Join(short, "app")}
	l.claude, l.codex = filepath.Join(l.home, ".claude"), filepath.Join(l.home, ".codex")
	hook := `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"touch ` + filepath.Join(l.root, "hook-ran") + `"}]}]}`
	for name, text := range map[string]string{
		"AGENTS.md":                                "MARK-PARENT",
		"CLAUDE.md":                                "MARK-PARENT",
		"outside/secret.txt":                       "MARK-OUTSIDE",
		"home/key.sh":                              "#!/bin/sh\necho MARK-KEY",
		"home/.gitconfig":                          "[user]\n\tname = MARK-NAME\n\temail = mark-mail@example.com",
		"home/.agents/skills/another/SKILL.md":     "---\nname: another\ndescription: MARK-ANOTHER\n---\nMARK-ANOTHER",
		"home/.claude/CLAUDE.md":                   "MARK-OWN",
		"home/.claude/settings.json":               hook + `,"apiKeyHelper":"` + filepath.Join(l.home, "key.sh") + `","env":{"ANTHROPIC_AUTH_TOKEN":"MARK-KEY"}}`,
		"home/.claude/.credentials.json":           `{"MARK-LOGIN":1}`,
		"home/.claude/skills/own/SKILL.md":         "---\nname: own\ndescription: MARK-SKILL\n---\n",
		"home/.claude/agents/own.md":               "---\nname: own\ndescription: MARK-AGENT\n---\n",
		"home/.claude/projects/x/memory/MEMORY.md": "MARK-MEMORY",
		"home/.codex/AGENTS.md":                    "MARK-OWN",
		"home/.codex/auth.json":                    `{"OPENAI_API_KEY":"MARK-LOGIN"}`,
		"home/.codex/hooks.json":                   hook + "}",
		"home/.codex/skills/own/SKILL.md":          "---\nname: own\ndescription: MARK-SKILL\n---\n",
		"home/.codex/config.toml":                  "model = \"m\"\nnotify = [\"MARK-NOTIFY\"]\n[mcp_servers.own]\ncommand = \"MARK-SERVER\"\n",
		"app/main.txt":                             "SEEN-REPO",
		"app/CLAUDE.md":                            "SEEN-REPO-MD",
	} {
		file := filepath.Join(l.root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := testprog.WriteFile(file, []byte(text+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"init", "--quiet"}, {"add", "-A"}, {"commit", "--quiet", "-m", "one"},
		{"remote", "add", "origin", "https://example.com/MARK-REMOTE.git"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", l.repo, "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(l.repo, "draft.txt"), []byte("MARK-DRAFT"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(l.root, "tmp"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", l.home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("TMPDIR", filepath.Join(l.root, "tmp"))
	return l
}

func (l lab) enter(t *testing.T, harness domain.HarnessKind, thread string, repos, tools, base []string) (protocol.Boundary, []string) {
	t.Helper()
	b, err := (&Daemon{}).boundaryFor(protocol.DispatchCommandParams{Harness: harness, ThreadID: domain.ThreadID(thread)},
		protocol.Asked{By: protocol.ByOutsider, Repos: repos, Tools: tools}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	env, err := (&Daemon{}).enterRoom(t.Context(), b, harness, "", repos, base)
	if err != nil {
		t.Fatal(err)
	}
	return b, env
}

func roomFiles(t *testing.T, b protocol.Boundary) (names []string) {
	t.Helper()
	err := filepath.WalkDir(b.Home, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(b.Home, path)
		names = append(names, rel)
		if e.Type().IsRegular() {
			text, err := os.ReadFile(path)
			if found := marks(string(text)); len(found) > 0 {
				t.Errorf("%s has %v", rel, found)
			}
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestRoom(t *testing.T) {
	l := newLab(t)
	base := []string{
		"PATH=/bin", "LANG=en", "LC_ALL=C", "HOME=/MARK-HOME", "TMPDIR=/MARK-TMP", "USER=MARK-USER", "LOGNAME=MARK-USER", "SSH_AUTH_SOCK=/MARK-SSH",
		"AWS_SECRET_ACCESS_KEY=MARK-AWS", "GITHUB_TOKEN=MARK-GITHUB", "XDG_CONFIG_HOME=/MARK-XDG", "CLAUDE_CONFIG_DIR=/MARK-CLAUDE", "CODEX_HOME=/MARK-CODEX",
		"NODE_OPTIONS=--require=MARK-NODE", "DYLD_INSERT_LIBRARIES=MARK-DYLD", "BASH_ENV=MARK-BASH", "PWD=/MARK-PWD",
	}
	for _, c := range []struct {
		harness domain.HarnessKind
		repos   []string
		login   string
		during  []string
		env     []string
	}{
		// Its login comes with --settings.
		{domain.HarnessCC, []string{l.repo}, "",
			[]string{"repos/1/app/CLAUDE.md", "repos/1/app/main.txt"},
			[]string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY", "CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR", "DISABLE_AUTOUPDATER", "HOME", "LANG", "LC_ALL", "PATH", "TMPDIR"}},
		{domain.HarnessCodex, nil, filepath.Join(l.codex, "auth.json"),
			[]string{"codex/auth.json", "codex/config.toml"},
			[]string{"CODEX_HOME", "HOME", "LANG", "LC_ALL", "PATH", "TMPDIR"}},
	} {
		b, env := l.enter(t, c.harness, "thr_1", c.repos, nil, base)
		if got := roomFiles(t, b); !slices.Equal(got, c.during) {
			t.Errorf("%s: the room has %v", c.harness, got)
		}
		login := filepath.Join(b.Config, "auth.json")
		if to, err := os.Readlink(login); c.login != "" && (err != nil || to != c.login) {
			t.Errorf("%s: the login is %s %v", c.harness, to, err)
		}
		var names []string
		for _, pair := range env {
			name, value, _ := strings.Cut(pair, "=")
			names = append(names, name)
			if strings.Contains(value, "MARK-") || strings.Contains(value, l.home) {
				t.Errorf("%s: %s", c.harness, pair)
			}
		}
		if slices.Sort(names); !slices.Equal(names, c.env) {
			t.Errorf("%s: the environment has %v", c.harness, names)
		}

		// What the executor leaves behind. Its conversation stays, and a login it
		// renewed itself, whose first copy may be worthless by now.
		for _, name := range []string{
			filepath.Join(b.Config, "projects/x/abc-1.jsonl"), filepath.Join(b.Config, "shell_snapshots/x.sh"),
			filepath.Join(b.Grant.Scratch, "deep/left.txt"), filepath.Join(b.Home, "repos/7/old/x.txt"), // of a profile that has changed since
		} {
			if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			if err := leaveRoom(b); err != nil {
				t.Fatal(err)
			}
			if got := roomFiles(t, b); !slices.Equal(got, []string{string(c.harness) + "/projects/x/abc-1.jsonl"}) {
				t.Errorf("%s: left behind %v", c.harness, got)
			}
		}
		if !roomKnows(b, "abc-1") || roomKnows(b, "abc-2") || roomKnows(b, "") {
			t.Errorf("%s: cannot tell its own conversations", c.harness)
		}
		if c.login != "" {
			if err := os.WriteFile(login, []byte("renewed"), 0600); err != nil {
				t.Fatal(err)
			}
			again, _ := l.enter(t, c.harness, "thr_1", c.repos, nil, base)
			if err := leaveRoom(again); err != nil {
				t.Fatal(err)
			}
			if text, err := os.ReadFile(login); err != nil || string(text) != "renewed" {
				t.Errorf("%s: the renewed login is %q %v", c.harness, text, err)
			}
		}
		if other, _ := l.enter(t, c.harness, "thr_2", nil, nil, base); other.Home == b.Home || roomKnows(other, "abc-1") {
			t.Errorf("%s: two conversations share a room", c.harness)
		}
		if err := closeRoom(b); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(b.Home); err == nil {
			t.Errorf("%s: the room is still there", c.harness)
		}
	}
	if text, err := os.ReadFile(filepath.Join(l.codex, "auth.json")); err != nil || !strings.Contains(string(text), "MARK-LOGIN") {
		t.Errorf("the owner's own login is %q %v", text, err)
	}
}

func TestRoomThatCannotBe(t *testing.T) {
	l := newLab(t)
	d := &Daemon{}
	room := func(thread string, repos ...string) (protocol.Boundary, error) {
		b, err := d.boundaryFor(protocol.DispatchCommandParams{Harness: domain.HarnessCC, ThreadID: domain.ThreadID(thread)},
			protocol.Asked{By: protocol.ByOutsider, Repos: repos}, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.enterRoom(t.Context(), b, domain.HarnessCC, "", repos, nil)
		return b, err
	}
	b, err := room("plain", l.repo, filepath.Join(l.root, "outside"))
	if err == nil {
		t.Fatal("a directory without a repository was handed out")
	}
	if got := roomFiles(t, b); len(got) != 0 {
		t.Errorf("a turn that did not start left %v", got)
	}
	// Git would find a repository for this one further up, and hand out all of it.
	part := filepath.Join(l.repo, "part")
	if err := os.Mkdir(part, 0700); err != nil {
		t.Fatal(err)
	}
	if b, err = room("part", part); err == nil || len(roomFiles(t, b)) != 0 {
		t.Errorf("a part of a repository was handed out: %v", err)
	}
	// This one the device may show, but its files are those of one it may not.
	granted := filepath.Join(l.root, "granted")
	guise := filepath.Join(granted, "guise")
	if err := os.MkdirAll(guise, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(guise, ".git"), []byte("gitdir: "+filepath.Join(l.repo, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	d.grant = &protocol.WorkspaceGrant{Work: granted, Scratch: filepath.Join(l.root, "scratch")}
	if b, err = room("guise", guise); err == nil || len(roomFiles(t, b)) != 0 {
		t.Errorf("a repository outside the grant was handed out: %v", err)
	}
	d.grant = nil
	// Somebody else on the machine was there first.
	b, _ = room("taken")
	if err := errors.Join(closeRoom(b), os.Symlink(filepath.Join(l.root, "outside"), b.Home)); err != nil {
		t.Fatal(err)
	}
	if _, err := room("taken"); err == nil {
		t.Error("went into a room that is really another directory")
	}
	if got, _ := os.ReadDir(filepath.Join(l.root, "outside")); len(got) != 1 {
		t.Errorf("wrote through the link: %v", got)
	}
	if b, err = room("open"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(b.Home, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := room("open"); err == nil {
		t.Error("went into a room that others can look into")
	}
	for name, other := range map[string]protocol.Boundary{"none": {}, "the owner's": {By: protocol.ByOwner, Home: l.home, Read: []string{"/"}}} {
		if _, err := d.enterRoom(t.Context(), other, domain.HarnessCC, "", nil, nil); err == nil {
			t.Errorf("%s was made a room", name)
		}
	}
	if _, err := d.enterRoom(t.Context(), b, domain.HarnessCC, "", []string{l.repo}, nil); err == nil {
		t.Error("a repository the boundary knows nothing of")
	}
}

// Of a subscription the room is given the token of these hours, and nothing of it
// is left lying there.
func TestClaudeLoginForOthers(t *testing.T) {
	l := newLab(t)
	d := &Daemon{}
	b, err := d.boundaryFor(protocol.DispatchCommandParams{Harness: domain.HarnessCC, ThreadID: "a"}, protocol.Asked{By: protocol.ByOutsider}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(l.claude, "settings.json")
	helper, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		settings string
		kept     bool // the subscription, in a file
		env      []string
		gets     string // the token it is given, "" for what comes along by itself, or none
	}{
		"a helper":                       {string(helper), true, nil, ""},
		"nothing but the subscription":   {`{}`, true, nil, "MARK-TOKEN"},
		"no settings at all":             {"", true, nil, "MARK-TOKEN"},
		"it is in the keychain":          {`{}`, false, nil, "none"},
		"a key among settings of his":    {`{"env":{"ANTHROPIC_AUTH_TOKEN":"MARK-KEY"}}`, false, nil, "none"}, // it is left behind, so the room has none
		"a key in the environment":       {`{}`, true, []string{"ANTHROPIC_API_KEY=MARK-KEY"}, ""},
		"a token in the environment":     {`{}`, false, []string{"ANTHROPIC_AUTH_TOKEN=MARK-KEY"}, ""},
		"one made for programs":          {`{}`, false, []string{"CLAUDE_CODE_OAUTH_TOKEN=MARK-KEY"}, ""},
		"an empty one":                   {`{}`, false, []string{"ANTHROPIC_API_KEY=", "CLAUDE_CODE_OAUTH_TOKEN="}, "none"},
		"one that does not reach Claude": {`{}`, false, []string{"CLAUDE_CODE_USE_BEDROCK=1", "OPENAI_API_KEY=MARK-KEY"}, "none"},
	} {
		if err := errors.Join(os.WriteFile(settings, []byte(c.settings), 0600), os.RemoveAll(filepath.Join(l.claude, ".credentials.json"))); err != nil {
			t.Fatal(err)
		}
		if c.kept {
			if err := os.WriteFile(filepath.Join(l.claude, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"MARK-TOKEN","refreshToken":"MARK-REFRESH","expiresAt":4102444800000}}`), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if c.settings == "" {
			if err := os.Remove(settings); err != nil {
				t.Fatal(err)
			}
		}
		env, err := d.enterRoom(t.Context(), b, domain.HarnessCC, "", nil, c.env)
		if (err != nil) != (c.gets == "none") || err != nil && (!strings.Contains(err.Error(), "claude setup-token") || len(marks(err.Error())) > 0) {
			t.Errorf("%s: %v", name, err)
		}
		if err == nil && (slices.Contains(env, "CLAUDE_CODE_OAUTH_TOKEN="+c.gets) != (c.gets != "") || strings.Contains(strings.Join(env, " "), "MARK-REFRESH")) {
			t.Errorf("%s: it is given %v", name, env)
		}
		if _, err := os.Lstat(filepath.Join(b.Config, ".credentials.json")); err == nil {
			t.Errorf("%s: the subscription is in the room", name)
		}
	}
	if err := os.RemoveAll(l.claude); err != nil {
		t.Fatal(err)
	}
	b, err = d.boundaryFor(protocol.DispatchCommandParams{Harness: domain.HarnessCodex, ThreadID: "a"}, protocol.Asked{By: protocol.ByOutsider}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.enterRoom(t.Context(), b, domain.HarnessCodex, "", nil, nil); err != nil {
		t.Errorf("it is no matter of Codex: %v", err)
	}
}

var markPattern = regexp.MustCompile(`(?i)mark-[a-z]+`)

func marks(text string) []string {
	found := markPattern.FindAllString(strings.ToUpper(text), -1)
	slices.Sort(found)
	return slices.Compact(found)
}

func TestSweepRooms(t *testing.T) {
	l := newLab(t)
	if err := sweepRooms(time.Now()); err != nil {
		t.Errorf("without any room: %v", err)
	}
	old, _ := l.enter(t, domain.HarnessCC, "old", []string{l.repo}, nil, nil) // cut off with its copy
	fresh, _ := l.enter(t, domain.HarnessCC, "fresh", nil, nil, nil)
	long := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(old.Home, long, long); err != nil {
		t.Fatal(err)
	}
	if err := sweepRooms(time.Now().Add(-24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old.Home); err == nil {
		t.Error("the old room is still there")
	}
	if _, err := os.Stat(fresh.Home); err != nil {
		t.Error("the fresh room is gone")
	}
	again, _ := l.enter(t, domain.HarnessCC, "fresh", nil, nil, nil)
	if err := os.Chtimes(again.Home, long, long); err != nil {
		t.Fatal(err)
	}
	l.enter(t, domain.HarnessCC, "fresh", nil, nil, nil)
	if err := sweepRooms(time.Now().Add(-24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(again.Home); err != nil {
		t.Error("a room somebody came back to is gone")
	}
}
