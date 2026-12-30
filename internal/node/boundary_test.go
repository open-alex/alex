package node

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const askedThread = domain.ThreadID("thr_1")

var (
	allModes     = []domain.PermissionMode{domain.PermDefault, domain.PermAuto, domain.PermPlan, domain.PermBypass, "", "accept_edits", "whatever"}
	allHarnesses = []domain.HarnessKind{domain.HarnessCC, domain.HarnessCodex, domain.HarnessAgy, domain.HarnessPi, "other"}
)

// limits says in a line what a boundary lets a turn do, paths by their role.
func limits(t *testing.T, d *Daemon, b protocol.Boundary, err error) string {
	t.Helper()
	if err != nil {
		if !slices.Equal([]string{b.By, b.Home}, []string{"", ""}) || b.Own || len(b.Read)+len(b.Write)+len(b.Tools)+len(b.Alex)+len(b.Env) != 0 || b.Commands || b.Asks || b.Network != "" {
			t.Errorf("a refusal came with something allowed: %+v", b)
		}
		return "refused"
	}
	names := []string{b.Home, "home", "/", "all", b.Work, "room"}
	if d.grant != nil {
		names = append(names, d.grant.Work, "work", d.grant.Scratch, "scratch", d.grant.Checkout, "checkout")
		for _, p := range d.grant.ReadOnly {
			names = append(names, p, "shared")
		}
	}
	role := func(paths []string) string {
		var out []string
		for _, p := range paths {
			for i := 0; i < len(names); i += 2 {
				if p == names[i] && p != "" {
					p = names[i+1]
					break
				}
			}
			out = append(out, p)
		}
		return strings.Join(out, ",")
	}
	env := "strict"
	if b.Own {
		env = "own"
	}
	parts := []string{env, string(b.Mode), "r:" + role(b.Read), "w:" + role(b.Write), "tools:" + strings.Join(b.Tools, ","), "alex:" + strings.Join(b.Alex, ",")}
	if b.Network != "" {
		parts = append(parts, "net:"+b.Network)
	}
	if b.Commands {
		parts = append(parts, "commands")
	}
	if b.Asks {
		parts = append(parts, "asks")
	}
	return strings.Join(parts, " ")
}

func testGrants(t *testing.T) map[string]*protocol.WorkspaceGrant {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g := protocol.WorkspaceGrant{Work: filepath.Join(root, "work"), Scratch: filepath.Join(root, "scratch"), ReadOnly: []string{filepath.Join(root, "shared")}}
	hosted := g
	hosted.Checkout, hosted.Verification = filepath.Join(g.Work, "app"), "go-test"
	for _, dir := range []string{hosted.Checkout, g.Scratch, g.ReadOnly[0]} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	loopback, network, claude, full := hosted, hosted, hosted, hosted
	loopback.Loopback, network.ChatNetwork, claude.ClaudeUnrestricted, full.FullAccess = true, true, true, true
	return map[string]*protocol.WorkspaceGrant{"none": nil, "plain": &g, "hosted": &hosted, "loopback": &loopback, "network": &network, "claude": &claude, "full": &full}
}

