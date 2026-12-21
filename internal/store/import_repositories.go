package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// ImportRepositories only creates project references. Existing projects and
// task policies are never edited, even if a different checkout has the same name.
func (s *Store) ImportRepositories(ctx context.Context, node domain.NodeID, paths []string) (int, error) {
	if _, e := s.GetNode(ctx, node); e != nil {
		return 0, e
	}
	tx, e := s.writer.BeginTx(ctx, nil)
	if e != nil {
		return 0, e
	}
	defer func() { _ = tx.Rollback() }()
	count := 0
	for _, path := range paths {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" || strings.ContainsAny(path, "\n\r\x00") {
			return 0, errors.New("无效的仓库目录")
		}
		var linked bool
		if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM projects p,json_each(p.folders_json) f WHERE json_extract(f.value,'$.node_id')=? AND (json_extract(f.value,'$.path')=? OR json_extract(f.value,'$.git_root')=?))`, node, path, path).Scan(&linked); e != nil {
			return 0, e
		}
		if linked {
			continue
		}
		base := filepath.Base(path)
		if len(base) > 210 {
			return 0, errors.New("仓库名称过长，请单独创建项目")
		}
		folder := ProjectFolder{Path: path, GitRoot: path, NodeID: node, VCS: "git"}
		if e = tx.QueryRowContext(ctx, `INSERT INTO workdirs(id,node_id,abs_path,git_root,vcs_type,created_at) VALUES(?,?,?,?,?,?)
 ON CONFLICT(node_id,abs_path) DO UPDATE SET git_root=excluded.git_root,vcs_type=excluded.vcs_type RETURNING id`, domain.NewID("wrk"), node, path, path, "git", nowRFC3339()).Scan(&folder.WorkdirID); e != nil {
			return 0, e
		}
		raw, _ := json.Marshal([]ProjectFolder{folder})
		name := base
		for n := 2; ; n++ {
			res, err := tx.ExecContext(ctx, "INSERT INTO projects(id,name,description,folders_json) VALUES(?,?,?,?) ON CONFLICT(name) DO NOTHING", domain.NewID("prj"), name, "", string(raw))
			if err != nil {
				return 0, err
			}
			changed, err := res.RowsAffected()
			if err != nil {
				return 0, err
			}
			if changed == 1 {
				break
			}
			name = fmt.Sprintf("%s (%d)", base, n)
		}
		count++
	}
	return count, tx.Commit()
}
