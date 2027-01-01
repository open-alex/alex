package node

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// The owner gets what an answer mentions, from where that session worked and
// from the directories opened on this device, and nothing else.
func TestTheOwnerGetsAFileFromWhereTheTurnWorked(t *testing.T) {
	t.Parallel()
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	work, opened, other := t.TempDir(), t.TempDir(), t.TempDir()
	big := bytes.Repeat([]byte("0123456789abcdef"), (fileChunk+4096)/16)
	for path, content := range map[string][]byte{
		filepath.Join(work, "从零装修手册.html"):       []byte("<h1>装修</h1>"),
		filepath.Join(work, "表", "预算.xlsx"):      big,
		filepath.Join(work, ".ssh", "id"):        []byte("secret"),
		filepath.Join(work, "a:12"):              []byte("named so"),
		filepath.Join(opened, "单子.txt"):          []byte("买灯"),
		filepath.Join(other, "私事.txt"):           []byte("secret"),
		filepath.Join(d.cfg.NodeDir, "node.txt"): []byte("secret"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		writeBytes(t, path, content)
	}
	if err := os.Symlink(filepath.Join(other, "私事.txt"), filepath.Join(work, "link.txt")); err != nil {
		t.Fatal(err)
	}
	roots, _ := json.Marshal([]string{opened})
	writeBytes(t, filepath.Join(d.cfg.NodeDir, "project-roots.json"), roots)
	if err := d.journal.recordDirs(t.Context(), "ses_a", []string{work, "/"}); err != nil {
		t.Fatal(err)
	}
	get := func(sid, path string, at int64) (protocol.TurnFileResult, string) {
		res, err := d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: domain.SessionID("ses_" + sid), Path: path, Offset: at})
		if err != nil {
			return res, err.Error()
		}
		return res, ""
	}
	for path, want := range map[string]string{
		"./从零装修手册.html":                    "<h1>装修</h1>",
		"从零装修手册.html:3":                    "<h1>装修</h1>",
		"从零装修手册.html#L3-L9":                "<h1>装修</h1>",
		"a:12":                             "named so",
		filepath.Join(work, "从零装修手册.html"): "<h1>装修</h1>",
		filepath.Join(opened, "单子.txt"):    "买灯",
	} {
		if res, why := get("a", path, 0); why != "" || string(res.Data) != want || res.Size != int64(len(want)) || strings.Contains(res.Name, "/") {
			t.Errorf("%s: %q %s", path, res.Data, why)
		}
	}
	// Which of the things it puts in code are files the owner can have.
	if err := os.Truncate(filepath.Join(work, "a:12"), maxTurnFile+1); err != nil {
		t.Fatal(err)
	}
	said := []string{"从零装修手册.html", "从零装修手册.html:3", filepath.Join(opened, "单子.txt"), "npm run build", "表", "a:12", "没有.txt", "link.txt", ".ssh/id", "/etc/hosts", filepath.Join(other, "私事.txt"), ""}
	if res, err := d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: "ses_a", Among: said}); err != nil || !slices.Equal(res.There, said[:3]) {
		t.Errorf("%q %v", res.There, err)
	}

	// Who has it already gets it again only once it was written anew, and hears no more than others.
	had := protocol.TurnFileParams{SessionID: "ses_a", Path: "从零装修手册.html"}
	now, err := d.turnFile(t.Context(), had)
	if had.Have = now.Version(); err != nil || len(now.Data) == 0 {
		t.Fatal(err)
	}
	if res, err := d.turnFile(t.Context(), had); err != nil || res.Data != nil || res.Version() != had.Have {
		t.Errorf("unchanged: %q %v", res.Data, err)
	}
	writeBytes(t, filepath.Join(work, had.Path), []byte("<h1>改修</h1>")) // as long as it was
	if res, err := d.turnFile(t.Context(), had); err != nil || string(res.Data) != "<h1>改修</h1>" {
		t.Errorf("written anew: %q %v", res.Data, err)
	}
	info, err := os.Stat(filepath.Join(other, "私事.txt"))
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := protocol.TurnFileResult{Size: info.Size(), Modified: info.ModTime()}
	if _, err := d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: "ses_a", Path: filepath.Join(other, "私事.txt"), Have: elsewhere.Version()}); err == nil {
		t.Error("told that a file elsewhere is unchanged")
	}

	first, why := get("a", "表/预算.xlsx", 0)
	rest, why2 := get("a", "表/预算.xlsx", int64(len(first.Data)))
	if why+why2 != "" || !bytes.Equal(append(first.Data, rest.Data...), big) || first.Size != int64(len(big)) {
		t.Fatalf("in pieces: %d + %d of %d %s%s", len(first.Data), len(rest.Data), first.Size, why, why2)
	}
	for path, want := range map[string]string{
		"link.txt": "不在允许取用的目录里",
		"../" + filepath.Base(other) + "/私事.txt": "不在允许取用的目录里",
		filepath.Join(other, "私事.txt"):           "不在允许取用的目录里",
		filepath.Join(other, "没有.txt"):           "不在允许取用的目录里",
		filepath.Join(d.cfg.NodeDir, "node.txt"): "不在允许取用的目录里",
		".ssh/id":                                "不在允许取用的目录里",
		"没有.txt":                                 "没有这个文件",
		"表":                                      "是一个目录",
	} {
		if res, why := get("a", path, 0); !strings.Contains(why, want) || res.Data != nil {
			t.Errorf("%s: %q, %q", path, why, res.Data)
		}
	}
	// A session that worked in Alex's own directory.
	tree := filepath.Join(d.cfg.NodeDir, "worktrees", "ses_t")
	if err := os.MkdirAll(tree, 0o700); err != nil {
		t.Fatal(err)
	}
	writeBytes(t, filepath.Join(tree, "报告.md"), []byte("好了"))
	for sid, dir := range map[string]string{"n": d.cfg.NodeDir, "t": tree} {
		if err := d.journal.recordDirs(t.Context(), domain.SessionID("ses_"+sid), []string{dir}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range [][2]string{{"n", "node.txt"}, {"n", "worktrees/ses_t/报告.md"}} {
		if _, why := get(c[0], c[1], 0); !strings.Contains(why, "不在允许取用的目录里") {
			t.Errorf("%v: %q", c, why)
		}
	}
	writeBytes(t, filepath.Join(tree, ".env"), []byte("secret"))
	if res, why := get("t", "报告.md", 0); why != "" || string(res.Data) != "好了" {
		t.Error("from a worktree:", why)
	}
	if res, why := get("t", ".env", 0); why == "" {
		t.Errorf("hidden in a worktree: %q", res.Data)
	}
	if _, why := get("", "从零装修手册.html", 0); !strings.Contains(why, "没有记下") {
		t.Error(why)
	}
}

// The way to the directory a device was given to work in is no reason to keep what
// was made there. What counts is what lies hidden below it.
func TestADirectoryMayLieBelowAHiddenOne(t *testing.T) {
	t.Parallel()
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	site := filepath.Join(t.TempDir(), ".site")
	work, opened := filepath.Join(site, "work"), filepath.Join(site, "opened")
	for _, path := range []string{filepath.Join(work, "手册.html"), filepath.Join(work, ".env"), filepath.Join(work, "a", ".git", "config"), filepath.Join(opened, "单子.txt"), filepath.Join(opened, ".env"), filepath.Join(site, "node.key")} {
		writeTreeFile(t, path, "x")
	}
	roots, _ := json.Marshal([]string{opened})
	writeBytes(t, filepath.Join(d.cfg.NodeDir, "project-roots.json"), roots)
	if err := d.journal.recordDirs(t.Context(), "ses_a", []string{work}); err != nil {
		t.Fatal(err)
	}
	for path, allowed := range map[string]bool{
		"手册.html": true, filepath.Join(work, "手册.html"): true, filepath.Join(opened, "单子.txt"): true,
		".env": false, "a/.git/config": false, filepath.Join(opened, ".env"): false, "../node.key": false,
	} {
		if _, err := d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: "ses_a", Path: path}); (err == nil) != allowed {
			t.Errorf("%s: %v", path, err)
		}
	}
}

