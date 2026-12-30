package hub

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// onlyReads lists the routes without a door, as whatever comes in changes nothing.
// The reason is left out where the handler takes GET alone. Signing in and out at
// the owner's domain is no route: owner_web.go does that before any door.
var onlyReads = map[string]string{
	"/":                                 "the files of the page",
	"/healthz":                          "the same answer to every request",
	"/ws/node":                          "devices report here. ServeWS takes the token of the device, and what it says goes in as that device",
	"/api/v1/events":                    "tells the page what is new",
	"/api/v1/web/access":                "how the page was reached",
	"/api/v1/status":                    "",
	"/api/v1/progress":                  "",
	"/api/v1/search":                    "what was found",
	"/api/v1/capabilities":              "",
	"/api/v1/telemetry":                 "the sums",
	"/api/v1/telemetry/usage":           "",
	"/api/v1/threads":                   "the list",
	"/api/v1/approvals":                 "the list",
	"/api/v1/nodes":                     "",
	"/api/v1/nodes/pair/install.sh":     "",
	"/api/v1/nodes/pair/binary/":        "",
	"/api/v1/tiers":                     "",
	"/api/v1/rsi/proposals":             "",
	"/api/v1/backup/litestream/status":  "",
	"/api/v1/projects/draft":            "shows a draft to the owner, and refuses the rest",
	"/api/v1/channels/feishu/status":    "",
	"/api/v1/assets/":                   "",
	"/api/v1/sessions/{}/worktree/diff": "",
}

var placeholder = regexp.MustCompile(`\{[^}]*\}`)

// route is one that the Hub registers. words are what its handler compares parts
// of the path with, by their place after the pattern.
type route struct {
	at           token.Position
	method, path string
	words        map[string]int
	methods      []string
}

func (r route) split() route {
	if method, path, has := strings.Cut(r.path, " "); has {
		r.method, r.path = method, path
	}
	return r
}

const writeItOut = "the path of this route cannot be read here. Write it out, or register through one local function called handle, as feishu_http.go does"

// routesOf reads the source, so that a route is found whatever it answers.
func routesOf(t *testing.T, dir string) []route {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	var out []route
	set := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") || filepath.Base(file) == "doors.go" {
			continue
		}
		f, err := parser.ParseFile(set, file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		var front *string // what a local function called handle puts before what it is given
		var unread []token.Position
		var given []route
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			one := route{at: set.Position(call.Pos()), words: map[string]int{}}
			readHandler(call.Args[1], &one)
			lit, isLit := call.Args[0].(*ast.BasicLit)
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				if fn.Name == "handle" && isLit {
					one.path, _ = strconv.Unquote(lit.Value)
					given = append(given, one)
				} else if fn.Name == "handle" {
					unread = append(unread, one.at, one.at)
				}
			case *ast.SelectorExpr:
				if _, onMux := fn.X.(*ast.Ident); !onMux || fn.Sel.Name != "HandleFunc" && fn.Sel.Name != "Handle" {
					return true
				}
				switch path := call.Args[0].(type) {
				case *ast.BasicLit:
					one.path, _ = strconv.Unquote(path.Value)
					out = append(out, one.split())
				case *ast.Ident:
					front = new(string)
					unread = append(unread, one.at)
				case *ast.BinaryExpr:
					if lit, ok := path.X.(*ast.BasicLit); ok {
						start, _ := strconv.Unquote(lit.Value)
						front = &start
					}
					unread = append(unread, one.at)
				default:
					t.Errorf("%s: %s", one.at, writeItOut)
				}
			}
			return true
		})
		if len(unread) > 1 || len(unread) == 1 && (front == nil || len(given) == 0) {
			t.Errorf("%s: %s", unread[0], writeItOut)
		}
		for _, one := range given {
			if front != nil {
				one.path = *front + one.path
				out = append(out, one.split())
			}
		}
	}
	return out
}

