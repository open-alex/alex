package node

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// tellsHowItStarts answers as claude and notes what it was started with, one word a
// line, then what the files it was handed say, and where its own settings are.
const tellsHowItStarts = `#!/bin/sh
for word; do
	[ "$word" = -- ] && break
	case $last in
	--permission-mode) mode=$word ;;
	--append-system-prompt-file) told=$(cat "$word") word=FILE ;;
	--mcp-config|--settings) word=FILE ;;
	esac
	last=$word
	echo "$word"
done >'OUT/args'
printf '%s' "$told" >'OUT/told'
echo "$HOME $CLAUDE_CONFIG_DIR" >'OUT/home'
cat >/dev/null
echo '{"type":"system","subtype":"init","session_id":"native","permissionMode":"'$mode'"}'
echo '{"type":"result","result":"好了"}'
`

// seenIn is where a turn that can write leaves what the owner only wants to look at.
var seenIn = regexp.MustCompile(`--add-dir \S+/(conversations|work)/\S+`)

type claudeStart struct{ args, told, home, says string }

// startsClaude has a device that is given a grant run one turn. Nothing but the
// program itself is a stand-in.
func startsClaude(t *testing.T, grant *protocol.WorkspaceGrant, p protocol.DispatchCommandParams) claudeStart {
	t.Helper()
	out := t.TempDir()
	cli := filepath.Join(out, "claude")
	if err := testprog.WriteFile(cli, []byte(strings.ReplaceAll(tellsHowItStarts, "OUT", out)), 0o700); err != nil {
		t.Fatal(err)
	}
	_, h := connectClaude(t, t.Context(), cli, "/bin/alex", func(d *Daemon) { d.grant = grant })
	p.CommandID, p.SessionID, p.Harness, p.UserPrompt = "cmd", "ses", domain.HarnessCC, "干活"
	p.ThreadID = domain.ThreadID(filepath.Base(t.Name()))
	h.send(protocol.MethodDispatchCommand, p)
	var got claudeStart
	h.wait("the end of the turn", func(m protocol.WireMessage) bool {
		text := string(m.Params)
		if at := strings.Index(text, `"permission_mode":"`); at >= 0 {
			got.says, _, _ = strings.Cut(text[at+len(`"permission_mode":"`):], `"`)
		}
		if strings.Contains(text, protocol.EventSessionError) {
			got.told = text
			return true
		}
		return strings.Contains(text, protocol.EventSessionCompleted)
	})
	for name, to := range map[string]*string{"args": &got.args, "told": &got.told, "home": &got.home} {
		if raw, err := os.ReadFile(filepath.Join(out, name)); err == nil {
			*to = strings.TrimSpace(string(raw))
		}
	}
	got.args = seenIn.ReplaceAllString(strings.Join(strings.Fields(got.args), " "), "--add-dir SEEN")
	return got
}