// Which of the three limits applies: "own" is the owner's own environment,
// "grant" what the file on the device allows, "room" the one for outsiders.
func TestWhoseLimits(t *testing.T) {
	cfg := DaemonConfig{NodeDir: t.TempDir()}
	grants := testGrants(t)
	for _, c := range []struct {
		by                  string
		hosted              bool
		none, grant, spared string // no grant, a grant, a grant that leaves the owner's conversations out
	}{
		{"owner", false, "own", "grant", "own"},
		{"owner", true, "own", "grant", "grant"},
		{"task", false, "own", "grant", "grant"},
		{"task", true, "own", "grant", "grant"},
		{"outsider", false, "room", "room", "room"},
		{"outsider", true, "room", "room", "room"},
		{"", false, "room", "room", "room"},
		{"", true, "room", "room", "room"},
		{"Owner", false, "room", "room", "room"},
		{"owner ", false, "room", "room", "room"},
		{"mission", true, "room", "room", "room"},
	} {
		for name, g := range grants {
			for _, ownerChat := range []bool{false, true} {
				d := &Daemon{grant: g, cfg: cfg}
				p := protocol.DispatchCommandParams{Harness: domain.HarnessCC, SessionID: "ses_1", ThreadID: askedThread, CWD: "."}
				if c.hosted && g != nil {
					p.ObserveRepo = g.Checkout
				}
				if c.hosted && p.ObserveRepo == "" {
					p.ObserveRepo = "/somewhere"
				}
				b, err := d.boundaryFor(p, protocol.Asked{By: c.by}, ownerChat, nil)
				if err != nil {
					t.Fatal(err)
				}
				full := p
				full.PermissionMode = domain.PermBypass
				if free, err := d.boundaryFor(full, protocol.Asked{By: c.by}, false, nil); c.none == "own" && (err == nil && free.Own) != (g == nil || g.FullAccess) || c.none != "own" && free.By != protocol.ByOutsider {
					t.Errorf("%q hosted=%t grant=%s in full access: %+v %v", c.by, c.hosted, name, free, err)
				}
				got := map[bool]string{true: "own", false: "grant"}[b.Own]
				if b.By == protocol.ByOutsider {
					got = "room"
				}
				want := map[bool]string{false: c.grant, true: c.spared}[ownerChat]
				if g == nil || g.ClaudeUnrestricted {
					want = c.none
				}
				if got != want || (b.Grant == nil) != (got == "own") {
					t.Errorf("%q hosted=%t grant=%s ownerChat=%t: got %s, want %s", c.by, c.hosted, name, ownerChat, got, want)
				}
			}
		}
	}
}