// readHandler notes the methods and the parts of the path that a handler written
// out in place names.
func readHandler(handler ast.Expr, to *route) {
	part := func(e ast.Expr) (int, bool) {
		if at, ok := e.(*ast.IndexExpr); ok {
			if n, ok := at.Index.(*ast.BasicLit); ok {
				i, err := strconv.Atoi(n.Value)
				return i, err == nil
			}
		}
		return 0, false
	}
	word := func(e ast.Expr, at int) {
		if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, _ := strconv.Unquote(lit.Value); s != "" {
				to.words[s] = at
			}
		}
	}
	ast.Inspect(handler, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if m, ok := strings.CutPrefix(n.Sel.Name, "Method"); ok && writes(strings.ToUpper(m)) {
				to.methods = append(to.methods, strings.ToUpper(m))
			}
		case *ast.BinaryExpr:
			if at, ok := part(n.X); ok {
				word(n.Y, at)
			}
		case *ast.SwitchStmt:
			if at, ok := part(n.Tag); ok {
				for _, c := range n.Body.List {
					for _, e := range c.(*ast.CaseClause).List {
						word(e, at)
					}
				}
			}
		}
		return true
	})
}

func writes(method string) bool {
	return slices.Contains([]string{"POST", "PUT", "PATCH", "DELETE"}, method)
}

const howToAdd = "Add a line to doors in doors.go that says who may do it. If it changes nothing, add it to onlyReads here."

// Every route that changes something has a door. The Hub refuses the others while
// it runs; this says so before that.
func TestEveryRouteHasADoor(t *testing.T) {
	h, _ := ownerSite(t)
	mux := routes(h)
	found := routesOf(t, ".")
	if len(found) < 80 {
		t.Fatalf("only %d routes found", len(found))
	}
	plain := map[string]bool{} // doors as "METHOD /path/{}"
	for pattern := range doors {
		plain[placeholder.ReplaceAllString(pattern, "{}")] = true
	}
	below := func(path string) (out []string) {
		for one := range plain {
			_, to, has := strings.Cut(one, " ")
			if !has {
				to = one
			}
			if to == path || strings.HasSuffix(path, "/") && strings.HasPrefix(to, path) {
				out = append(out, one)
			}
		}
		return out
	}
	taken := map[string]bool{}
	for _, one := range found {
		path := placeholder.ReplaceAllString(one.path, "{}")
		if one.method != "" {
			if writes(one.method) && !plain[one.method+" "+path] {
				t.Errorf("%s: %s %s has no door. %s", one.at, one.method, one.path, howToAdd)
			}
			taken[one.method+" "+path] = true
			continue
		}
		listed := below(path)
		answers := func(method string) (int, bool) { // without the door
			r := httptest.NewRequest(method, path, strings.NewReader("{}"))
			r.Host = "127.0.0.1:9740"
			asOwner(r)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			return w.Code, w.Code != http.StatusMethodNotAllowed && w.Code != http.StatusNotFound
		}
		if why, reads := onlyReads[path]; reads {
			if len(listed) > 0 && path != "/" {
				t.Errorf("%s: %s is in onlyReads and has a door as well: %v", one.at, path, listed)
			}
			if why == "" {
				if code, does := answers("POST"); does {
					t.Errorf("%s: POST %s answers %d. Say in onlyReads why that changes nothing", one.at, path, code)
				}
			}
			continue
		}
		if len(listed) == 0 {
			t.Errorf("%s: %s has no door. %s", one.at, one.path, howToAdd)
			continue
		}
		for _, door := range listed {
			_, to, _ := strings.Cut(door, " ")
			rest := strings.Split(strings.TrimPrefix(to, path), "/")
			known := true
			for i, part := range rest {
				if _, named := one.words[part]; part != "" && part != "{}" && len(rest) > 1 {
					known = known && named && one.words[part] == i
				}
			}
			taken[door] = taken[door] || known
		}
		if !strings.HasSuffix(path, "/") {
			for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
				if plain[method+" "+path] || plain[path] {
					continue
				}
				if code, does := answers(method); does {
					t.Errorf("%s: %s %s has no door and answers %d. %s", one.at, method, path, code, howToAdd)
				}
			}
			continue
		}
		for _, method := range one.methods {
			if !slices.ContainsFunc(listed, func(d string) bool { return strings.HasPrefix(d, method+" ") }) {
				t.Errorf("%s: %s takes %s, and no door does. %s", one.at, path, method, howToAdd)
			}
		}
		for word, at := range one.words {
			has := func(full string) bool {
				_, to, isDoor := strings.Cut(full, " ")
				if !isDoor {
					to = full
				}
				rest, under := strings.CutPrefix(to, path)
				parts := strings.Split(rest, "/")
				return under && at < len(parts) && parts[at] == word
			}
			reads := false
			for one := range onlyReads {
				reads = reads || has(one)
			}
			if !reads && !slices.ContainsFunc(listed, has) {
				t.Errorf("%s: %s… does something for %q, which has no door. %s", one.at, path, word, howToAdd)
			}
		}
	}
	for pattern := range doors {
		if one := placeholder.ReplaceAllString(pattern, "{}"); !taken[one] {
			t.Errorf("doors has %q, and no route does that", pattern)
		}
	}
}