// Alex may keep its data in plain sight, in a directory the owner has opened.
// No spelling of it, no link and no session that worked there gets at it.
func TestAlexsOwnDataStaysOnTheDevice(t *testing.T) {
	t.Parallel()
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	home := t.TempDir()
	d.cfg.NodeDir = filepath.Join(home, "AlexData", "nodes", "local")
	for _, name := range []string{"ok.txt", "AlexData/alex.db", "AlexData/secrets/master.key", "AlexData/nodes/local/token", "AlexData/nodes/local/worktrees/ses_b/b.txt"} {
		path := filepath.Join(home, name)
		writeTreeFile(t, path, "secret")
	}
	rootLink := filepath.Join(home, "all")
	if err := os.Symlink("/", rootLink); err != nil {
		t.Fatal(err)
	}
	for sid, dir := range map[string]string{"ses_home": home, "ses_data": filepath.Join(home, "AlexData"), "ses_all": rootLink} {
		if err := d.journal.recordDirs(t.Context(), domain.SessionID(sid), []string{dir}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range [][2]string{
		{"home", "AlexData/alex.db"}, {"home", "AlexData/secrets/master.key"}, {"home", "AlexData/nodes/local/token"},
		{"home", "alexdata/alex.db"}, {"home", "ALEXDATA/nodes/local/token"}, {"home", "AlexData/NODES/local/token"},
		{"home", "AlexData/nodes/local/worktrees/ses_b/b.txt"}, {"data", "alex.db"}, {"data", "secrets/master.key"}, {"all", filepath.Join(home, "ok.txt")},
	} {
		if res, err := d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: domain.SessionID("ses_" + c[0]), Path: c[1]}); err == nil {
			t.Errorf("%v: %q", c, res.Data)
		}
	}
	if res, err := d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: "ses_home", Path: "ok.txt"}); err != nil || len(res.Data) == 0 {
		t.Error("beside it:", err)
	}
}

