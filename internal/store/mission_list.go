package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

type MissionPage struct {
	Missions []domain.Mission
	Total    int
	Next     string // where the page after it begins, empty on the last one
}

// ErrNoSuchPlace means that a page was asked for by something no page gave out.
var ErrNoSuchPlace = errors.New("before: not a place in this list")

const latestMission = ` ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC`

// ListMissionPage returns one page of missions, the latest first, or of those
// with these words in their title, goal or number. The first page also holds the
// open ones that are older than its last.
func (s *Store) ListMissionPage(ctx context.Context, words, before string, limit int) (p MissionPage, err error) {
	where := ` WHERE (?1='' OR instr(lower(title||char(10)||id||char(10)||CASE WHEN json_valid(ledger_json) THEN coalesce(json_extract(ledger_json,'$.objective'),'') ELSE '' END),lower(?1)))`
	args := []any{words}
	if err = s.reader.QueryRowContext(ctx, `SELECT count(*) FROM missions`+where, args...).Scan(&p.Total); err != nil {
		return p, err
	}
	keep := ` OR status NOT IN ('completed','archived')`
	if before != "" {
		at, row, _ := strings.Cut(before, "~")
		n, err := strconv.ParseInt(row, 10, 64)
		if err != nil {
			return p, ErrNoSuchPlace
		}
		where += ` AND (rtrim(updated_at,'Z'),rowid)<(?2,?3)`
		args = append(args, at, n)
		keep = ""
	}
	err = s.reader.QueryRowContext(ctx, `SELECT place FROM (SELECT rtrim(updated_at,'Z')||'~'||rowid AS place, lead(id) OVER (`+latestMission+`) AS follows
		FROM missions`+where+latestMission+` LIMIT 1 OFFSET `+strconv.Itoa(limit-1)+`) WHERE follows IS NOT NULL`, args...).Scan(&p.Next)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	p.Missions, err = s.queryMissions(ctx, where+` AND (id IN (SELECT id FROM missions`+where+latestMission+` LIMIT `+strconv.Itoa(limit)+`)`+keep+`)`+latestMission, args...)
	return p, err
}