func TestEveryLimit(t *testing.T) {
	cfg := DaemonConfig{NodeDir: t.TempDir()}
	const (
		look  = "tools:Read,Glob,Grep alex:"
		room  = "strict plan r:room w: " + look
		mute  = "strict plan r:room w: tools: alex:"
		work  = "strict plan r:work w: " + look
		reads = "strict default r:work w: " + look // the mode it was asked for stays, see claudeOnlyReads
		readA = "strict auto r:work w: " + look
		edits = "strict auto r:work w:checkout tools:Read,Glob,Grep,Edit,Write alex:"
		dirs  = " r:work,scratch,shared w:"
		codex = dirs + "work,scratch tools:* alex:* "
		quiet = "strict plan" + dirs + " tools:* alex:* commands asks"
		all   = " r:all w:all tools:* alex:* "
		sees  = " r:all w: tools:* alex:* "
	)
	grants := testGrants(t)
	for _, c := range []struct {
		by, grant string
		harness   domain.HarnessKind
		network   bool // the Hub offers the network, as it does for a conversation without a directory
		want      map[domain.PermissionMode]string
	}{
		{"outsider", "", "cc", true, map[domain.PermissionMode]string{"default": room, "auto": room, "plan": room, "bypass": room}},
		{"outsider", "", "codex", true, map[domain.PermissionMode]string{"default": mute, "auto": mute, "plan": mute, "bypass": mute}},
		{"outsider", "", "agy", true, nil},
		{"outsider", "", "pi", true, nil},

		{"owner", "none", "cc", false, map[domain.PermissionMode]string{
			"default": "own default" + all + "net:open commands asks", "auto": "own auto" + all + "net:open commands asks",
			"plan": "own plan" + sees + "net:open commands", "bypass": "own bypass" + all + "net:open commands"}},
		{"owner", "none", "codex", false, map[domain.PermissionMode]string{
			"default": "own default" + all + "commands asks", "auto": "own auto" + all + "commands asks",
			"plan": "own plan" + sees + "commands asks", "bypass": "own bypass" + all + "net:open commands"}},
		{"owner", "none", "codex", true, map[domain.PermissionMode]string{
			"default": "own default" + all + "commands asks", "auto": "own auto" + all + "net:open commands asks",
			"plan": "own plan" + sees + "commands asks", "bypass": "own bypass" + all + "net:open commands"}},
		{"owner", "none", "agy", false, map[domain.PermissionMode]string{
			"default": "own default r:all w:all tools:* alex: net:open commands", "auto": "own auto r:all w:all tools:* alex: net:open commands",
			"plan": "own plan r:all w: tools:* alex: net:open commands", "bypass": "own bypass r:all w:all tools:* alex: net:open commands"}},
		{"owner", "none", "pi", false, map[domain.PermissionMode]string{
			"default": "own default r: w: tools: alex:", "auto": "own auto r: w: tools: alex:", "plan": "own plan r: w: tools: alex:", "bypass": "own bypass r: w: tools: alex:"}},

		{"owner", "plain", "cc", false, map[domain.PermissionMode]string{"default": reads, "auto": readA, "plan": work}},
		{"owner", "hosted", "cc", false, map[domain.PermissionMode]string{"default": edits, "auto": edits, "plan": work}},
		{"owner", "loopback", "cc", false, map[domain.PermissionMode]string{"default": edits, "auto": edits, "plan": work}},
		{"owner", "network", "cc", true, map[domain.PermissionMode]string{"default": reads, "auto": readA, "plan": work}},
		{"owner", "claude", "cc", false, map[domain.PermissionMode]string{
			"default": "own default" + all + "net:open commands asks", "auto": "own auto" + all + "net:open commands asks",
			"plan": "own plan" + sees + "net:open commands"}},
		{"owner", "plain", "codex", false, map[domain.PermissionMode]string{"default": "strict default" + codex + "commands asks", "auto": "strict auto" + codex + "commands asks", "plan": quiet}},
		{"owner", "plain", "codex", true, map[domain.PermissionMode]string{"default": "strict default" + codex + "commands asks", "auto": "strict auto" + codex + "commands asks", "plan": quiet}},
		{"owner", "hosted", "codex", false, map[domain.PermissionMode]string{"default": "strict default" + codex + "commands asks", "auto": "strict auto" + codex + "commands asks", "plan": quiet}},
		{"owner", "claude", "codex", false, map[domain.PermissionMode]string{"default": "strict default" + codex + "commands asks", "auto": "strict auto" + codex + "commands asks", "plan": quiet}},
		{"owner", "claude", "agy", false, nil},
		{"owner", "loopback", "codex", false, map[domain.PermissionMode]string{"default": "strict default" + codex + "net:loopback commands asks", "auto": "strict auto" + codex + "net:loopback commands asks", "plan": quiet}},
		{"owner", "network", "codex", false, map[domain.PermissionMode]string{"default": "strict default" + codex + "commands asks", "auto": "strict auto" + codex + "commands asks", "plan": quiet}},
		{"owner", "network", "codex", true, map[domain.PermissionMode]string{"default": "strict default" + codex + "net:open commands asks", "auto": "strict auto" + codex + "net:open commands asks", "plan": quiet}},
		{"owner", "hosted", "agy", false, nil},
		{"owner", "hosted", "pi", false, map[domain.PermissionMode]string{"default": "strict default r: w: tools: alex:", "auto": "strict auto r: w: tools: alex:", "plan": "strict plan r: w: tools: alex:"}},
	} {
		sorts := []string{c.grant}
		if c.grant == "" {
			sorts = []string{"none", "plain", "hosted", "loopback", "network", "claude"}
		}
		askers := []string{c.by}
		if c.by == "owner" {
			askers = append(askers, "task") // the same as long as the grant spares nobody
		} else {
			askers = append(askers, "", "whatever")
		}
		for _, sort := range sorts {
			for _, by := range askers {
				for _, mode := range allModes {
					d := &Daemon{grant: grants[sort], cfg: cfg}
					p := protocol.DispatchCommandParams{Harness: c.harness, PermissionMode: mode, SessionID: "ses_1", ThreadID: askedThread, CWD: ".", ScopeRoots: []string{"."}, ChatNetwork: c.network}
					if g := d.grant; g != nil && !c.network && g.Checkout != "" {
						p.CWD, p.ScopeRoots = g.Checkout, []string{g.Checkout}
					}
					b, err := d.boundaryFor(p, protocol.Asked{By: by}, false, nil)
					want := c.want[domain.NormalizePermissionMode(mode)]
					if want == "" {
						want = "refused"
					}
					if mode == "" || mode == "accept_edits" || mode == "whatever" { // not a mode of its own, so it stays off the network
						if c.harness == domain.HarnessCodex {
							want = strings.Replace(want, "net:open ", "", 1)
						}
					}
					if got := limits(t, d, b, err); got != want {
						t.Errorf("%q %s %s %q network=%t:\n got %s\nwant %s", by, sort, c.harness, mode, c.network, got, want)
					}
				}
			}
		}
	}
}

