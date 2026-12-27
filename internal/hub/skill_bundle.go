package hub

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"

	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// Browser uploads and pinned Git archives use the same non-executing parser.
// Reject extra top-level programs, aliases, symlinks and duplicate file names.
func skillArchive(data []byte) (map[string]string, error) {
	return textArchive(data, "SKILL.md")
}
func textArchive(data []byte, entry string) (map[string]string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(zr.File) > 100 {
		return nil, say.Errorf("无效 ZIP 或文件过多")
	}
	prefix := ""
	found := false
	for _, f := range zr.File {
		if path.Base(f.Name) == entry && !f.FileInfo().IsDir() {
			if found {
				return nil, say.Errorf("每个 ZIP 只能包含一个技能")
			}
			found = true
			prefix = strings.TrimSuffix(f.Name, entry)
		}
	}
	if !found {
		return nil, say.Errorf("缺少 %s", entry)
	}
	files := map[string]string{}
	remaining := int64(protocol.MaxSkillBytes + 36000)
	for _, f := range zr.File {
		if !fs.ValidPath(strings.TrimSuffix(f.Name, "/")) || strings.Contains(f.Name, "\\") {
			return nil, say.Errorf("不安全的归档路径")
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if !strings.HasPrefix(f.Name, prefix) || !f.Mode().IsRegular() || f.UncompressedSize64 > uint64(remaining) {
			return nil, say.Errorf("技能包包含链接、额外文件或超限内容")
		}
		n := strings.TrimPrefix(f.Name, prefix)
		if _, ok := files[n]; ok {
			return nil, say.Errorf("技能包存在同名文件")
		}
		r, e := f.Open()
		if e != nil {
			return nil, e
		}
		b, e := io.ReadAll(io.LimitReader(r, remaining+1))
		_ = r.Close()
		remaining -= int64(len(b))
		if e != nil || remaining < 0 || !utf8.Valid(b) || bytes.ContainsRune(b, 0) {
			return nil, say.Errorf("仅支持 UTF-8 文本资源")
		}
		files[n] = string(b)
	}
	return files, nil
}

func inspectSkill(files map[string]string) (protocol.Skill, error) {
	s, err := parseSkill(files["SKILL.md"])
	if err != nil {
		return s, err
	}
	delete(files, "SKILL.md")
	if _, err = protocol.CheckSkillFiles(files); err != nil {
		return s, err
	}
	for name, text := range files {
		if store.RedactAndBoundPreview(text, len(text)) != text || store.RedactAndBoundPreview(name, len(name)) != name {
			return s, say.Errorf("资源含疑似凭据，拒绝导入")
		}
	}
	s.Files = files
	return s, nil
}

func (h *Hub) skillPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Zip   []byte
		Files map[string]string
		Node  domain.NodeID
		Query protocol.SkillSourceQuery
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil {
		http.Error(w, say.T("请核对技能来源或文件大小"), 400)
		return
	}
	var err error
	files := in.Files
	if in.Node != "" {
		var list []protocol.SkillSource
		list, err = h.sources(r.Context(), in.Node, in.Query)
		if err != nil {
			http.Error(w, reasonOr(err, say.T("设备未授权扫描该目录，或来源已变化")), http.StatusConflict)
			return
		}
		if in.Query.Skill == "" {
			writeJSON(w, 200, map[string]any{"sources": list})
			return
		}
		if len(list) != 1 {
			http.Error(w, say.T("技能来源已变化"), http.StatusConflict)
			return
		}
		files = list[0].Files
	} else if len(in.Zip) > 0 {
		files, err = skillArchive(in.Zip)
	}
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	s, err := inspectSkill(files)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, 200, map[string]any{"skill": s, "markdown": s.Markdown(), "digest": protocol.SkillDigest([]protocol.Skill{s})})
}
func (h *Hub) sources(ctx context.Context, id domain.NodeID, q protocol.SkillSourceQuery) ([]protocol.SkillSource, error) {
	var list []protocol.SkillSource
	raw, err := h.nodes.callRPC(ctx, id, protocol.MethodSkillSource, q, 8*time.Second)
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(raw, &list) != nil {
		return nil, fmt.Errorf("invalid inventory")
	}
	return list, nil
}
