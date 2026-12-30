package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/say"
)

// MergeProject puts all that is in one project into another one, which keeps its name, its
// description, its main repository and how it is checked. The first one is gone after that.
// Its goals go on in the directory they had, because that is no longer the one the project
// says. A scheduled task has no directory of its own, so the owner first says where.
// sql.ErrNoRows says that one of the two is not there.
func (s *Store) MergeProject(ctx context.Context, from, into string) error {
	if from == into {
		return say.Errorf("请选另一个项目")
	}
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		old, tasks, err := projectIn(ctx, tx, from)
		if err != nil {
			return err
		}
		p, _, err := projectIn(ctx, tx, into)
		if err != nil {
			return err
		}
		if tasks != "" {
			return say.Errorf("还有定时任务在「%s」里跑：%s。先到「自动化」里换个项目或停用，再合并", old.Name, tasks)
		}
		was, had := p.mainFolder()
		p.take(old)
		if len(p.Folders) > 50 {
			return say.Errorf("合并后超过 50 个工作目录，先移除一些再合并")
		}
		if err := p.GroupRepositories(); err != nil {
			return err
		}
		if now, _ := p.mainFolder(); had && !now.same(was) {
			return say.Errorf("合并后「%s」的新任务会改在「%s」的目录里做。请反过来，把「%s」合并到「%s」", p.Name, old.Name, p.Name, old.Name)
		}
		raw, err := json.Marshal(p.Folders)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE projects SET folders_json=? WHERE id=?`, string(raw), into); err != nil {
			return err
		}
		if err := writeLinks(ctx, tx, p); err != nil {
			return err
		}
		at, _ := old.mainFolder()
		if _, err := tx.ExecContext(ctx, `UPDATE mission_workspace SET project_id=?2,
			node_id=iif(cwd='' AND ?4<>'',?3,node_id),cwd=iif(cwd='',?4,cwd) WHERE project_id=?1`, from, into, string(at.NodeID), at.Path); err != nil {
			return err
		}
		for _, table := range []string{"threads", "triggers"} {
			if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET project_id=? WHERE project_id=?`, into, from); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM projects WHERE id=?`, from)
		return err
	})
}

// projectIn reads a project, and the names of the scheduled tasks that run in it.
func projectIn(ctx context.Context, tx *sql.Tx, id string) (p Project, tasks string, err error) {
	var raw string
	if err = tx.QueryRowContext(ctx, `SELECT id,name,folders_json,(SELECT coalesce(group_concat('「'||name||'」',''),'') FROM triggers WHERE project_id=projects.id AND enabled=1)
		FROM projects WHERE id=?`, id).Scan(&p.ID, &p.Name, &raw, &tasks); err != nil {
		return p, "", err
	}
	if err = json.Unmarshal([]byte(raw), &p.Folders); err != nil {
		return p, "", err
	}
	return p, tasks, readLinks(ctx, tx, &p)
}

func (f ProjectFolder) same(g ProjectFolder) bool { return f.NodeID == g.NodeID && f.Path == g.Path }

// mainFolder is where work for the project is done if nobody says where: in its main
// repository, or else in the first directory.
func (p Project) mainFolder() (ProjectFolder, bool) {
	for _, r := range p.Repositories {
		if i := slices.IndexFunc(p.Folders, func(f ProjectFolder) bool { return f.RepositoryID == r.ID }); r.Primary && i >= 0 {
			return p.Folders[i], true
		}
	}
	if len(p.Folders) == 0 {
		return ProjectFolder{}, false
	}
	return p.Folders[0], true
}

// take adds the directories and repositories of another project behind its own. What both
// have stays as it is here, and so does which one is the main one, if there was any choice.
func (p *Project) take(from Project) {
	led := len(p.Folders) > 0 || slices.ContainsFunc(p.Repositories, func(r RepositoryLink) bool { return r.Primary })
	for _, f := range from.Folders {
		if !slices.ContainsFunc(p.Folders, f.same) {
			p.Folders = append(p.Folders, f)
		}
	}
	for _, r := range from.Repositories {
		if slices.ContainsFunc(p.Repositories, func(own RepositoryLink) bool { return own.ID == r.ID }) {
			continue
		}
		if slices.ContainsFunc(p.Repositories, func(own RepositoryLink) bool { return strings.EqualFold(own.Alias, r.Alias) }) {
			r.Alias += "-" + r.ID[:min(6, len(r.ID))]
		}
		r.Primary = r.Primary && !led
		p.Repositories = append(p.Repositories, r)
	}
}