// Without the owner's word about Claude the device goes by its directories, and
// what Claude is started with there is written out so that nothing moves it. With
// it his own turns are those of a device without any grant, to the letter.
func TestClaudeWhereTheOwnerDoesNotRestrictIt(t *testing.T) {
	own := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", own)
	g := testGrants(t)["hosted"]
	sh(t, g.Work, "git init -q; git init -q app")
	loose := *g
	loose.ClaudeUnrestricted, loose.FullAccess = true, true
	const (
		begins = "-p --output-format=stream-json --verbose --include-partial-messages "
		held   = begins + "--strict-mcp-config --system-prompt-snapshot=off "
		alex   = " --mcp-config FILE --allowedTools mcp__alex__*"
		asks   = alex + " --permission-prompt-tool mcp__owner__approve --disallowedTools AskUserQuestion,EnterPlanMode,ExitPlanMode --settings FILE"
		seen   = " --add-dir SEEN"
		free   = begins + "--system-prompt-snapshot=on --permission-mode "
	)
	managed := regexp.MustCompile(`^\S+/managed/\w+ \S+/managed/\w+/state$`)
	digest := protocol.SkillDigest(nil)
	for _, c := range []struct {
		name  string
		mode  domain.PermissionMode
		by    string
		cwd   string
		hub   string // what it sends for a home of its own
		held  string // how it starts under the grant, and with the word in it
		loose string
	}{
		{"asks first", domain.PermDefault, "owner", g.Checkout, digest, held + "--restricted --tools Read,Glob,Grep,Edit,Write --permission-mode acceptEdits" + seen + alex, ""},
		{"by itself", domain.PermAuto, "owner", g.Checkout, digest, held + "--restricted --tools Read,Glob,Grep,Edit,Write --permission-mode acceptEdits" + seen + alex, ""},
		{"only looks", domain.PermPlan, "owner", g.Checkout, digest, held + "--restricted --tools Read,Glob,Grep --permission-mode plan" + alex, ""},
		{"elsewhere", domain.PermAuto, "owner", g.Work, digest, held + "--append-system-prompt-file FILE --restricted --tools Read,Glob,Grep --permission-mode default" + alex, ""},

		{"his, asks first", domain.PermDefault, "owner", g.Checkout, "", "", free + "default" + seen + " --strict-mcp-config" + asks},
		{"his, by itself", domain.PermAuto, "owner", g.Checkout, "", "", free + "auto" + seen + " --strict-mcp-config" + asks},
		{"his, only looks", domain.PermPlan, "owner", g.Checkout, "", "", free + "plan --strict-mcp-config" + alex},
		{"his, elsewhere", domain.PermAuto, "owner", g.Work, "", "", free + "auto" + seen + " --strict-mcp-config" + asks},
		{"for a task of his", domain.PermAuto, "task", g.Checkout, "", "", free + "auto" + seen + " --strict-mcp-config" + asks},
		{"his, in full access", domain.PermBypass, "owner", g.Checkout, "", "", free + "bypassPermissions" + seen + " --strict-mcp-config" + alex + " --settings FILE"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := protocol.DispatchCommandParams{By: c.by, PermissionMode: c.mode, CWD: c.cwd, ScopeRoots: []string{c.cwd}, SkillDigest: c.hub}
			if c.held != "" {
				before := startsClaude(t, g, p)
				if before.args != c.held || !managed.MatchString(before.home) || before.says != "" || strings.HasPrefix(before.told, "[这里只能读]") != (c.cwd == g.Work) {
					t.Errorf("under a grant it starts with\n%s\nwant\n%s\nin %s, says %q and was told %q", before.args, c.held, before.home, before.says, before.told)
				}
				// From a Hub that does not know of the word, and for somebody nobody vouches for.
				for _, by := range []string{c.by, "", "outsider"} {
					p.By = by
					if now := startsClaude(t, &loose, p); now.args != before.args || now.told != before.told || !managed.MatchString(now.home) || now.says != "" {
						t.Errorf("for %q it starts with\n%s\nwant\n%s\nin %s", by, now.args, before.args, now.home)
					}
				}
				return
			}
			want := startsClaude(t, nil, p)
			if want.args != c.loose || want.home != os.Getenv("HOME")+" "+own || want.says != string(c.mode) {
				t.Errorf("without a grant it starts with\n%s\nwant\n%s\nin %s and says %q", want.args, c.loose, want.home, want.says)
			}
			if got := startsClaude(t, &loose, p); got != want {
				t.Errorf("it starts with\n%+v\nwant\n%+v", got, want)
			}
		})
	}

	// What the word does not reach.
	if got := startsClaude(t, &loose, protocol.DispatchCommandParams{PermissionMode: domain.PermAuto, CWD: g.Checkout, ScopeRoots: []string{g.Checkout}}); !strings.Contains(got.args, "--restricted --tools Read,Glob,Grep,Edit,Write") {
		t.Errorf("for nobody known it starts with %s", got.args)
	}
	onlyClaude, onlyFull := *g, *g
	onlyClaude.ClaudeUnrestricted, onlyFull.FullAccess = true, true
	const noFull = "这台设备限定了目录，不能用「完全放开」"
	for name, c := range map[string]struct {
		grant *protocol.WorkspaceGrant
		by    string
		mode  domain.PermissionMode
		cwd   string
		want  string
	}{
		"full access, which takes a word of its own": {&onlyClaude, "owner", domain.PermBypass, g.Checkout, noFull},
		"full access for nobody known":               {&loose, "", domain.PermBypass, g.Checkout, noFull},
		"a directory out of them":                    {&loose, "owner", domain.PermAuto, own, "这个目录不在这台设备限定的范围里"},
	} {
		if got := startsClaude(t, c.grant, protocol.DispatchCommandParams{By: c.by, PermissionMode: c.mode, CWD: c.cwd, ScopeRoots: []string{c.cwd}}); got.args != "" || !strings.Contains(got.told, c.want) {
			t.Errorf("%s: started with %q, says %q", name, got.args, got.told)
		}
	}
	if got := startsClaude(t, &onlyFull, protocol.DispatchCommandParams{By: "owner", PermissionMode: domain.PermAuto, CWD: g.Checkout, ScopeRoots: []string{g.Checkout}}); !strings.Contains(got.args, "--restricted") {
		t.Errorf("full access says nothing of the other tiers, and by itself it starts with %s", got.args)
	}
}

// What else on the device goes by its directories: whether a turn may go on by itself
// once the device is back, and what Claude is told of the place it works in.
func TestWhatClaudeIsToldWhereNothingRestrictsIt(t *testing.T) {
	d, _ := connectStandIn(t, t.Context(), "exit 0")
	d.grant = testGrants(t)["claude"]
	repo := d.grant.Checkout
	sh(t, repo, "git init -q; git -c user.name=t -c user.email=t@t commit -q --allow-empty -m start")
	held := protocol.DispatchCommandParams{By: protocol.ByOwner, Harness: domain.HarnessCC, PermissionMode: domain.PermAuto, CWD: repo, ObserveRepo: repo, SkillDigest: protocol.SkillDigest(nil)}
	free, looks := held, held
	free.SkillDigest, looks.SkillDigest, looks.PermissionMode = "", "", domain.PermPlan
	for what, c := range map[string]struct {
		p    protocol.DispatchCommandParams
		want bool
	}{"kept to files": {held, true}, "may have run anything": {free, false}, "only looked": {looks, true}} {
		if got := d.checkpoint(t.Context(), c.p, repo); (got != "") != c.want {
			t.Errorf("%s: goes on by itself: %v", what, got != "")
		}
	}
	const makes = "做出来的文件放在这里"
	at := filepath.Join(d.ownRoot(), "thr")
	if held, free := d.aboutOwnDir(held, at), d.aboutOwnDir(free, at); strings.Contains(held, makes) || !strings.Contains(free, makes) || !strings.Contains(free, d.grant.Work) {
		t.Errorf("told %q, and where nothing restricts it %q", held, free)
	}
}
