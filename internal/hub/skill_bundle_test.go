package hub

import (
	"archive/zip"
	"bytes"
	"github.com/open-alex/alex/internal/protocol"
	"testing"
)

func TestSkillArchiveAndRollback(t *testing.T) {
	const md = "---\nname: docs\ndescription: project docs\n---\nreview work"
	pack := func(rel string) []byte {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		for n, val := range map[string]string{"sample/SKILL.md": md, rel: "synthetic"} {
			f, e := w.Create(n)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = f.Write([]byte(val)); e != nil {
				t.Fatal(e)
			}
		}
		if e := w.Close(); e != nil {
			t.Fatal(e)
		}
		return b.Bytes()
	}
	files, e := skillArchive(pack("sample/references/notes.md"))
	if e != nil {
		t.Fatal(e)
	}
	s, e := inspectSkill(files)
	if e != nil || !s.Valid() || s.Files["references/notes.md"] != "synthetic" {
		t.Fatal(s, e)
	}
	for _, bad := range []string{"../x", "sample/../outside", "sample/scripts/../x", "sample/script", "sample/scripts/.env", "sample/.git/config", "sample/templates/credentials.key"} {
		f, err := skillArchive(pack(bad))
		if err == nil {
			_, err = inspectSkill(f)
		}
		if err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	h := newTestHub(t)
	post := func(data map[string]any) skillLibrary {
		w := webCall(t, h, "POST", "/api/v1/settings/skills", data, nil)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		v, e := h.skillLibrary(t.Context())
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	post(map[string]any{"action": "import", "revision": 0, "markdown": md, "files": files})
	post(map[string]any{"action": "replace", "name": "docs", "revision": 1, "markdown": md + " 2"})
	v := post(map[string]any{"action": "rollback", "name": "docs", "revision": 2, "version": 1})
	if len(v.active()) != 0 || v.Items[0].Revision != 3 {
		t.Fatal("rollback must be a draft")
	}
	v = post(map[string]any{"action": "enable", "name": "docs", "revision": 3, "scope": "web"})
	if len(v.forScope("feishu")) != 0 || protocol.SkillDigest(v.forScope("web")) != protocol.SkillDigest([]protocol.Skill{s}) {
		t.Fatal("scope or version lost")
	}
}