// Whatever else the dispatch says, an outsider's turn gets the same little.
func TestOutsiderNeverGetsMore(t *testing.T) {
	cfg := DaemonConfig{NodeDir: t.TempDir()}
	grants := testGrants(t)
	for _, by := range []string{"outsider", "", "whatever"} {
		for name, g := range grants {
			for _, h := range allHarnesses {
				for _, mode := range allModes {
					for _, network := range []bool{false, true} {
						for _, ownerChat := range []bool{false, true} {
							for _, observe := range []string{"", "/repo"} {
								for _, cwd := range []string{".", "", "/", "/Users", "../.."} {
									d := &Daemon{grant: g, cfg: cfg}
									p := protocol.DispatchCommandParams{Harness: h, PermissionMode: mode, SessionID: "ses_1", ThreadID: askedThread, CWD: cwd, ScopeRoots: []string{cwd}, ChatNetwork: network, ObserveRepo: observe, WorktreeMode: "auto"}
									b, err := d.boundaryFor(p, protocol.Asked{By: by}, ownerChat, nil)
									if h == domain.HarnessCC || h == domain.HarnessCodex {
										if err != nil {
											t.Fatal(err)
										}
										rooms, _ := roomsDir()
										if b.Own || b.Commands || b.Asks || b.Network != "" || len(b.Write) != 0 || len(b.Alex) != 0 || b.Mode != domain.PermPlan ||
											!slices.Equal(b.Read, []string{b.Work}) || filepath.Dir(filepath.Dir(b.Work)) != rooms || b.Grant.Work != b.Work || len(b.Grant.ReadOnly) != 0 || b.Grant.ChatNetwork || b.Grant.Loopback {
											t.Fatalf("%q %s %s %s: %+v", by, name, h, mode, b)
										}
									} else if err == nil {
										t.Fatalf("%s was let in", h)
									}
								}
							}
						}
					}
				}
			}
		}
	}
}

