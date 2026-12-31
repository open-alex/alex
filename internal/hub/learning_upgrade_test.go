package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func TestLearnContextBoundsAndSecrets(t *testing.T) {
	secret := "sk-" + strings.Repeat("x", 32)
	left, right := strings.Repeat("前", 300)+"。", "下句"+strings.Repeat("后", 300)
	in := store.LearnSource{Title: "图例\n" + secret, Project: "图表" + secret, Reply: "开头" + strings.Repeat("文", 450) + secret + "显示几列？", Body: left + "两列。" + right, Cursor: len([]rune(left))}
	p, _ := learnSpan(in)
	s := learnContext(in, p)
	raw, err := json.Marshal(s)
	if err != nil || strings.Contains(string(raw), secret) || strings.Contains(s.Title, "\n") || len([]rune(s.Reply)) > 400 || !strings.HasSuffix(s.Reply, "显示几列？") || len([]rune(s.Before)) != 240 || !strings.HasPrefix(s.After, "下句") || len([]rune(s.After)) > 241 || s.Excerpt != "两列。" {
		t.Fatal("context was not masked, bounded or aligned")
	}
	in.Product = "result"
	r := learnContext(in, p)
	if !r.Report || r.Title+r.Project+r.Reply+r.Before+r.After != "" {
		t.Fatal("result inherited owner context")
	}
}

// Reopen an actual old schema. A first revision shares the creation millisecond
// with the point. A later owner revision must survive even without a correction.
func TestLearnResultUpgrade(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	thread := opened(t, h, mac, 1, "临时复核验收记录", "")
	testLearningModel(t, h)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := h.store.Writer().ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`DROP TRIGGER learn_revision; DROP TRIGGER learn_advance; DROP TABLE learn_steps;
 DROP INDEX learn_unscreened; ALTER TABLE learn_points DROP COLUMN screened; ALTER TABLE learn_points DROP COLUMN subject;`)
	cases := []struct{ note, correction, revision, state string }{
		{"临时检查已结束", "", "01J0000000", "review"},
		{"故障源于时差，按统一时区入库可避免错账", "", "01J0000000", "active"},
		{"临时回读已通过", "手改过", "01J0000000", "active"},
		{"临时状态由本人采用", "", "01J0000001", "active"},
		{"临时记录已忘记", "", "01J0000000", ""},
	}
	for i, c := range cases {
		product := fmt.Sprintf("report%d", i)
		exec(`INSERT INTO products(id,thread_id,message_id,place,kind,title,note,state,checked,created_at,changed_at)
 SELECT ?,thread_id,id,?,'finding','核验',?,'ready','回读','2026-01-01','2026-01-01' FROM messages WHERE thread_id=? AND sender_type='user'`, product, product, c.note, thread)
		if c.state == "" {
			continue
		}
		exec(`INSERT INTO learn_points(id,source,scope,thread,digest,start,size,kind,state,revision,correction)
 SELECT ?,q.id,'topic:'||t.topic_id,t.id,?,0,?,'fact','active',?,? FROM learn_sources q
 JOIN messages m ON m.id=q.message_id JOIN threads t ON t.id=m.thread_id WHERE q.product=?`,
			fmt.Sprintf("point_01J0000000%016d", i), domain.ComputeHash(c.note), len([]rune(c.note)), fmt.Sprintf("rev_%s%016d", c.revision, i+10), c.correction, product)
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
	reopen()
	if err := learnBatch(ctx, h); err != nil {
		t.Fatal(err)
	}
	v := learningPage(t, h, nil)
	if len(v.Points) != 4 || v.Calls != 3 || v.Pending != 0 {
		t.Fatalf("unexpected upgrade %+v", v)
	}
	for _, p := range v.Points {
		var i int
		if _, err := fmt.Sscanf(p.Product, "report%d", &i); err != nil {
			t.Fatal(err)
		}
		if p.State != cases[i].state || i == 1 && p.Kind != "pitfall" || i == 2 && p.Text != "手改过" || i >= 2 && p.Revision != fmt.Sprintf("rev_%s%016d", cases[i].revision, i+10) {
			t.Fatalf("result %d: %+v", i, p)
		}
		if i == 0 {
			learningPage(t, h, map[string]string{"Action": "accept", "ID": p.ID, "Revision": p.Revision})
		}
	}
	reopen()
	if err := learnBatch(ctx, h); err != nil {
		t.Fatal(err)
	}
	again := learningPage(t, h, nil)
	if again.Calls != v.Calls || len(again.Points) != 4 {
		t.Fatal("replayed results on restart")
	}
	for _, p := range again.Points {
		if p.State != "active" {
			t.Fatal("lost owner approval")
		}
	}
}
