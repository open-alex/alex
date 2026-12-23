package node

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(other, "私事.txt"), filepath.Join(work, "link.txt")); err != nil {
		t.Fatal(err)
	}
	roots, _ := json.Marshal([]string{opened})
	if err := os.WriteFile(filepath.Join(d.cfg.NodeDir, "project-roots.json"), roots, 0o600); err != nil {
		t.Fatal(err)
	}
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
	// A session that worked in Alex's own directory, or in a hidden one.
	tree := filepath.Join(d.cfg.NodeDir, "worktrees", "ses_t")
	hidden := filepath.Join(work, ".ssh")
	if err := os.MkdirAll(tree, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "报告.md"), []byte("好了"), 0o600); err != nil {
		t.Fatal(err)
	}
	for sid, dir := range map[string]string{"n": d.cfg.NodeDir, "h": hidden, "t": tree} {
		if err := d.journal.recordDirs(t.Context(), domain.SessionID("ses_"+sid), []string{dir}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range [][2]string{{"n", "node.txt"}, {"n", "worktrees/ses_t/报告.md"}, {"h", "id"}} {
		if _, why := get(c[0], c[1], 0); !strings.Contains(why, "不在允许取用的目录里") {
			t.Errorf("%v: %q", c, why)
		}
	}
	if res, why := get("t", "报告.md", 0); why != "" || string(res.Data) != "好了" {
		t.Error("from a worktree:", why)
	}
	if _, why := get("", "从零装修手册.html", 0); !strings.Contains(why, "没有记下") {
		t.Error(why)
	}
}