// Whatever a model can write with has a door too, and what a door says is so.
func TestEveryToolHasADoor(t *testing.T) {
	tools := protocol.DefaultToolPolicies()
	for name, tool := range tools {
		if _, listed := toolDoors[name]; !listed && tool.Tier != protocol.TierRead {
			t.Errorf("%s writes and has no line in toolDoors in doors.go. Say who may use it: whoever changes something of the owner's with it must be him", name)
		}
	}
	for name, d := range toolDoors {
		if tool, is := tools[name]; !is || tool.Tier == protocol.TierRead {
			t.Errorf("toolDoors has %q, which is no tool that writes", name)
		} else if strings.Contains(d.why, "asks for approval every time") && tool.DefaultAction != protocol.ActionAsk {
			t.Errorf("%s does not ask every time: %s", name, tool.DefaultAction)
		}
	}
	for name, d := range toolDoors {
		if (d.who == anybody) != (d.why != "") {
			t.Errorf("%s: why goes with anybody, and the other way round", name)
		}
		if (d.who == whoseItIs) != (d.about == "goal" || d.about == "task") {
			t.Errorf("%s: say in about what it changes, a goal or a task", name)
		}
	}
	kinds := []string{"goal", "task", "thread", "session", "words", "approval", "choice"}
	for pattern, d := range doors {
		if (d.who == anybody) != (d.why != "") {
			t.Errorf("%s: why goes with anybody, and the other way round", pattern)
		}
		if d.who == whoseItIs || d.who == theOwnersPage {
			if it := thingIn(pattern, strings.Fields(pattern)[1]); !slices.Contains(kinds, it.kind) {
				t.Errorf("%s: may does not know whose %q is", pattern, it.kind)
			}
		}
	}
}

// logOf collects what the Hub writes in its log.
func logOf(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	was := deviceLog.Writer()
	deviceLog.SetOutput(&out)
	t.Cleanup(func() { deviceLog.SetOutput(was) })
	return &out
}

// A request without a door works for nobody, and says which one it was.
func TestNothingGoesInWithoutADoor(t *testing.T) {
	h, _ := ownerSite(t)
	out := logOf(t)
	for _, path := range []string{"/api/v1/new-thing", "/api/v1/triggers/trg_x/new-thing", "/api/v1/status", "/somewhere"} {
		for _, via := range []func(*http.Request){viaLocal, viaDomain, noOwner} {
			out.Reset()
			w := webCall(t, h, "POST", path, map[string]any{}, via)
			if w.Code != http.StatusMethodNotAllowed || !strings.Contains(w.Body.String(), "POST "+path+" 没有执行") || !strings.Contains(out.String(), path) {
				t.Errorf("%s: %d %s, log %q", path, w.Code, w.Body, out)
			}
		}
	}
	// A path that some handlers read otherwise than the door does.
	if w := webCall(t, h, "POST", "/api/v1/sessions/%2Fses_x/undo", map[string]any{}, noOwner); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	// Reading needs no door.
	if w := webCall(t, h, "GET", "/api/v1/missions", nil, noOwner); w.Code != http.StatusOK {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// throughTheDoor tells whether a request gets as far as its handler.
func throughTheDoor(h *Hub, method, path string, via func(*http.Request)) bool {
	r := httptest.NewRequest(method, path, strings.NewReader("{}"))
	r.Host = "127.0.0.1:9740"
	asOwner(r)
	via(r)
	in := false
	h.securityMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { in = true })).ServeHTTP(httptest.NewRecorder(), r)
	return in
}

