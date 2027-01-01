package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// What a conversation has made is on record by itself: a commit, a page, a picture. The
// executor says what it is and where. Whether a commit exists and how far it is, Alex
// looks up, and of a file it keeps a copy.

const (
	longestProduct     = 60 // letters
	longestProductNote = 300
)

type saidProduct struct {
	Kind, Title, Note, Commit, Directory, URL, Path, State, Checked, Unchecked, Replaces string

	Before string `json:"before_path"`
	For    []int  `json:"for"` // the criteria that it proves
}

type productReceipt struct {
	Title   string `json:"title"`
	State   string `json:"state,omitempty"`
	Problem string `json:"problem,omitempty"`
}

// recordProducts is for a turn that works for him, or goes on with what is his by itself.
// One entry that makes no sense does not keep the others out.
func recordProducts(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, raw json.RawMessage) (any, error) {
	if h == nil {
		return nil, errors.New("nobody is there to record it")
	}
	if by := worksFor(ctx, h, sess); by.Name != theOwner && by.Name != itself || !h.localProfileAllowed(ctx, th) {
		return nil, say.Errorf(cmp.Or(by.unsure, say.Later("这一轮不是在做本人的事，不能记到他名下")))
	}
	var q struct {
		Result     store.NamedResult
		Products   []saidProduct
		Milestones []store.MilestoneReport
	}
	if err := json.Unmarshal(raw, &q); err != nil {
		return nil, err
	}
	if n := len(q.Products); n == 0 || n > protocol.MostProducts {
		return nil, errors.New("nothing was recorded: it takes 1 to 10 products")
	}
	turn, _ := h.store.SpokenTurn(ctx, sess.ID)
	q.Result.ID, q.Result.Title, q.Result.Summary = strings.TrimSpace(q.Result.ID), shorten(inOneLine(q.Result.Title), longestProduct), shorten(inOneLine(q.Result.Summary), longestProductNote)
	result := ""
	var done, refused []productReceipt
	proves, words := map[int][]string{}, map[int]string{}
	for _, said := range q.Products {
		p, err := readProduct(ctx, h, sess, said)
		if err == nil {
			p.ID, p.Thread, p.Mission, p.Session, p.Message, p.At = domain.NewID("prd"), th.ID, th.MissionID, sess.ID, turn.Message, h.now()
			if result == "" { // not before there is something to go into it
				result, err = h.store.ResultFor(ctx, q.Result, th.ID, turn.Message, p.Title, h.now())
			}
			if p.Result = result; errors.Is(err, store.ErrNoResult) {
				return nil, say.Errorf("没有这一件事项：%s", q.Result.ID)
			} else if err == nil {
				err = h.store.SaveProduct(ctx, p, inOneLine(said.Replaces))
			}
		}
		if err != nil {
			refused = append(refused, productReceipt{Title: shorten(inOneLine(said.Title), longestProduct), Problem: err.Error()})
			continue
		}
		done = append(done, productReceipt{Title: p.Title, State: p.State})
		if len(said.For) > 0 && th.MissionID != "" {
			id, err := h.store.ProductAt(ctx, p)
			if err != nil {
				return nil, err
			}
			for _, number := range said.For {
				proves[number], words[number] = append(proves[number], id), cmp.Or(p.Checked, p.Note)
			}
		}
	}
	receipt := map[string]any{"result_id": result, "recorded": done, "not_recorded": refused}
	if len(done) > 0 {
		if th.MissionID != "" {
			recordMilestones(ctx, h, th.MissionID, cmp.Or(turn.Command, string(sess.ID)), q.Milestones, proves, words, receipt)
		}
		followReleases(ctx, h)
		h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
		h.bus.Publish("results.updated", map[string]any{})
	}
	if len(done) == 0 {
		return nil, say.Errorf("没有记下：%s", refused[0].Problem)
	}
	return receipt, nil
}

func inOneLine(s string) string { return strings.Join(strings.Fields(scrub(s)), " ") }

func readProduct(ctx context.Context, h *Hub, sess domain.Session, said saidProduct) (p store.Product, err error) {
	p = store.Product{Kind: said.Kind, Title: inOneLine(said.Title), Note: inOneLine(said.Note), State: said.State, Checked: shorten(inOneLine(said.Checked), longestProductNote), Unchecked: shorten(inOneLine(said.Unchecked), longestProductNote)}
	switch {
	case !slices.Contains(protocol.ProductKinds, p.Kind):
		return p, errors.New("kind is one of " + strings.Join(protocol.ProductKinds, ", "))
	case p.State != "" && !slices.Contains(protocol.ProductStates, p.State):
		return p, errors.New("state is one of " + strings.Join(protocol.ProductStates, ", "))
	case p.Title == "" || utf8.RuneCountInString(p.Title) > longestProduct:
		return p, say.Errorf("标题要有，最多 %d 个字", longestProduct)
	case p.Note == "" || utf8.RuneCountInString(p.Note) > longestProductNote:
		return p, say.Errorf("要写清和以前比变了什么，最多 %d 个字", longestProductNote)
	case p.Kind == "code" && said.Commit == "":
		return p, say.Errorf("代码要写明提交，还没提交的先不记")
	case p.Kind == "page" && said.URL == "":
		return p, say.Errorf("网页和文档要写明网址")
	case (p.Kind == "picture" || p.Kind == "media" || p.Kind == "file") && said.URL == "" && said.Path == "":
		return p, say.Errorf("要写明文件或网址")
	}
	if said.URL != "" {
		at, err := url.Parse(strings.TrimSpace(said.URL))
		if err != nil || at.Scheme != "https" && at.Scheme != "http" || at.Host == "" || at.User != nil || scrub(said.URL) != said.URL {
			return p, say.Errorf("网址要以 http 或 https 开头，不能带凭据")
		}
		p.URL = at.String()
	}
	p.State = cmp.Or(p.State, "ready")
	if said.Commit != "" {
		if err = commitOf(ctx, h, sess, said, &p); err != nil {
			return p, err
		}
	}
	if said.Path != "" {
		p.Path, p.Node = strings.TrimSpace(said.Path), sess.NodeID
		kept, err := keepCopy(ctx, h, sess, p.Path)
		if err != nil {
			return p, err
		}
		p.Asset, p.Media = kept.ID, kept.ContentType
		if said.Before != "" {
			if kept, err = keepCopy(ctx, h, sess, strings.TrimSpace(said.Before)); err != nil {
				return p, err
			}
			p.Before = kept.ID
		}
	}
	return p, nil
}

