package hub

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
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

// The device beside the Hub has no workspace grant, so it cannot set skills up
// by itself. That must cost the owner neither the conversation nor the skill.
func TestSkillsReachADeviceThatCannotSetThemUp(t *testing.T) {
	k := newTalk(t)
	node, err := k.h.store.GetNode(t.Context(), "nod_test")
	if err != nil {
		t.Fatal(err)
	}
	node.Harnesses = append(node.Harnesses, domain.NodeHarness{Harness: domain.HarnessAgy, Status: "ready"})
	if err = k.h.store.UpsertNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	revision := 0
	enable := func(name, content string, files map[string]string) {
		t.Helper()
		k.call("POST", "/api/v1/settings/skills", map[string]any{"action": "import", "revision": revision, "files": files,
			"markdown": "---\nname: " + name + "\ndescription: 说明\n---\n" + content})
		k.call("POST", "/api/v1/settings/skills", map[string]any{"action": "enable", "revision": revision + 1, "name": name})
		revision += 2
	}
	k.answers(k.send("先聊一句", nil, nil), "好")
	enable("day-log", "写日报时先列产物", nil)

	for _, harness := range []string{"codex", "cc", "agy"} {
		cmd := k.send("写今天的日报", map[string]any{"harness": harness}, nil)
		k.wantIn(cmd.PrefixBlock, "写日报时先列产物")
		if cmd.SkillDigest != "" || len(cmd.Skills) > 0 {
			t.Errorf("%s: the device was asked to set up skills it would refuse: %+v", harness, cmd.Skills)
		}
		k.answers(cmd, "写好了")
		again := k.send("再短一点", map[string]any{"harness": harness}, nil)
		if again.SessionID != cmd.SessionID || again.ResumeRef == "" {
			t.Errorf("%s lost its session although the skills are the same", harness)
		}
		k.answers(again, "短了")
	}

	// A skill with files of its own needs a device that can lay them out.
	enable("brand-kit", "照模板排版", map[string]string{"templates/page.md": "页眉"})
	aside := func() (n int) {
		for _, m := range k.page() {
			if m.SenderType == "system" && strings.Contains(m.Content, "没有带上技能 brand-kit") {
				n++
			}
		}
		return n
	}
	cmd := k.send("排个版", nil, nil)
	k.wantIn(cmd.PrefixBlock, "写日报时先列产物")
	k.wantOut(cmd.PrefixBlock, "照模板排版")
	if aside() != 1 {
		t.Errorf("the owner was told %d times that a skill is missing, want once", aside())
	}
	k.answers(cmd, "排好了")
	k.answers(k.send("再排一次", nil, nil), "好")
	if aside() != 1 {
		t.Errorf("told %d times in the same session", aside())
	}
}

// Under a grant the device lays the skills out itself, except what the chosen
// executor has no use for.
func TestSkillsAreLaidOutUnderAGrant(t *testing.T) {
	k := newTalk(t)
	inSettings(t, k.h, "auto")
	device := k.h.nodes.conns["nod_test"]
	device.registered, device.managedCodex, device.managedVersion = true, true, 2
	for i, s := range []struct {
		name  string
		files map[string]string
	}{{"day-log", nil}, {"brand-kit", map[string]string{"templates/page.md": "页眉"}}} {
		k.call("POST", "/api/v1/settings/skills", map[string]any{"action": "import", "revision": i * 2, "files": s.files, "markdown": "---\nname: " + s.name + "\ndescription: 说明\n---\n照做"})
		k.call("POST", "/api/v1/settings/skills", map[string]any{"action": "enable", "revision": i*2 + 1, "name": s.name})
	}
	names := func(cmd protocol.DispatchCommandParams) (list []string) {
		for _, s := range cmd.Skills {
			list = append(list, s.Name)
		}
		return list
	}
	cmd := k.send("排个版", nil, nil)
	if got := names(cmd); len(got) != 2 || cmd.SkillDigest != protocol.SkillDigest(cmd.Skills) {
		t.Fatalf("Codex got %v", got)
	}
	k.answers(cmd, "好")
	cmd = k.send("排个版", map[string]any{"harness": "cc"}, nil)
	if got := names(cmd); len(got) != 1 || got[0] != "day-log" || cmd.SkillDigest != protocol.SkillDigest(cmd.Skills) {
		t.Fatalf("Claude got %v", got)
	}
	k.wantOut(cmd.PrefixBlock, "照做")
}

