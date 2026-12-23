package store

import (
	"context"
	"encoding/json"

	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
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
			return 0, say.Errorf("无效的仓库目录")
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
			return 0, say.Errorf("仓库名称过长，请单独创建项目")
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

// LinkRepositoryFolders appends verified checkouts without changing any mission,
// deployment or permission policy. No existing project is merged by name.
func (s *Store) LinkRepositoryFolders(ctx context.Context, id, name string, folders []ProjectFolder) (string, error) {
	name = strings.TrimSpace(name)
	if len(folders) == 0 || len(folders) > 50 || id == "" && (name == "" || len(name) > 240) {
		return "", say.Errorf("请核对名称，一个项目最多 50 个目录")
	}
	tx, e := s.writer.BeginTx(ctx, nil)
	if e != nil {
		return "", e
	}
	defer func() { _ = tx.Rollback() }()
	var current []ProjectFolder
	var project Project
	if id != "" {
		var raw, policy string
		if e = tx.QueryRowContext(ctx, "SELECT folders_json,policy_json FROM projects WHERE id=?", id).Scan(&raw, &policy); e != nil || json.Unmarshal([]byte(raw), &current) != nil {
			return "", say.Errorf("项目已变化")
		}
		project.ID = id
		project.Folders = current
		if e = readLinks(ctx, tx, &project); e != nil {
			return "", e
		}
		if policy != "" {
			return "", say.Errorf("已托管项目需先核对托管范围，不能批量扩权")
		}
	}
	for _, f := range folders {
		if idx := slices.IndexFunc(current, func(v ProjectFolder) bool { return f.NodeID == v.NodeID && f.Path == v.Path }); idx >= 0 {
			if current[idx].RepositoryID != "" && f.RepositoryID != current[idx].RepositoryID {
				return "", say.Errorf("原目录对应的仓库已变化")
			}
			current[idx].RepositoryID = f.RepositoryID
			current[idx].Remote = f.Remote
			continue
		}
		if len(current) >= 50 || !filepath.IsAbs(f.Path) || filepath.Clean(f.Path) != f.Path || strings.ContainsAny(f.Path, "\r\n\x00") || f.VCS != "git" || f.GitRoot != f.Path {
			return "", say.Errorf("目录不可用或超过 50 个目录限制")
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM nodes WHERE id=?)", f.NodeID).Scan(&exists); err != nil || !exists {
			return "", say.Errorf("设备不可用")
		}
		if e = tx.QueryRowContext(ctx, `INSERT INTO workdirs(id,node_id,abs_path,git_root,vcs_type,created_at) VALUES(?,?,?,?,?,?)
 ON CONFLICT(node_id,abs_path) DO UPDATE SET git_root=excluded.git_root,vcs_type=excluded.vcs_type RETURNING id`, domain.NewID("wrk"), f.NodeID, f.Path, f.GitRoot, f.VCS, nowRFC3339()).Scan(&f.WorkdirID); e != nil {
			return "", e
		}
		current = append(current, f)
	}
	raw, _ := json.Marshal(current)
	if id == "" {
		id = domain.NewID("prj")
		_, e = tx.ExecContext(ctx, "INSERT INTO projects(id,name,description,folders_json) VALUES(?,?,?,?)", id, name, "", string(raw))
	} else {
		_, e = tx.ExecContext(ctx, "UPDATE projects SET folders_json=? WHERE id=?", string(raw), id)
	}
	if e != nil {
		return "", say.Errorf("项目未保存，请检查重名或刷新后重试")
	}
	project.ID = id
	project.Folders = current
	if e = project.GroupRepositories(); e != nil {
		return "", e
	}
	if e = writeLinks(ctx, tx, project); e != nil {
		return "", e
	}
	return id, tx.Commit()
}