// commitOf has the device look the commit up. A device that cannot be asked right now, or
// has an older Alex, does not lose the entry: it only says that nobody looked.
func commitOf(ctx context.Context, h *Hub, sess domain.Session, said saidProduct, p *store.Product) error {
	p.Commit = strings.ToLower(strings.TrimSpace(said.Commit))
	if !gitObject.MatchString(p.Commit) {
		return say.Errorf("提交要写它的编号")
	}
	dirs := workedIn(ctx, h, sess)
	if said.Directory != "" {
		if !filepath.IsAbs(said.Directory) && !strings.HasPrefix(said.Directory, "~/") {
			return say.Errorf("目录要写绝对路径")
		}
		dirs = []string{said.Directory}
	}
	p.Node = sess.NodeID
	raw, err := h.nodes.callRPC(ctx, sess.NodeID, protocol.MethodCommitFacts, protocol.CommitAsk{Dirs: dirs, Commit: p.Commit}, h.nodes.patience)
	var facts protocol.CommitFacts
	if err == nil {
		err = json.Unmarshal(raw, &facts)
	}
	if refused, ok := errors.AsType[*protocol.WireError](err); ok && refused.Ours {
		return refused
	}
	if p.State != "dropped" {
		p.State = store.ProductCommitted
	}
	if err == nil && facts.Commit != "" {
		p.Commit, p.Repo, p.Known, p.Unpushed = facts.Commit, facts.Repository, true, facts.Unpushed
		p.Files, p.Count, p.Added, p.Removed = facts.Files, facts.Count, facts.Added, facts.Removed
	}
	return nil
}

// keepCopy takes the file from the device as he would get it from an answer.
func keepCopy(ctx context.Context, h *Hub, sess domain.Session, path string) (none domain.Asset, err error) {
	if h.assets == nil {
		return none, nil
	}
	from, to := io.Pipe()
	kind := make(chan [2]string, 1)
	go func() {
		err := passFile(ctx, h, sess.NodeID, protocol.TurnFileParams{SessionID: sess.ID, Path: path}, to, func(f protocol.TurnFileResult) error {
			if f.Size > h.assets.MaxBytes {
				return say.Errorf("文件超过 %d MB", h.assets.MaxBytes>>20)
			}
			kind <- [2]string{f.Name, cmp.Or(feishu.PictureKind(f.Data), mime.TypeByExtension(filepath.Ext(f.Name)), "application/octet-stream")}
			return nil
		})
		close(kind)
		_ = to.CloseWithError(err) // nil is the end of the file
	}()
	defer func() { _ = from.Close() }()
	about, there := <-kind
	if !there {
		_, err := from.Read(make([]byte, 1))
		if err == nil || errors.Is(err, io.EOF) {
			err = errChanging
		}
		return none, feishu.RefusalError(whyNoFile(ctx, h, sess.NodeID, err))
	}
	return h.assets.Store(ctx, from, about[0], about[1], sess.ID, sess.NodeID, domain.VisibilityPrivate)
}

// waitsForCommit puts a commit that has just begun to be waited for on record as well: that
// is a fact, whether the executor thinks of saying so or not.
func waitsForCommit(ctx context.Context, h *Hub, mid domain.MissionID, tid domain.ThreadID, q waitRequest) {
	if q.Kind != "git" && q.Kind != waitRelease || q.Commit == "" || tid == "" {
		return
	}
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return
	}
	title := cmp.Or(q.Subject, th.Title)
	if strings.HasPrefix(title, "Merge ") { // Git's own words for a merge name nothing he asked for
		title = cmp.Or(th.Title, title)
	}
	var turn store.SpokenTurn
	if sess, err := h.store.GetLatestSessionByThread(ctx, tid); err == nil {
		turn, _ = h.store.SpokenTurn(ctx, sess.ID)
	}
	if err = h.store.WaitedCommit(ctx, store.Product{ID: domain.NewID("prd"), Message: turn.Message, Thread: tid, Mission: mid, Title: title, Commit: strings.ToLower(q.Commit), Node: q.Node, Repo: q.Repository, At: h.now()}); err != nil {
		deviceLog.Printf("products: the commit of %s is not on record: %v", tid, err)
		return
	}
	followReleases(ctx, h)
}

// followReleases takes over from the boards of the release tools how far commits are. They
// leave a board after a while, what is on record stays.
func followReleases(ctx context.Context, h *Hub) {
	moved, err := followBoards(ctx, h, readBoards(h.cfg.HomeDir))
	if err != nil {
		deviceLog.Printf("products: how far commits are is not known: %v", err)
	}
	select {
	case h.releaseChecks <- struct{}{}:
	default: // the pending scan reads all current boards and products
	}
	if len(moved) > 0 {
		h.bus.Publish("results.updated", map[string]any{})
	}
	slices.Sort(moved)
	for _, tid := range slices.Compact(moved) {
		h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
	}
}
