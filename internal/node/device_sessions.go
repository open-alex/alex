package node

import (
	"context"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/history"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// deviceSessions lists the conversations in the coding tools of this device. The
// path of the directory stays here.
func (d *Daemon) deviceSessions(ctx context.Context) func(struct{}) (any, error) {
	return func(struct{}) (any, error) {
		if !d.indexing.TryLock() {
			return nil, say.Errorf("这台设备正在扫描，请稍等")
		}
		defer d.indexing.Unlock()
		ctx, stop := context.WithTimeout(ctx, 50*time.Second)
		defer stop()
		found := history.Index(ctx)
		inRepositories(ctx, domain.NodeID(d.cfg.NodeID), found.Sessions)
		return found, nil
	}
}

const wordsAtOnce = 1 << 20 // bytes of text; quoted in JSON it can become six times as long

// sessionWords tells what was said in one of them.
func sessionWords(ctx context.Context) func(protocol.SessionWordsParams) (any, error) {
	return func(p protocol.SessionWordsParams) (any, error) {
		ctx, stop := context.WithTimeout(ctx, 50*time.Second)
		defer stop()
		said, note, err := history.Words(ctx, p.Source, p.ID)
		if err != nil {
			return nil, err
		}
		out := protocol.SessionWords{Lines: []protocol.SpokenLine{}, Note: note}
		size := 0
		for _, line := range said[min(max(0, p.From), len(said)):] {
			if size += len(line.Text); size > wordsAtOnce && len(out.Lines) > 0 {
				out.More = true
				break
			}
			out.Lines = append(out.Lines, line)
		}
		return out, nil
	}
}

// inRepositories tells which repository each was in, as far as it is still there.
func inRepositories(ctx context.Context, node domain.NodeID, list []protocol.DeviceSession) {
	seen := map[string]protocol.RepositoryIdentity{}
	for i := range list {
		dir := list[i].Dir
		if dir == "" || ctx.Err() != nil {
			continue
		}
		repo, known := seen[dir]
		if !known {
			repo, _ = sessionRepoMetadata(dir)
			seen[dir] = repo
		}
		if repo.Main != "" {
			list[i].Repo, list[i].RepoID = repo.Remote, repo.ID(node)
		}
	}
}