// Only what goes along takes up room. What stays behind for another reason must
// not push out a skill that fits.
func TestSkillsGoAlongAsLongAsTheyFit(t *testing.T) {
	k := newTalk(t)
	revision := 0
	enable := func(name string, bytes int, files map[string]string) {
		t.Helper()
		k.call("POST", "/api/v1/settings/skills", map[string]any{"action": "import", "revision": revision, "files": files,
			"markdown": "---\nname: " + name + "\ndescription: 说明\n---\n" + name + " 的做法" + strings.Repeat("x", bytes)})
		k.call("POST", "/api/v1/settings/skills", map[string]any{"action": "enable", "revision": revision + 1, "name": name})
		revision += 2
	}
	told := func(want ...string) {
		t.Helper()
		var last string
		for _, m := range k.page() {
			if m.SenderType == "system" && strings.Contains(m.Content, "没有带上技能") {
				last = m.Content
			}
		}
		if strings.Count(last, "没有带上技能") != len(want) {
			t.Errorf("told %q, want %q", last, want)
		}
		for _, w := range want {
			if !strings.Contains(last, "没有带上技能 "+w) {
				t.Errorf("told %q, want %q", last, w)
			}
		}
	}
	goes := func(want ...string) {
		t.Helper()
		cmd := k.send("写日报", nil, nil)
		for _, name := range []string{"a-kit", "b-kit", "c-kit", "d-kit", "e-short", "m-long", "n-long", "o-long", "p-long", "z-short"} {
			if got := strings.Contains(cmd.PrefixBlock, name+" 的做法"); got != slices.Contains(want, name) {
				t.Errorf("%s went along: %v", name, got)
			}
		}
		k.answers(cmd, "好")
	}
	for _, kit := range []string{"a-kit", "b-kit", "c-kit", "d-kit"} {
		enable(kit, 32_000, map[string]string{"templates/p.md": "页眉"})
	}
	enable("e-short", 2_000, nil)
	enable("z-short", 2_000, nil)
	const kits = "a-kit、b-kit、c-kit、d-kit：它带着资源文件"
	goes("e-short", "z-short")
	told(kits)
	for _, long := range []string{"m-long", "n-long", "o-long", "p-long"} {
		enable(long, 32_500, nil)
	}
	goes("e-short", "m-long", "n-long", "o-long", "z-short") // p-long would go past 128 KB, the short one after it does not
	told(kits, "p-long：启用的技能加起来太长了")
}

// What a turn waiting for its device was given may have been withdrawn since.
func TestASkillWithdrawnWhileATurnWaitsStopsIt(t *testing.T) {
	k := newTalk(t)
	inSettings(t, k.h, "auto")
	device := k.h.nodes.conns["nod_test"]
	device.registered, device.managedCodex, device.managedVersion = true, true, 2
	k.call("POST", "/api/v1/settings/skills", map[string]any{"action": "import", "revision": 0, "markdown": "---\nname: day-log\ndescription: 说明\n---\n照做"})
	k.call("POST", "/api/v1/settings/skills", map[string]any{"action": "enable", "revision": 1, "name": "day-log"})
	cmd := k.send("写日报", nil, nil)
	if len(cmd.Skills) != 1 {
		t.Fatalf("got %+v", cmd.Skills)
	}
	k.call("POST", "/api/v1/settings/skills", map[string]any{"action": "disable", "revision": 2, "name": "day-log"})
	if err := k.h.sendQueued(t.Context(), "nod_test", cmd); err == nil || !strings.Contains(err.Error(), "技能授权已更改") {
		t.Errorf("sent after the skill was withdrawn: %v", err)
	}
}

