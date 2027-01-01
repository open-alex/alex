package store

import (
	"context"
	"strings"
)

// Version zero is restricted to untouched results made by the original
// classifier. It created point and revision ULIDs back to back. That schema
// had no approval flag: protect any later revision (even a millisecond later)
// and leave unknown identifiers alone. New owner actions are explicit.
func (s *Store) migrateLearnPoints(ctx context.Context) error {
	if err := s.ensureColumn(ctx, "learn_points", "subject", `ALTER TABLE learn_points ADD COLUMN subject TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn(ctx, "learn_points", "screened", `
 ALTER TABLE learn_points ADD COLUMN screened INTEGER NOT NULL DEFAULT 1;
 UPDATE learn_points SET screened=0 WHERE state='active' AND correction='' AND local=0
 AND source IN (SELECT id FROM learn_sources WHERE product<>'' AND history=0)
 AND length(id)=32 AND length(revision)=30 AND substr(id,1,6)='point_' AND substr(revision,1,4)='rev_'
 AND substr(id,7,10)=substr(revision,5,10) AND substr(id,7)<substr(revision,5);
 CREATE INDEX learn_unscreened ON learn_points(screened) WHERE screened=0;`); err != nil {
		return err
	}
	// Until now a point was a sentence cut out of what was said. What he has not decided
	// on is read again as a whole, and written so that it can be understood alone.
	return s.ensureColumn(ctx, "learn_points", "said", `
 ALTER TABLE learn_points ADD COLUMN said TEXT NOT NULL DEFAULT '';
 ALTER TABLE learn_points ADD COLUMN words TEXT NOT NULL DEFAULT '';
 UPDATE learn_sources SET state='pending',cursor=0,retry=0 WHERE state='done'
 AND id IN (SELECT k.source FROM learn_points k WHERE NOT `+settled+`);`)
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