// everybody is each way to reach the Hub: the owner's page here and through his
// domain, his alex command, nothing at all to show, and two registered names.
var everybody = map[string]func(*http.Request){
	"本人网页":    viaLocal,
	"本人域名":    viaDomain,
	"alex 命令": func(r *http.Request) { r.Header.Set(fromTheCommandLine, "1") },
	"裸请求":     noOwner,
	"协作者":     asPrincipal("ops", "ops-token"),
	"本人令牌":    func(r *http.Request) { noOwner(r); asPrincipal("boss", "boss-token")(r) },
}

func addBoss(t *testing.T, h *Hub) {
	t.Helper()
	if _, err := h.UpsertPrincipal(t.Context(), Principal{ID: "owner", Role: RoleOwner}, Principal{ID: "boss", Role: RoleOwner, TokenHash: HashPrincipalToken("boss-token")}); err != nil {
		t.Fatal(err)
	}
}

// Each door lets in who it says, for something of the owner's.
func TestWhoGetsThroughADoor(t *testing.T) {
	h, cmds := ownerSite(t)
	addTestCollaborator(t, h)
	addBoss(t, h)
	his := thingsOf(t, h, cmds, viaLocal)
	lets := map[who]string{
		theOwnersPage:     "本人网页 本人域名",
		ownerSettingsPage: "本人网页 本人域名",
		onlyTheOwner:      "本人网页 本人域名 alex 命令",
		theOwnersHand:     "本人网页 本人域名 alex 命令",
		ownerFromAfar:     "本人网页 本人域名 alex 命令 本人令牌",
		whoseItIs:         "本人网页 本人域名 alex 命令 本人令牌",
		whoeverSpeaks:     "本人网页 本人域名 alex 命令 裸请求 协作者 本人令牌",
		anybody:           "本人网页 本人域名 alex 命令 裸请求 协作者 本人令牌",
	}
	for pattern, d := range doors {
		if _, ok := lets[d.who]; !ok {
			t.Fatalf("missing access matrix for %s", pattern)
		}
		method, path, has := strings.Cut(pattern, " ")
		if !has {
			method, path = "POST", pattern
		}
		path = placeholder.ReplaceAllStringFunc(path, func(what string) string {
			if id := his[strings.Trim(what, "{}")]; id != "" {
				return id
			}
			return "x"
		})
		for name, via := range everybody {
			want := strings.Contains(lets[d.who], name)
			if strings.Contains(pattern, "{plugin}") {
				want = name != "裸请求" // whoever has a name has a list of what he may use
			}
			if got := throughTheDoor(h, method, path, via); got != want {
				t.Errorf("%s %s: %s gets through=%v, want %v", method, path, name, got, want)
			}
		}
	}
}

// A browser does not say which page a GET of the same site comes from, so on the
// domain a guarded one is refused to the owner as well. What does more than read
// is a POST.
func TestNoDoorIsForReading(t *testing.T) {
	for pattern := range doors {
		if method, _, _ := strings.Cut(pattern, " "); method == http.MethodGet || method == http.MethodHead {
			t.Errorf("%s: his own page cannot get through on the domain", pattern)
		}
	}
}