func TestPortableSkillResourcesFollowTheOwner(t *testing.T) {
	k := newTalk(t)
	inSettings(t, k.h, "auto")
	device := k.h.nodes.conns["nod_test"]
	device.registered, device.managedCodex, device.managedVersion = true, true, 3
	enable := func(i int, name string, files map[string]string) {
		t.Helper()
		k.call("POST", "/api/v1/settings/skills", map[string]any{"action": "import", "revision": i * 2, "files": files, "markdown": "---\nname: " + name + "\ndescription: 示例\n---\n按模板写"})
		k.call("POST", "/api/v1/settings/skills", map[string]any{"action": "enable", "revision": i*2 + 1, "name": name, "read_as_text": true})
	}
	enable(0, "day-log", map[string]string{"templates/page.md": "先列产物"})
	enable(1, "needs-script", map[string]string{"scripts/run.sh": "not a command"})
	enable(2, "too-large", map[string]string{"assets/pages.md": strings.Repeat("x", 128<<10)})
	enable(3, "zz-short", nil)
	for _, harness := range []domain.HarnessKind{domain.HarnessCC, domain.HarnessPi, domain.HarnessCodex} {
		for _, owner := range []bool{true, false} {
			c, err := k.h.selectSkills(t.Context(), "nod_test", harness, domain.PermPlan, "", owner)
			if err != nil {
				t.Fatal(err)
			}
			if !owner {
				if len(c.list) > 0 || c.aside != "" || c.text != "" {
					t.Fatal("外部会话得到了技能", harness)
				}
				continue
			}
			if c.digest != protocol.SkillDigest(c.list) {
				t.Fatal("wrong digest", harness)
			}
			if harness == domain.HarnessCodex {
				if len(c.list) != 4 {
					t.Fatal("文件执行器漏发", harness)
				}
				continue
			}
			if len(c.list) != 2 || c.list[0].Files["templates/page.md"] != "先列产物" || c.list[1].Name != "zz-short" || !strings.Contains(c.aside, "needs-script") || !strings.Contains(c.aside, "too-large") {
				t.Errorf("只读模板和短技能应当下发，脚本和超长内容应给说明，实际 %s %d 项 %q", harness, len(c.list), c.aside)
			}
		}
	}
}

func TestTextResourcesNeedExplicitConsentAndAreRevocable(t *testing.T) {
	k := newTalk(t)
	inSettings(t, k.h, "auto")
	device := k.h.nodes.conns["nod_test"]
	device.registered, device.managedCodex, device.managedVersion = true, true, protocol.ManagedTextResources
	const path = "/api/v1/settings/skills"
	k.call("POST", path, map[string]any{"action": "import", "revision": 0, "files": map[string]string{"references/body.txt": "只读示例"}, "markdown": "---\nname: guide\ndescription: 说明\n---\n核对说明"})
	want := func(n int) {
		t.Helper()
		c, err := k.h.selectSkills(t.Context(), "nod_test", domain.HarnessCC, domain.PermPlan, "", true)
		if err != nil || len(c.list) != n {
			t.Fatal(n, c.list, err)
		}
	}
	k.call("POST", path, map[string]any{"action": "enable", "revision": 1, "name": "guide"})
	want(0)
	k.call("POST", path, map[string]any{"action": "disable", "revision": 2, "name": "guide"})
	k.call("POST", path, map[string]any{"action": "enable", "revision": 3, "name": "guide", "read_as_text": true})
	want(1)
	device.managedVersion = 2
	want(0)
	device.managedVersion = protocol.ManagedTextResources
	cmd := k.send("请核对", map[string]any{"harness": "cc"}, nil)
	if len(cmd.Skills) != 1 || cmd.Skills[0].Files["references/body.txt"] != "只读示例" || strings.Contains(cmd.PrefixBlock, "只读示例") {
		t.Fatal("技能资源没有按版本单独下发")
	}
	k.answers(cmd, "已核对。")
	k.call("POST", path, map[string]any{"action": "disable", "revision": 4, "name": "guide"})
	want(0)
	if err := k.h.sendQueued(t.Context(), "nod_test", cmd); err == nil || !strings.Contains(err.Error(), "技能授权已更改") {
		t.Fatalf("旧任务仍能使用撤销的资源: %v", err)
	}
}
