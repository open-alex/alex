package store

import (
	"database/sql"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// parts lists the tables with their columns, the indexes and the triggers of a
// database, each with what makes it up. The order columns were added in is left out.
func parts(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, query := range []string{
		`SELECT m.name||'.'||c.name, printf('%s, default %s, key %d, notnull %d, hidden %d', c.type, ifnull(c.dflt_value,'none'), c.pk, c."notnull", c.hidden)
		 FROM sqlite_master m JOIN pragma_table_xinfo(m.name) c WHERE m.type='table'`,
		`SELECT m.name||' has '||i.origin||' on '||(SELECT group_concat(ifnull(name,'an expression')) FROM pragma_index_info(i.name)), printf('unique %d, partial %d', i."unique", i.partial)
		 FROM sqlite_master m JOIN pragma_index_list(m.name) i WHERE m.type='table'`,
		`SELECT type||' '||name, sql FROM sqlite_master WHERE type IN ('index','trigger') AND sql IS NOT NULL`,
	} {
		rows, err := db.QueryContext(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var name, made string
			if err := rows.Scan(&name, &made); err != nil {
				t.Fatal(err)
			}
			out[name] = made
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
	}
	return out
}

// What the program before this batch of changes left behind opens as a database
// that is made like a new one, with all that was in it.
func TestADatabaseOfTheProgramBeforeComesOutLikeANewOne(t *testing.T) {
	script, err := os.ReadFile("testdata/main-a31cf6e1.sql")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "alex.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	const at = "'2026-12-20T08:00:00Z'"
	_, err = db.ExecContext(t.Context(), string(script)+fmt.Sprintf(`
		INSERT INTO chats(id,channel,external_chat_id,agent_id,created_at) VALUES('cht','web','main','agt',%[1]s);
		INSERT INTO threads(id,chat_id,agent_id,title,status,created_at,updated_at) VALUES('thr','cht','agt','整理手册','completed',%[1]s,%[1]s);
		INSERT INTO sessions(id,thread_id,node_id,harness,status,cli_session_ref,created_at,updated_at) VALUES('ses','thr','nod','cc','completed','native',%[1]s,%[1]s);
		INSERT INTO messages(id,chat_id,thread_id,session_id,sender_type,direction,content,created_at) VALUES('msg','cht','thr','ses','assistant','outbound','手册整理好了',%[1]s);
		INSERT INTO usage_events(id,session_id,thread_id,node_id,harness,model,input_tokens,output_tokens,created_at) VALUES('use','ses','thr','nod','cc','opus',1200,80,%[1]s);
		INSERT INTO pairing_tokens(token_hash,node_name,expires_at,created_at) VALUES('hash','laptop',%[1]s,%[1]s);
		INSERT INTO routes(id,at,channel,message_key,decided_by) VALUES('rte',%[1]s,'web','key','rule');`, at))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	fresh, _ := testStoreUsing(t, Open)
	want := parts(t, fresh.Reader())
	for range 2 { // and once more, as after the next restart
		s, err := Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		got := parts(t, s.Reader())
		for _, name := range slices.Sorted(maps.Keys(want)) {
			if got[name] != want[name] {
				t.Errorf("%s\n here %q\n new  %q", name, got[name], want[name])
			}
		}
		for _, name := range slices.Sorted(maps.Keys(got)) {
			if _, ok := want[name]; !ok {
				t.Errorf("%s is left over: %s", name, got[name])
			}
		}
		said, err := s.ListMessages(t.Context(), "thr", 10)
		if err != nil || len(said) != 1 || said[0].Content != "手册整理好了" || said[0].Unfinished {
			t.Errorf("%+v %v", said, err)
		}
		if used, err := s.GetThreadUsageSummary(t.Context(), "thr", "ses"); err != nil || used.InputTokens != 1200 || used.Turns != 1 {
			t.Errorf("%+v %v", used, err)
		}
		if last, err := s.GetLatestSessionByThread(t.Context(), "thr"); err != nil || last.CLISessionRef != "native" || last.Status != domain.SessionCompleted {
			t.Errorf("%+v %v", last, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
