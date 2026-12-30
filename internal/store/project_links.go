package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// Repository links are project-local. Physical checkouts remain the unit of
// execution. A canonical identity may occur in multiple independent projects.
type RepositoryLink struct {
	Reason       string `json:"reason,omitempty"`
	MetadataOnly bool   `json:"metadata_only,omitempty"`
	ID           string `json:"id"`
	Name         string `json:"name,omitempty"`
	Remote       string `json:"remote,omitempty"`
	Alias        string `json:"alias"`
	Primary      bool   `json:"primary"`
}

func (p *Project) GroupRepositories() error {
	aliases := map[string]string{}
	ids := map[string]bool{}
	primary := ""
	for _, link := range p.Repositories {
		if _, exists := ids[link.ID]; exists || link.ID == "" {
			return say.Errorf("仓库选择重复或已失效")
		}
		if utf8.RuneCountInString(link.Reason) > 500 || strings.ContainsAny(link.Reason, "\r\n\x00") || RedactAndBoundPreview(link.Reason, 2048) != link.Reason {
			return say.Errorf("关联依据过长或包含敏感信息")
		}
		ids[link.ID] = true
	}
	input := p.Repositories
	p.Repositories = []RepositoryLink{}
	seen := map[string]bool{}
	for _, f := range p.Folders {
		if f.RepositoryID == "" || seen[f.RepositoryID] {
			continue
		}
		seen[f.RepositoryID] = true
		name := filepath.Base(f.GitRoot)
		if f.Remote != "" {
			name = filepath.Base(f.Remote)
		}
		r := RepositoryLink{ID: f.RepositoryID, Name: name, Remote: f.Remote}
		for _, v := range input {
			if v.ID == r.ID {
				r.Alias = strings.TrimSpace(v.Alias)
				r.Primary = v.Primary
				r.Reason = v.Reason
				break
			}
		}
		if r.Alias == "" {
			r.Alias = name
			if _, dup := aliases[strings.ToLower(name)]; dup {
				r.Alias += "-" + r.ID[:min(6, len(r.ID))]
			}
		}
		if strings.ContainsAny(r.Alias, "\n\r\x00") || utf8.RuneCountInString(r.Alias) > 128 {
			return say.Errorf("请使用 1 至 128 字的仓库别名")
		}
		key := strings.ToLower(r.Alias)
		if aliases[key] != "" {
			return say.Errorf("同一项目内请为仓库设置不同的别名")
		}
		aliases[key] = r.ID
		if r.Primary {
			if primary != "" {
				return say.Errorf("每个项目只能指定一个主仓库")
			}
			primary = r.ID
		}
		p.Repositories = append(p.Repositories, r)
	}
	for _, link := range input {
		if seen[link.ID] {
			continue
		}
		if !link.MetadataOnly || link.Name == "" {
			return say.Errorf("仓库与目录已不一致，请重新选择")
		}
		link.Alias = strings.TrimSpace(link.Alias)
		if link.Alias == "" {
			link.Alias = link.Name
		}
		key := strings.ToLower(link.Alias)
		if aliases[key] != "" || strings.ContainsAny(link.Alias, "\n\r\x00") || utf8.RuneCountInString(link.Alias) > 128 {
			return say.Errorf("请为每个仓库填写不同的别名")
		}
		aliases[key] = link.ID
		if link.Primary {
			if primary != "" {
				return say.Errorf("每个项目只能指定一个主仓库")
			}
			primary = link.ID
		}
		p.Repositories = append(p.Repositories, link)
	}
	if len(p.Repositories) > 50 {
		return say.Errorf("每个项目最多关联 50 个仓库")
	}
	sort.SliceStable(p.Repositories, func(i, j int) bool { return p.Repositories[i].ID < p.Repositories[j].ID })
	// A directory he put before it is where work is done instead.
	if len(p.Repositories) == 1 && primary == "" && (len(p.Folders) == 0 || p.Folders[0].RepositoryID == p.Repositories[0].ID) {
		p.Repositories[0].Primary = true
	}
	return nil
}

func projectJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
func (p Project) RevisionID() string {
	return domain.ComputeHash(p.Name, p.Description, p.ID, projectJSON(p.Folders), projectJSON(p.Repositories))
}

func readLinks(ctx context.Context, tx *sql.Tx, p *Project) error {
	rows, e := tx.QueryContext(ctx, "SELECT repository_id,alias,is_primary,name,remote,metadata_only,reason FROM project_repositories WHERE project_id=?", p.ID)
	if e != nil {
		return e
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r RepositoryLink
		if e = rows.Scan(&r.ID, &r.Alias, &r.Primary, &r.Name, &r.Remote, &r.MetadataOnly, &r.Reason); e != nil {
			return e
		}
		p.Repositories = append(p.Repositories, r)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	return p.GroupRepositories()
}
func writeLinks(ctx context.Context, tx *sql.Tx, p Project) error {
	if _, e := tx.ExecContext(ctx, "DELETE FROM project_repositories WHERE project_id=?", p.ID); e != nil {
		return e
	}
	for _, r := range p.Repositories {
		if _, e := tx.ExecContext(ctx, "INSERT INTO project_repositories(project_id,repository_id,alias,is_primary,name,remote,metadata_only,reason) VALUES(?,?,?,?,?,?,?,?)", p.ID, r.ID, r.Alias, r.Primary, r.Name, r.Remote, r.MetadataOnly, r.Reason); e != nil {
			return e
		}
	}
	return nil
}
