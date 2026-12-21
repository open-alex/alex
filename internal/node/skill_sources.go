package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A local administrator opts in using a map of names to absolute parent
// directories. No path submitted by a browser or a model is ever opened.
func scanSkills(nodeDir string, q protocol.SkillSourceQuery) ([]protocol.SkillSource, error) {
	reject := errors.New("skill source unavailable")
	data, e := os.ReadFile(filepath.Join(nodeDir, "skill-sources.json"))
	if e != nil {
		return nil, reject
	}
	var roots map[string]string
	if json.Unmarshal(data, &roots) != nil || len(roots) > 12 {
		return nil, reject
	}
	list := []protocol.SkillSource{}
	for name, dir := range roots {
		if q.Source != "" && q.Source != name {
			continue
		}
		if !protocol.ValidSkillName(name) || !filepath.IsAbs(dir) || dir == "/" {
			return nil, reject
		}
		items, e := os.ReadDir(dir)
		if e != nil {
			return nil, reject
		}
		for _, f := range items {
			if !f.IsDir() || !protocol.ValidSkillName(f.Name()) || q.Skill != "" && f.Name() != q.Skill {
				continue
			}
			item, e := readSkill(filepath.Join(dir, f.Name()), name, f.Name(), q.Skill != "")
			if e != nil {
				if q.Skill != "" {
					return nil, e
				}
				continue
			}
			if q.Skill != "" && q.Revision != item.Revision {
				return nil, reject
			}
			list = append(list, item)
			if len(list) > 256 {
				return nil, reject
			}
		}
	}
	return list, nil
}
func readSkill(dir, source, name string, include bool) (protocol.SkillSource, error) {
	item := protocol.SkillSource{Source: source, Skill: name}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return item, err
	}
	defer func() { _ = root.Close() }()
	files := map[string]string{}
	var parts []string
	remaining := int64(protocol.MaxSkillBytes + 36000)
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			if rel != "." && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || len(files) >= 65 || rel != "SKILL.md" && !protocol.ValidSkillFile(rel) {
			return errors.New("unsupported skill resource")
		}
		f, e := root.Open(rel)
		if e != nil {
			return e
		}
		raw, e := io.ReadAll(io.LimitReader(f, remaining+1))
		_ = f.Close()
		remaining -= int64(len(raw))
		if remaining < 0 || e != nil {
			return errors.New("skill exceeds limit")
		}
		parts = append(parts, rel, domain.ComputeHash(string(raw)))
		files[rel] = string(raw)
		return nil
	})
	if err != nil || files["SKILL.md"] == "" {
		return item, errors.New("invalid skill directory")
	}
	item.Revision = domain.ComputeHash(parts...)
	if include {
		item.Files = files
	}
	return item, nil
}
func (d *Daemon) serveSkillSources(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	var q protocol.SkillSourceQuery
	reply := protocol.WireMessage{ID: msg.ID}
	if json.Unmarshal(msg.Params, &q) == nil {
		if list, err := scanSkills(d.cfg.NodeDir, q); err == nil {
			reply.Result, _ = json.Marshal(list)
		}
	}
	if reply.Result == nil {
		reply.Error = &protocol.WireError{Code: -32001, Message: "skill source not authorized or changed"}
	}
	_ = d.writeWire(ctx, c, reply)
}
