package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestPlanUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
 CREATE TABLE plan_versions(plan TEXT,version INTEGER,content TEXT,created INTEGER,PRIMARY KEY(plan,version));
 CREATE TABLE plan_links(id TEXT PRIMARY KEY,digest TEXT UNIQUE,plan TEXT,version INTEGER,writable INTEGER,expires INTEGER,revoked INTEGER DEFAULT 0);
 INSERT INTO plan_versions VALUES('previous',1,'## Earlier',100);
 INSERT INTO plan_links VALUES('l','d','previous',1,1,200,0);`)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s, err := Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		var format, content, message string
		var private bool
		err = s.Reader().QueryRow(`SELECT v.format,v.content,v.source_message,l.owner_only FROM plan_versions v JOIN plan_links l ON v.plan=l.plan AND v.version=l.version WHERE l.id='l'`).Scan(&format, &content, &message, &private)
		if err != nil || format != "markdown" || content != "## Earlier" || message != "" || private {
			t.Fatal(format, content, message, private, err)
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
