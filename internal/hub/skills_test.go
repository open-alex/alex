package hub

import (
	"encoding/json"
	"testing"
)

func TestManagedSkillLibrary(t *testing.T) {
	h := newTestHub(t)
	const path = "/api/v1/settings/skills"
	const text = "---\nname: day-log\ndescription: 生成日报\n---\n核对产物与回复"
	post := func(action string, n int, md string, want int) skillLibrary {
		w := webCall(t, h, "POST", path, map[string]any{"name": "day-log", "action": action, "markdown": md, "revision": n}, nil)
		if w.Code != want {
			t.Fatal(action, w.Code, w.Body.String())
		}
		var answer struct{ Library skillLibrary }
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &answer) != nil {
			t.Fatal("bad library")
		}
		return answer.Library
	}
	post("import", 0, "---\nname: bad\ndescription: test\nhooks: {}\n---\nextra", 400)
	if len(post("import", 0, text, 200).active()) != 0 {
		t.Fatal("import enabled a draft")
	}
	post("enable", 0, "", 409)
	if len(post("enable", 1, "", 200).active()) != 1 {
		t.Fatal("missing approved skill")
	}
	post("import", 2, text, 409)
	v := post("replace", 2, text+"。", 200)
	if len(v.active()) != 0 || v.Items[0].Revision != 2 {
		t.Fatal("upgrade bypassed activation")
	}
	post("enable", 3, "", 200)
	if len(post("disable", 4, "", 200).active()) != 0 {
		t.Fatal("failed to disable")
	}
}