func TestOutsiderLists(t *testing.T) {
	cfg := DaemonConfig{NodeDir: t.TempDir()}
	grants := testGrants(t)
	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(grants["hosted"].Work, "link")
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Fatal(err)
	}
	checkout := grants["hosted"].Checkout
	for name, c := range map[string]struct {
		harness domain.HarnessKind
		grant   string
		asked   protocol.Asked
		read    int // directories, 0 for a refusal
		alex    []string
	}{
		"nothing named":                    {"cc", "none", protocol.Asked{By: "outsider"}, 1, nil},
		"tools":                            {"cc", "none", protocol.Asked{By: "outsider", Tools: []string{"alex_im_search"}}, 1, []string{"alex_im_search"}},
		"tools for Codex":                  {"codex", "none", protocol.Asked{By: "outsider", Tools: []string{"alex_im_search"}}, 1, []string{"alex_im_search"}},
		"every tool at once":               {"cc", "none", protocol.Asked{By: "outsider", Tools: []string{"*"}}, 0, nil},
		"a tool of the executor":           {"cc", "none", protocol.Asked{By: "outsider", Tools: []string{"alex_ping,Bash"}}, 0, nil},
		"a repository":                     {"cc", "none", protocol.Asked{By: "outsider", Repos: []string{checkout}}, 2, nil},
		"two of the same name":             {"cc", "none", protocol.Asked{By: "outsider", Repos: []string{checkout, checkout}}, 3, nil},
		"a repository for Codex":           {"codex", "none", protocol.Asked{By: "outsider", Repos: []string{checkout}}, 0, nil},
		"a repository that is not there":   {"cc", "none", protocol.Asked{By: "outsider", Repos: []string{checkout + "x"}}, 0, nil},
		"a relative one":                   {"cc", "none", protocol.Asked{By: "outsider", Repos: []string{"."}}, 0, nil},
		"one inside the grant":             {"cc", "hosted", protocol.Asked{By: "outsider", Repos: []string{checkout}}, 2, nil},
		"one outside the grant":            {"cc", "hosted", protocol.Asked{By: "outsider", Repos: []string{elsewhere}}, 0, nil},
		"one the grant only seems to have": {"cc", "hosted", protocol.Asked{By: "outsider", Repos: []string{link}}, 0, nil},
		"lists from nobody known":          {"cc", "none", protocol.Asked{By: "guest", Tools: []string{"alex_im_search"}, Repos: []string{checkout}}, 1, nil},
	} {
		d := &Daemon{grant: grants[c.grant], cfg: cfg}
		b, err := d.boundaryFor(protocol.DispatchCommandParams{Harness: c.harness, ThreadID: askedThread, SessionID: "ses_1"}, c.asked, false, nil)
		if (err != nil) != (c.read == 0) || len(b.Read) != c.read || !slices.Equal(b.Alex, c.alex) {
			t.Errorf("%s: %v %+v", name, err, b)
		}
		if len(b.Read) == 3 && b.Read[1] == b.Read[2] {
			t.Errorf("%s: one copy for two", name)
		}
		for _, tool := range []string{"alex_im_search", "alex_kb_write", "alex_fs_write"} {
			if b.MayCall(tool) != slices.Contains(c.alex, tool) {
				t.Errorf("%s: wrong answer for %s", name, tool)
			}
		}
	}
	d := &Daemon{cfg: cfg}
	if _, err := d.boundaryFor(protocol.DispatchCommandParams{Harness: "cc"}, protocol.Asked{By: "outsider"}, false, nil); err == nil {
		t.Error("two conversations without a name would share a room")
	}
	one, _ := d.boundaryFor(protocol.DispatchCommandParams{Harness: "cc", ThreadID: "a", SessionID: "x"}, protocol.Asked{By: "outsider"}, false, nil)
	next, _ := d.boundaryFor(protocol.DispatchCommandParams{Harness: "cc", ThreadID: "a", SessionID: "y"}, protocol.Asked{By: "outsider"}, false, nil)
	two, _ := d.boundaryFor(protocol.DispatchCommandParams{Harness: "cc", ThreadID: "b", SessionID: "x"}, protocol.Asked{By: "outsider"}, false, nil)
	if one.Home != next.Home || one.Home == two.Home {
		t.Error("a room goes with the conversation")
	}
}

