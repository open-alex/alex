package store

import (
	"context"
	"database/sql"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// Version zero is restricted to untouched results made by the original
// classifier. It created point and revision ULIDs back to back. That schema
// had no approval flag: protect any later revision (even a millisecond later)
// and leave unknown identifiers alone. New owner actions are explicit.
func (s *Store) migrateLearnPoints(ctx context.Context) error {
	if err := s.ensureColumn(ctx, "learn_points", "subject", `ALTER TABLE learn_points ADD COLUMN subject TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	return s.ensureColumn(ctx, "learn_points", "screened", `
 ALTER TABLE learn_points ADD COLUMN screened INTEGER NOT NULL DEFAULT 1;
 UPDATE learn_points SET screened=0 WHERE state='active' AND correction='' AND local=0
 AND source IN (SELECT id FROM learn_sources WHERE product<>'' AND history=0)
 AND length(id)=32 AND length(revision)=30 AND substr(id,1,6)='point_' AND substr(revision,1,4)='rev_'
 AND substr(id,7,10)=substr(revision,5,10) AND substr(id,7)<substr(revision,5);
 CREATE INDEX learn_unscreened ON learn_points(screened) WHERE screened=0;`)
}

// LearnSubject snapshots an existing name. Never copy a generated explanation
// or let a later rename change what a short answer was about.
func LearnSubject(title, project string) string {
	for _, name := range []string{title, project} {
		name = strings.Join(strings.Fields(RedactAndBoundPreview(name, len(name)+1)), " ")
		if name != "" {
			r := []rune(name)
			return string(r[:min(len(r), 100)])
		}
	}
	return ""
}

// Only a currently visible source may be reclassified. An intervening edit,
// withdrawal, or owner decision wins over the result of inference.
func (s *Store) UnscreenedResults(ctx context.Context, who LearnReader) ([]LearnPoint, error) {
	return s.learnPoints(ctx, who, "", true, true)
}

func (s *Store) ScreenResult(ctx context.Context, who LearnReader, p LearnPoint, kind string) error {
	state := "active"
	if kind == "skip" {
		kind, state = p.Kind, "review"
	}
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE learn_points SET screened=1,kind=?5,state=?6,subject=?7,revision=?8
 WHERE id=?1 AND revision=?4 AND screened=0 AND state='active' AND correction='' AND local=0
 AND EXISTS (SELECT 1`+learnFrom+learnWhere+` AND q.id=learn_points.source AND q.product<>'' AND learn_points.scope=`+learnScope+`
 AND t.id=learn_points.thread AND substr(`+learnBody+`,learn_points.start+1,learn_points.size)=?9)`,
			p.ID, who.Agent, who.Binding, p.Revision, kind, state, LearnSubject(p.Title, p.Project), domain.NewID("rev"), p.Text)
		return err
	})
}
