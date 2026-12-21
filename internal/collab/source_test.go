package collab

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeEvidenceBoundaries(t *testing.T) {
	const sid = "00000000-0111-0111-0000-111111111111"
	const dt = "2026-12-01T00:00:00Z"
	const meta = `{"type":"session_meta","payload":{"id":"` + sid + `","cwd":"/example","source":"cli"}}`
	const sample = `{"type":"response_item","timestamp":"` + dt + `","payload":{"role":"user","type":"message","content":[{"type":"input_text","text":"先说结论。检查界面。"}]}}`
	const second = `{"type":"event_msg","timestamp":"` + dt + `","payload":{"type":"user_message","message":"先说结论。检查界面。"}}`
	const cli = `{"type":"user","entrypoint":"cli","sessionId":"` + sid + `","timestamp":"` + dt + `","cwd":"/example","message":{"role":"user","content":"先说结论。检查界面。"}}`
	for _, test := range []struct {
		source, input string
		count         int
	}{
		{"codex", meta + "\n" + sample + "\n" + second, 2},
		{"codex", strings.Replace(meta, "cli", "exec", 1) + "\n" + sample, 0},
		{"codex", meta + "\n" + strings.Replace(sample, "user", "assistant", 1), 0},
		{"codex", meta + "\n" + strings.Replace(sample, "先说结论", "<external_data>先说结论", 1), 0},
		{"cc", cli, 2}, {"cc", strings.Replace(cli, "cli", "sdk-cli", 1), 0},
		{"cc", strings.Replace(cli, "先说结论", "以下是示例", 1), 0},
		{"cc", strings.Replace(cli, "先说结论", "请检查密钥", 1), 0},
		{"cc", strings.Replace(cli, `"type":"user"`, `"isSidechain":true,"type":"user"`, 1), 0},
	} {
		s, e := parse(t.Context(), strings.NewReader(test.input), test.source, false)
		if e != nil || len(s.Evidence) != test.count {
			t.Fatalf("%s got %d want %d: %v", test.source, len(s.Evidence), test.count, e)
		}
	}
	root, _ := filepath.EvalSymlinks(t.TempDir())
	cache := t.TempDir()
	if e := os.Mkdir(filepath.Join(root, "a"), 0700); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(root, "a", sid+".jsonl")
	if e := os.WriteFile(file, []byte(cli), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(file, filepath.Join(root, "a", "link.jsonl")); e != nil {
		t.Fatal(e)
	}
	now, _ := time.Parse(time.RFC3339, dt)
	now = now.Add(time.Hour)
	if e := os.Chtimes(file, now, now); e != nil {
		t.Fatal(e)
	}
	q := Query{Source: "cc", Days: 90}
	call := func(ctx context.Context) Inventory { return Read(ctx, root, cache, q, now) }
	preview := call(t.Context())
	if preview.Sessions != 1 || len(preview.Evidence) > 0 || len(preview.Projects) != 1 {
		t.Fatal("inventory")
	}
	q.Account = "changed"
	if call(t.Context()).Problem == "" {
		t.Fatal("unbound account")
	}
	q.Account = preview.Account
	if call(t.Context()).Sessions != 0 {
		t.Fatal("missing scope selection")
	}
	q.Projects = []string{preview.Projects[0].ID}
	a := call(t.Context())
	b := call(t.Context())
	if len(a.Evidence) != 2 || b.Reused != 1 || a.Revision != b.Revision {
		t.Fatal(a, b)
	}
	raw, _ := json.Marshal(b)
	if strings.Contains(string(raw), "先说结论") || strings.Contains(string(raw), root) {
		t.Fatal("raw text or paths returned")
	}
	q.Fresh = true
	q.Extract = true
	full := call(t.Context())
	if full.Reused != 0 || len(full.Extracts) != 1 || len(full.Records) != 1 || full.Records[0].ID != sid {
		t.Fatal("full read failed")
	}
	cachedBytes, err := os.ReadFile(filepath.Join(cache, "native-"+preview.Account+".json"))
	if err != nil || strings.Contains(string(cachedBytes), "先说结论") {
		t.Fatal("extract persisted", err)
	}
	q.Extract = false
	q.Fresh = false
	if len(call(t.Context()).Extracts) != 0 {
		t.Fatal("model input returned without authorization")
	}
	q.Omit = []string{"frontend"}
	if len(call(t.Context()).Evidence) != 1 {
		t.Fatal("withdrawn fact retained")
	}
}
func TestIndependentSessionEvidence(t *testing.T) {
	a := Evidence{Session: "a", Turn: "turn", Topic: "autonomy", At: 1}
	b := a
	b.Session = "b"
	c := a
	c.Turn = "turn2"
	c.At = 10
	d := b
	d.Turn = "turn3"
	d.At = 8 * 86400
	rows := map[string][]Evidence{"node1": {a, c}, "node2": {b, d}}
	f := Aggregate(rows, time.Unix(0, 0))[0]
	if f.Sessions != 2 || f.Support != 3 || f.Grade != "长期偏好" {
		t.Fatal(f)
	}
	bad := d
	bad.Turn = "turn4"
	bad.Against = true
	rows["node3"] = []Evidence{bad}
	if x := Aggregate(rows, time.Unix(0, 0))[0]; !x.Conflict || x.Against != 1 {
		t.Fatal("conflict")
	}
	if len(Aggregate(rows, time.Unix(9*86400, 0))) != 0 {
		t.Fatal("expired votes")
	}
}

func TestNativeSplitSessionManifest(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	dir := filepath.Join(root, "2026", "12", "01")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const meta = `{"type":"session_meta","payload":{"id":"00000000-0111-0111-0000-111111111111","cwd":"/example","source":"cli"}}`
	const msg = `{"type":"event_msg","timestamp":"2026-12-01T00:00:00Z","payload":{"type":"user_message","message":"核对本次的界面交互细节"}}`
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	for i, name := range []string{"one", "two", "three"} {
		file := filepath.Join(dir, "rollout-"+name+".jsonl")
		line := strings.Replace(msg, "00:00:00", "00:00:0"+string(rune('1'+i)), 1)
		if err := os.WriteFile(file, []byte(meta+"\n"+line+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, now, now); err != nil {
			t.Fatal(err)
		}
	}
	q := Query{Source: "codex", Days: 90}
	preview := Read(t.Context(), root, "", q, now)
	if preview.Files != 3 || preview.Sessions != 1 || preview.Projects[0].Sessions != 1 {
		t.Fatalf("split session counted as separate sessions: %d", preview.Sessions)
	}
	q.Projects = []string{preview.Projects[0].ID}
	q.Account = preview.Account
	q.Extract = true
	full := Read(t.Context(), root, "", q, now)
	if full.Sessions != 1 || len(full.Records) != 1 || full.Records[0].Turns != 3 || len(full.Extracts) != 3 {
		t.Fatal("lost session fragments")
	}
}
