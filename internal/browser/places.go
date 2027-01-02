package browser

import (
	"database/sql"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // what the browser remembers is a file of its own
)

// Place is a page that was visited or that he marked.
type Place struct {
	URL    string    `json:"url"`
	Title  string    `json:"title,omitempty"`
	Count  int       `json:"count,omitempty"`
	Last   time.Time `json:"last,omitzero"`
	Folder string    `json:"folder,omitempty"`
	Marked bool      `json:"marked,omitempty"`
}

// places are the history and the bookmarks. The browser has no window to show its own in.
type places struct{ db *sql.DB }

func openPlaces(dir string) (*places, error) {
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "browser", "places.db")}).String()+"?_pragma=busy_timeout(3000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS visited(url TEXT PRIMARY KEY, title TEXT NOT NULL, count INTEGER NOT NULL, last INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS visited_last ON visited(last);
CREATE TABLE IF NOT EXISTS marks(url TEXT PRIMARY KEY, title TEXT NOT NULL, folder TEXT NOT NULL, pos INTEGER NOT NULL)`)
	return &places{db}, err
}

// visit counts one that was just opened. An empty title keeps the one it had.
func (p *places) visit(at Place) {
	_, _ = p.db.Exec(`INSERT INTO visited VALUES(?, ?, ?, ?) ON CONFLICT(url) DO UPDATE SET
title = CASE excluded.title WHEN '' THEN title ELSE excluded.title END, count = count + excluded.count, last = max(last, excluded.last)`, at.URL, at.Title, at.Count, at.Last.UnixMilli())
}

// add puts in what he brought along. Once more changes nothing.
func (p *places) add(t Taken) error {
	tx, err := p.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, h := range t.History {
		if _, err = tx.Exec(`INSERT INTO visited VALUES(?, ?, ?, ?) ON CONFLICT(url) DO UPDATE SET count = max(count, excluded.count), last = max(last, excluded.last)`, h.URL, h.Title, h.Count, h.Last.UnixMilli()); err != nil {
			return err
		}
	}
	for i, m := range t.Marks {
		if _, err = tx.Exec(`INSERT INTO marks VALUES(?, ?, ?, ?) ON CONFLICT(url) DO UPDATE SET title = excluded.title, folder = excluded.folder, pos = excluded.pos`, m.URL, m.Title, m.Folder, i); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (p *places) marks() []Place {
	return p.list(`SELECT url, title, folder, 0, 0, 1 FROM marks ORDER BY pos LIMIT 200`)
}

// find is for what he types as an address: what he marked first, then what he opened often.
func (p *places) find(text string) []Place {
	like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(text)) + "%"
	return p.list(`SELECT url, title, folder, count, last, marked FROM (
SELECT url, title, folder, 0 AS count, 0 AS last, 1 AS marked FROM marks UNION ALL
SELECT url, title, '', count, last, 0 FROM visited WHERE url NOT IN (SELECT url FROM marks))
WHERE url LIKE ?1 ESCAPE '\' OR title LIKE ?1 ESCAPE '\' ORDER BY marked DESC, count DESC, last DESC LIMIT 7`, like)
}

func (p *places) list(query string, args ...any) []Place {
	all := []Place{}
	rows, err := p.db.Query(query, args...)
	if err != nil {
		return all
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var at Place
		var last int64
		if rows.Scan(&at.URL, &at.Title, &at.Folder, &at.Count, &last, &at.Marked) != nil {
			break
		}
		if last > 0 {
			at.Last = time.UnixMilli(last)
		}
		all = append(all, at)
	}
	return all
}
