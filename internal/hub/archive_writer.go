package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

const archiveTask = `下面是一件办完的事的资料，把以后用得上的写成一条知识。
project 是所属项目。title 和 goal 是系统记的名字和目标，可能只是随口一句或一条催办，不能当主题。said 是本人说的话，answers 是办事的助手最后几次的答复，finished 是办完的日期。
`
const archiveShape = `{"notes":[{"title":"","text":"","words":[""]}]}`

// nothingToKeep is what is written down of a finished matter that left nothing to know.
const nothingToKeep = "[]"

type finishedMatter struct {
	mid, title, rid, goal, at, reply, note string
	copied                                 bool
}

// writeArchives writes up one finished matter at a time, apart from the filing: a model
// takes a minute, and the page and the checks wait for nobody.
func writeArchives(ctx context.Context, h *Hub) error {
	ag, err := h.store.GetAgentByName(ctx, h.cfg.DefaultAgent)
	if err != nil {
		return err
	}
	state, err := h.patrolState(ctx, ag.ID)
	if err != nil || state.Since.IsZero() {
		return err
	}
	var c finishedMatter
	err = h.store.Reader().QueryRowContext(ctx, `SELECT m.id,m.title,r.id,r.goal,k.finished,k.reply`+archivePending+` AND k.note='' AND k.retry<=? ORDER BY k.copied,k.finished LIMIT 1`,
		ag.ID, state.Since.UTC().Format(time.RFC3339Nano), h.now().Unix()).Scan(&c.mid, &c.title, &c.rid, &c.goal, &c.at, &c.reply)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	note, err := writeMatter(ctx, h, ag.ID, c)
	if err != nil {
		if !comesBack(err) && ctx.Err() == nil {
			_, _ = h.store.Writer().ExecContext(ctx, "UPDATE knowledge_completions SET retry=? WHERE revision=?", h.now().Add(learnAgain).Unix(), c.rid)
		}
		return err
	}
	if _, err = h.store.Writer().ExecContext(ctx, "UPDATE knowledge_completions SET note=? WHERE revision=?", note, c.rid); err != nil {
		return err
	}
	_, err = h.patrolKnowledge(ctx, false)
	return err
}

func writeMatter(ctx context.Context, h *Hub, agent domain.AgentID, c finishedMatter) (string, error) {
	in, closing, err := matterThreads(ctx, h, agent, c)
	if err != nil || len(in) == 0 {
		return nothingToKeep, err
	}
	said, answers, err := h.store.ArchiveWords(ctx, theOwner, in, domain.MessageID(c.reply), c.at)
	if err != nil {
		return "", err
	}
	if len(answers) == 0 { // nothing came of it that anybody could check
		return nothingToKeep, nil
	}
	answers[len(answers)-1] = closing.Closing(answers[len(answers)-1])
	hide := func(s string, n int) string { return bothEnds(store.RedactAndBoundPreview(s, len(s)+1), n) }
	var words, last []string
	for i, w := range said {
		if i < 3 || i >= len(said)-9 { // what it was about, and what it came to
			words = append(words, hide(w.Text, 300))
		}
	}
	for _, a := range answers[max(0, len(answers)-3):] {
		last = append(last, hide(a, 1500))
	}
	var project string
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT p.name FROM threads t JOIN projects p ON p.id=t.project_id WHERE t.id=?`, in[0]).Scan(&project)
	notes, err := writeKnowledge(ctx, h, archiveTask, archiveShape, map[string]any{
		"project": project, "title": hide(c.title, 200), "goal": hide(c.goal, 600), "finished": shorten(c.at, 10), "said": words, "answers": last}, said)
	if err != nil {
		return "", err
	}
	if len(notes) == 0 {
		return nothingToKeep, nil
	}
	note, err := json.Marshal(notes[:1])
	return string(note), err
}

// matterThreads are the conversations it may be written from: the one of the answer
// that it was closed on, if he may still read that, or else all of the matter's.
func matterThreads(ctx context.Context, h *Hub, agent domain.AgentID, c finishedMatter) ([]domain.ThreadID, store.MissionMailboxItem, error) {
	if c.reply != "" {
		it, err := h.archiveReply(ctx, agent, domain.MissionID(c.mid), c.rid, domain.MessageID(c.reply))
		if err != nil || it.ReplyID == "" {
			return nil, it, err
		}
		return []domain.ThreadID{it.ThreadID}, it, nil
	}
	rows, err := h.store.Reader().QueryContext(ctx, "SELECT id FROM threads WHERE mission_id=? AND agent_id=?", c.mid, agent)
	if err != nil {
		return nil, store.MissionMailboxItem{}, err
	}
	var none store.MissionMailboxItem
	var all, mine []domain.ThreadID
	for rows.Next() {
		var id domain.ThreadID
		if err = rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, none, err
		}
		all = append(all, id)
	}
	if err = errors.Join(rows.Close(), rows.Err()); err != nil {
		return nil, none, err
	}
	for _, id := range all {
		th, err := h.store.GetThread(ctx, id)
		if err != nil {
			return nil, none, err
		}
		if h.localProfileAllowed(ctx, th) {
			mine = append(mine, id)
		}
	}
	return mine, none, nil
}