func TestOnlyFilesThatCanBeReadThroughAreHandedOut(t *testing.T) {
	t.Parallel()
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	work, other := t.TempDir(), t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(work, "pipe.txt"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int64{"most.bin": maxTurnFile, "more.bin": maxTurnFile + 1} {
		f, err := os.Create(filepath.Join(work, name))
		if err == nil {
			err = f.Truncate(size)
		}
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	writeBytes(t, filepath.Join(other, "s"), []byte("outside"))
	if err := d.journal.recordDirs(t.Context(), "ses_a", []string{work}); err != nil {
		t.Fatal(err)
	}
	get := func(name string) (protocol.TurnFileResult, error) {
		return d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: "ses_a", Path: name})
	}
	hung := time.AfterFunc(10*time.Second, func() { panic("still waiting for somebody to write into the pipe") })
	if _, err := get("pipe.txt"); err == nil || !strings.Contains(err.Error(), "不是可以取的文件") {
		t.Error("a pipe:", err)
	}
	hung.Stop()
	if res, err := get("most.bin"); err != nil || res.Size != maxTurnFile {
		t.Error("just as much as goes:", err)
	}
	if _, err := get("more.bin"); err == nil || !strings.Contains(err.Error(), "超过 64 MB") {
		t.Error("too much:", err)
	}
	// While it is taken, somebody keeps putting a link to elsewhere in its place.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 3000 {
			tmp := filepath.Join(work, "t")
			if i%2 == 0 {
				_ = os.Symlink(filepath.Join(other, "s"), tmp)
			} else {
				_ = os.WriteFile(tmp, []byte("inside"), 0o600)
			}
			_ = os.Rename(tmp, filepath.Join(work, "a.txt"))
		}
	}()
	for {
		select {
		case <-done:
			return
		default:
			if res, err := get("a.txt"); err == nil && string(res.Data) == "outside" {
				t.Fatal("handed out what the link led to")
			}
		}
	}
}