// What others began themselves is theirs, and nobody else's but the owner's.
func TestOthersHaveTheirOwn(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			theirs := thingsOf(t, h, cmds, via)
			for pattern, d := range doors {
				method, path, _ := strings.Cut(pattern, " ")
				it := thingIn(pattern, path)
				if d.who != whoseItIs && d.who != theOwnersPage || theirs[it.kind] == "" {
					continue
				}
				path = placeholder.ReplaceAllString(path, theirs[it.kind])
				for by, as := range everybody {
					if by == "本人令牌" || by == "alex 命令" {
						continue
					}
					// Without a token it could be the model that asks for the approval.
					want := by == "本人网页" || by == "本人域名" || by == map[string]string{"命令行": "裸请求", "协作者": "协作者"}[name] && (d.who == whoseItIs || by == "协作者")
					if got := throughTheDoor(h, method, path, as); got != want {
						t.Errorf("%s of %s: %s gets through=%v, want %v", pattern, name, by, got, want)
					}
				}
			}
			// What Alex's own tools ask for is the owner's to say, whoever they work for.
			if throughTheDoor(h, "POST", "/api/v1/approvals/"+theirs["tool ask"]+"/resolve", via) {
				t.Error("they approve what a tool of Alex's asks for")
			}
		})
	}
}

// thingsOf has somebody begin one of each, and returns their IDs by kind.
func thingsOf(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, via func(*http.Request)) map[string]string {
	t.Helper()
	ctx := t.Context()
	res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册", "cwd": t.TempDir()}, via)
	cmd := nextDispatch(t, cmds)
	if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "再加一节", "thread_id": res.ThreadID, "force_new_session": true}, via); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	waits := followupsIn(ctx, h, res.ThreadID)
	if len(waits) != 1 {
		t.Fatalf("%+v", waits)
	}
	w := webCall(t, h, "POST", "/api/v1/missions", map[string]any{"title": "值班手册", "goal": "整理好值班手册"}, via)
	var made struct {
		Mission domain.Mission `json:"mission"`
	}
	if w.Code/100 != 2 || json.Unmarshal(w.Body.Bytes(), &made) != nil || made.Mission.ID == "" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	out := map[string]string{"thread": string(res.ThreadID), "session": string(cmd.SessionID), "words": waits[0].ID, "goal": string(made.Mission.ID)}
	for kind, id := range map[string]domain.ApprovalID{"approval": "", "tool ask": domain.ApprovalID(toolAsk + "_1")} {
		if id == "" {
			id = domain.ApprovalID(domain.NewID("apr"))
		}
		if _, err := h.store.CreateApproval(ctx, domain.Approval{ID: id, ThreadID: res.ThreadID, SessionID: cmd.SessionID, NodeID: "nod_test", Kind: domain.ApprovalToolPerm, Payload: "{}", Status: domain.ApprovalPending, ExpiresAt: h.now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		out[kind] = string(id)
	}
	return out
}

func TestPluginSettingsRequireOwnerPage(t *testing.T) {
	h, _ := ownerSite(t)
	for _, path := range []string{"/api/v1/settings/market", "/api/v1/settings/connectors"} {
		for name, via := range everybody {
			want := name == "本人网页" || name == "本人域名"
			if throughTheDoor(h, "POST", path, via) != want {
				t.Errorf("%s: %s", path, name)
			}
		}
	}
}

func TestConnectorDoorRefusesExecutor(t *testing.T) {
	h, _ := ownerSite(t)
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Args = []string{"alex", "node", "up"}
	cmd.Env = append(os.Environ(), "ALEX_TEST_CALLS="+srv.URL, "ALEX_TEST_ORIGIN="+srv.URL, "ALEX_TEST_PROGRAM="+self, "ALEX_TEST_PATH=/api/v1/settings/connectors", `ALEX_TEST_BODY={"Action":"grant"}`)
	if out, e := cmd.CombinedOutput(); e != nil || !strings.HasPrefix(string(out), "403 ") {
		t.Fatalf("executor: %s %v", out, e)
	}
}