func TestEnvironmentThatStays(t *testing.T) {
	base := []string{
		"PATH=/bin", "HOME=/owner", "USER=owner", "LOGNAME=owner", "SHELL=/bin/zsh", "TMPDIR=/owner/tmp", "LANG=C", "LC_ALL=C", "TERM=dumb",
		"HTTPS_PROXY=p", "SSL_CERT_FILE=c", "XDG_CONFIG_HOME=/owner/.config", "ANTHROPIC_API_KEY=a", "ANTHROPIC_BASE_URL=u", "CLAUDE_CONFIG_DIR=/owner/.claude",
		"CLAUDE_CODE_OAUTH_TOKEN=t", "CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD=1", "OPENAI_API_KEY=o", "CODEX_HOME=/owner/.codex", "CODEX_API_KEY=k",
		"GOOGLE_API_KEY=g", "GEMINI_API_KEY=m", "GITHUB_TOKEN=x", "AWS_SECRET_ACCESS_KEY=x", "ALEX_HUB_TOKEN=x", "FEISHU_APP_SECRET=x", "SSH_AUTH_SOCK=/s", "MY_OWN=x",
		"TZ=UTC", "GOPATH=/owner/go", "CARGO_HOME=/owner/.cargo", "npm_config_cache=/owner/.npm",
	}
	names := func(env []string) string {
		var out []string
		for _, pair := range env {
			key, _, _ := strings.Cut(pair, "=")
			out = append(out, key)
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	d := &Daemon{cfg: DaemonConfig{NodeDir: t.TempDir()}}
	at := func(h domain.HarnessKind, by string) protocol.Boundary {
		b, err := d.boundaryFor(protocol.DispatchCommandParams{Harness: h, ThreadID: askedThread, SessionID: "ses_1", SkillDigest: protocol.SkillDigest(nil)}, protocol.Asked{By: by}, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if got, want := names(environ(at("cc", "outsider"), base)), "ANTHROPIC_API_KEY ANTHROPIC_BASE_URL CLAUDE_CODE_OAUTH_TOKEN HTTPS_PROXY LANG LC_ALL PATH SSL_CERT_FILE TERM"; got != want {
		t.Errorf("Claude for an outsider gets %s", got)
	}
	if got, want := names(environ(at("codex", "outsider"), base)), "CODEX_API_KEY HTTPS_PROXY LANG LC_ALL OPENAI_API_KEY PATH SSL_CERT_FILE TERM"; got != want {
		t.Errorf("Codex for an outsider gets %s", got)
	}
	if got, want := names(environ(at("cc", "owner"), base)), names(BuildCleanEnv(base, nil)); got != want {
		t.Errorf("the owner gets %s, want %s", got, want)
	}

	// Under a grant the boundary has to agree with what already starts there.
	personal := t.TempDir()
	t.Setenv("HOME", personal)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	d.grant = testGrants(t)["plain"]
	for h, variable := range map[domain.HarnessKind]string{"cc": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME", "pi": "PI_CODING_AGENT_DIR"} {
		p := protocol.DispatchCommandParams{Harness: h, ThreadID: askedThread, SessionID: "ses_1", SkillDigest: protocol.SkillDigest(nil), CWD: "."}
		b := at(h, "owner")
		var env []string
		var err error
		if h == domain.HarnessCodex {
			env, _, err = d.managedCodex(t.Context(), p, d.grant.Work, BuildCleanEnv(base, nil))
		} else {
			env, err = d.managedText(&p, BuildCleanEnv(base, nil))
		}
		if err != nil || !slices.Contains(env, "HOME="+b.Home) || !slices.Contains(env, variable+"="+b.Config) {
			t.Errorf("%s starts in another home than %s: %v", h, b.Home, err)
		}
		if joined := strings.Join(env, " "); !slices.Contains(env, "TZ=UTC") || strings.Contains(joined, "/owner/go") || strings.Contains(joined, "/owner/.cargo") || strings.Contains(joined, "/owner/.npm") {
			t.Errorf("%s would build in the owner's own directories: %s", h, names(env))
		}
		for _, pair := range environ(b, base) {
			if !slices.Contains(env, pair) {
				t.Errorf("%s starts without %s", h, pair)
			}
		}
	}
}

// In a copy that Alex made, a turn may do what it may do in the checkout itself,
// and leaves that alone.
func TestLimitsInACopy(t *testing.T) {
	g := testGrants(t)["hosted"]
	d := &Daemon{grant: g, cfg: DaemonConfig{NodeDir: t.TempDir()}}
	own := &protocol.OwnCopy{Dir: filepath.Join(d.cfg.NodeDir, "worktrees", "ses_1"), Of: g.Checkout}
	for _, c := range []struct {
		harness             domain.HarnessKind
		mode                domain.PermissionMode
		copied              *protocol.OwnCopy
		read, write, except []string
	}{
		{"cc", domain.PermAuto, nil, []string{g.Work}, nil, nil},
		{"cc", domain.PermAuto, own, []string{g.Work, own.Dir}, []string{own.Dir}, nil},
		{"cc", domain.PermPlan, own, []string{g.Work, own.Dir}, nil, nil},
		{"codex", domain.PermAuto, own, []string{g.Work, g.Scratch, g.ReadOnly[0], own.Dir}, []string{g.Work, g.Scratch, own.Dir}, []string{own.Of}},
		{"codex", domain.PermPlan, own, []string{g.Work, g.Scratch, g.ReadOnly[0], own.Dir}, nil, nil},
	} {
		b, err := d.boundaryFor(protocol.DispatchCommandParams{Harness: c.harness, PermissionMode: c.mode, SessionID: "ses_1", ThreadID: askedThread, CWD: own.Dir}, protocol.Asked{By: protocol.ByOwner}, false, c.copied)
		if err != nil || !slices.Equal(b.Read, c.read) || !slices.Equal(b.Write, c.write) || !slices.Equal(b.Except, c.except) {
			t.Errorf("%s %s: reads %v writes %v but not %v, %v", c.harness, c.mode, b.Read, b.Write, b.Except, err)
		}
	}
}