// A copy of his directory goes once its work is in there. What was written of it by then
// still leads to its files, and to nothing else.
func TestAFileOfACopyThatIsGoneIsWhereItWasPut(t *testing.T) {
	t.Parallel()
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	base := t.TempDir()
	repo, kept := filepath.Join(base, "店"), filepath.Join(base, "copies/ses_a")
	for path, content := range map[string]string{filepath.Join(repo, "web/图.png"): "图", filepath.Join(repo, ".env"): "secret", filepath.Join(base, "secret"): "secret", filepath.Join(kept, "web/图.png"): "图，还在副本里"} {
		writeTreeFile(t, path, content)
	}
	real, err := filepath.EvalSymlinks(kept)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(d.journal.recordDirs(t.Context(), "ses_a", []string{filepath.Join(kept, "web"), kept, repo}), d.journal.recordCopy(t.Context(), protocol.OwnCopy{Dir: kept, Of: repo})); err != nil {
		t.Fatal(err)
	}
	get := func(name string) string {
		res, err := d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: "ses_a", Path: name})
		if err != nil {
			return err.Error()
		}
		return string(res.Data)
	}
	names := []string{"图.png", "图.png:3", "../web/图.png", filepath.Join(kept, "web/图.png"), filepath.Join(real, "web/图.png")}
	for _, name := range names {
		if got := get(name); got != "图，还在副本里" {
			t.Errorf("%s: %s", name, got)
		}
	}
	if err := os.RemoveAll(kept); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if got := get(name); got != "图" {
			t.Errorf("%s: %s", name, got)
		}
	}
	if got := get("没有.png"); !strings.Contains(got, "设备上没有这个文件") {
		t.Error(got)
	}
	for _, name := range []string{"../.env", filepath.Join(kept, ".env"), "../../../secret", filepath.Join(base, "secret"), filepath.Join(kept, "../../secret")} {
		if got := get(name); !strings.Contains(got, "不在允许取用的目录里") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// Where he opened the whole device, his page gets what an answer of that very session
// shows him, wherever that is. All else out there stays, and so does what lies hidden.
func TestHisPageGetsWhatAnAnswerShowsFromElsewhere(t *testing.T) {
	t.Parallel()
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	work, other := t.TempDir(), t.TempDir()
	at := func(name string) string { return filepath.Join(other, name) }
	for _, path := range []string{at("图 1.png"), at("main.go"), at("run.log"), at("clip.mp4"), at("只提到.txt"), at("没提到.txt"), at(".ssh/id"), at(".test/shot.png"), at(".test/key.png"), filepath.Join(d.cfg.NodeDir, "token")} {
		data := []byte("x")
		if strings.HasSuffix(path, "shot.png") {
			data = []byte("\x89PNG\r\n\x1a\n")
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, data, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	text := "![图](" + strings.ReplaceAll(at("图 1.png"), "图 1", "%E5%9B%BE%201") + ")，[代码](" + at("main.go") + ":12)，`" + at("run.log") + "`，[录像](file://" + at("clip.mp4") + " \"看\")。\n" +
		"顺带说到 " + at("只提到.txt") + " 这份。![截图](" + at(".test/shot.png") + ") [钥匙](" + at(".ssh/id") + ") [假图](" + at(".test/key.png") + ") [令牌](" + filepath.Join(d.cfg.NodeDir, "token") + ") [没了](" + at("没了.txt") + ")"
	said, _ := json.Marshal(map[string]any{"text": text})
	_, err := d.journal.AppendOutboundEvent(t.Context(), "ses_a", protocol.EventAssistantMessage, string(said))
	if err := errors.Join(err, d.journal.recordDirs(t.Context(), "ses_a", []string{work}), d.journal.recordDirs(t.Context(), "ses_b", []string{work})); err != nil {
		t.Fatal(err)
	}
	get := func(sid domain.SessionID, name string, onPage bool) string {
		if _, err := d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: sid, Path: name, OnPage: onPage}); err != nil {
			return err.Error()
		}
		return ""
	}
	shown := []string{at("图 1.png"), at("main.go") + ":12", at("run.log"), at("clip.mp4"), at(".test/shot.png")}
	const stays = "不在允许取用的目录里"
	if got := get("ses_a", shown[0], true); !strings.Contains(got, stays) {
		t.Errorf("he has not opened the device: %q", got)
	}
	if err := d.openEverything(true); err != nil {
		t.Fatal(err)
	}
	for _, name := range shown {
		if got := get("ses_a", name, true); got != "" {
			t.Errorf("%s: %s", name, got)
		}
		if got := get("ses_a", name, false); !strings.Contains(got, stays) {
			t.Errorf("%s, not for his page: %q", name, got)
		}
		if got := get("ses_b", name, true); !strings.Contains(got, stays) {
			t.Errorf("%s, in another session: %q", name, got)
		}
	}
	for _, name := range []string{at("只提到.txt"), at("没提到.txt"), at(".ssh/id"), at(".test/key.png"), filepath.Join(d.cfg.NodeDir, "token"), at("main"), other} {
		if got := get("ses_a", name, true); !strings.Contains(got, stays) {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := get("ses_a", at("没了.txt"), true); !strings.Contains(got, "设备上没有这个文件") {
		t.Error(got)
	}
	if res, err := d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: "ses_a", Among: append(slices.Clone(shown), at("没提到.txt")), OnPage: true}); err != nil || !slices.Equal(res.There, shown) {
		t.Errorf("%q %v", res.There, err)
	}
}
