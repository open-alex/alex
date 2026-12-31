package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func TestLearnMaterialBoundsAndSecrets(t *testing.T) {
	secret := "sk-" + strings.Repeat("x", 32)
	in := store.LearnSource{Title: "图例\n" + secret, Project: "图表" + secret, Reply: "开头" + strings.Repeat("文", 1500) + secret + "显示几列？", Body: strings.Repeat("前", 4000) + "两列。" + strings.Repeat("后", 4000)}
	m := learnMaterial(in, []store.LearnPoint{{Subject: "图例位置", Text: strings.Repeat("右", 900)}}, nil)
	raw, err := json.Marshal(m)
	if err != nil || strings.Contains(string(raw), secret) || strings.Contains(string(raw), `图例\n`) || !strings.HasSuffix(m["before"].(string), "显示几列？") || len([]rune(string(raw))) > 8200 {
		t.Fatalf("not masked or bounded: %d", len([]rune(string(raw))))
	}
	in.Product = "result"
	if r := learnMaterial(in, nil, nil); r["before"] != nil || r["said"] != nil || r["report"] == nil {
		t.Fatal("a result is not what he said")
	}
	for from, want := range map[string][2]int{"两列。": {4000, 3}, "查无此句": {0, 8003}, "": {0, 8003}} {
		if start, size := passage(in.Body, from); start != want[0] || size != want[1] {
			t.Errorf("%q: %d %d", from, start, size)
		}
	}
}

// Sentences that were cut out of what was said are read again as a whole. What he has
// put right, taken on or put aside stays as he left it.
func TestLearnRewritesExcerpts(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	thread := opened(t, h, mac, 1, "临时复核验收记录", "")
	learns(t, h)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := h.store.Writer().ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE learn_points DROP COLUMN said; ALTER TABLE learn_points DROP COLUMN words")
	cases := []struct {
		note, correction, state string
		screened                int
		left                    string
	}{
		{"临时检查，队列无积压", "", "review", 1, ""},
		{"故障源于时差。队列无积压。", "", "active", 0, "写明：故障源于时差。队列无积压。\n回读"},
		{"临时回读已通过", "手改过", "active", 1, "手改过"},
		{"临时状态由本人采用", "", "active", 2, "临时状态由本人采用"},
		{"临时说法由本人采用，那时还没有记号", "", "active", 1, "临时说法由本人采用，那时还没有记号"},
		{"临时记录已忽略", "", "dismissed", 1, "临时记录已忽略"},
	}
	for i, c := range cases {
		product := fmt.Sprintf("report%d", i)
		exec(`INSERT INTO products(id,thread_id,message_id,place,kind,title,note,state,checked,created_at,changed_at)
 SELECT ?,thread_id,id,?,'finding','核验',?,'ready','回读','2026-01-01','2026-01-01' FROM messages WHERE thread_id=? AND sender_type='user'`, product, product, c.note, thread)
		exec(`INSERT INTO learn_points(id,source,scope,thread,digest,start,size,kind,state,revision,correction,screened)
 SELECT ?,q.id,'topic:'||t.topic_id,t.id,?,0,?,'fact',?,?,?,? FROM learn_sources q
 JOIN messages m ON m.id=q.message_id JOIN threads t ON t.id=m.thread_id WHERE q.product=?`,
			"point_"+product, domain.ComputeHash(c.note), len([]rune(c.note)), c.state, "rev_"+product, c.correction, c.screened, product)
	}
	exec("UPDATE learn_sources SET state='done'")
	reopen := func() {
		db, err := store.Open(ctx, h.store.Path())
		if err != nil {
			t.Fatal(err)
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	check := func() learningView {
		t.Helper()
		reopen()
		if err := learnBatch(ctx, h); err != nil {
			t.Fatal(err)
		}
		v := learningPage(t, h, nil)
		left := map[string]string{}
		for _, p := range v.Points {
			left[p.Product] = p.Text
			if p.Product == "report1" && (p.State != "review" || p.Subject != "故障的约定" || p.Quote == "") {
				t.Errorf("%+v", p)
			}
		}
		for i, c := range cases {
			if got := left[fmt.Sprintf("report%d", i)]; got != c.left {
				t.Errorf("%s: %q, want %q", c.note, got, c.left)
			}
		}
		if v.Pending != 0 {
			t.Errorf("%d not read", v.Pending)
		}
		return v
	}
	if first, second := check(), check(); first.Calls != 3 || second.Calls != first.Calls {
		t.Errorf("calls %d, then %d", first.Calls, second.Calls)
	}
}
