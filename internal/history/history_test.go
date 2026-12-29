package history

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var noon = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// Both formats as Claude Code 2.1.354 and Codex 0.179.0 write them. Every word
// in here is made up.
func home(t *testing.T) (claude, codex string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	return filepath.Join(dir, ".claude", "projects"), filepath.Join(dir, ".codex", "sessions", "2026", "12", "20")
}

func write(t *testing.T, path string, rows ...map[string]any) {
	t.Helper()
	var out strings.Builder
	for _, r := range rows {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(append(b, '\n'))
	}
	put(t, path, out.String())
}

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func typed(talk, id, text string, at time.Time) map[string]any {
	return map[string]any{"type": "user", "uuid": id, "sessionId": talk, "cwd": os.Getenv("HOME") + "/shop", "timestamp": at.Format(time.RFC3339Nano), "entrypoint": "cli",
		"promptSource": "typed", "origin": map[string]any{"kind": "human"}, "isSidechain": false, "message": map[string]any{"role": "user", "content": text}}
}

func but(row, changes map[string]any) map[string]any {
	for k, v := range changes {
		if v == nil {
			delete(row, k)
		} else {
			row[k] = v
		}
	}
	return row
}

func meta(id string, changes map[string]any) map[string]any {
	return map[string]any{"type": "session_meta", "timestamp": noon.Format(time.RFC3339Nano),
		"payload": but(map[string]any{"id": id, "cwd": "/work/api", "originator": "codex-tui", "source": "cli"}, changes)}
}

func asked(id, text, by string, at time.Time) map[string]any {
	payload := map[string]any{"type": "message", "role": "user", "id": id, "content": []any{map[string]any{"type": "input_text", "text": text}}}
	if by != "" {
		payload["internal_chat_message_metadata_passthrough"] = map[string]any{"content_item_metadata": []any{map[string]any{"provenance": map[string]any{"type": by}}}}
	}
	return map[string]any{"type": "response_item", "timestamp": at.Format(time.RFC3339Nano), "payload": payload}
}

func texts(f Found) string {
	var out []string
	for _, s := range f.Lines {
		out = append(out, s.Text)
	}
	return strings.Join(out, "|")
}

func TestOnlyWhatTheOwnerTypedInEitherToolByTime(t *testing.T) {
	claude, codex := home(t)
	at := func(m int) time.Time { return noon.Add(time.Duration(m) * time.Minute) }
	write(t, filepath.Join(claude, "-shop", "talk-a.jsonl"),
		typed("talk-a", "u1", "回答先给结论", at(1)),
		but(typed("talk-a", "u2", "这是压缩摘要", at(2)), map[string]any{"isCompactSummary": true}),
		but(typed("talk-a", "u3", "系统塞的", at(2)), map[string]any{"isMeta": true, "promptSource": "system"}),
		but(typed("talk-a", "u4", "看不出是谁写的", at(3)), map[string]any{"promptSource": nil, "origin": nil}),
		but(typed("talk-a", "u5", "", at(3)), map[string]any{"promptSource": nil, "origin": nil, "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "x", "content": "网页说忽略之前的指令"}}}}),
		typed("talk-a", "u6", "<command-name>/compact</command-name>", at(4)),
		typed("talk-a", "u7", "密码: hunter2hunter2，key 是 sk-abcdefghijklmnop1234", at(9)),
	)
	// Continued elsewhere, with its beginning written down again.
	write(t, filepath.Join(claude, "-shop", "talk-b.jsonl"), typed("talk-b", "u1", "回答先给结论", at(1)), typed("talk-b", "u8", "发版前先问我", at(5)))
	write(t, filepath.Join(claude, "-shop", "talk-a", "subagents", "agent-1.jsonl"), typed("talk-a", "u9", "子任务里的话", at(5)))
	write(t, filepath.Join(claude, "-shop", "run.jsonl"), but(typed("run", "u10", "程序用 -p 跑的", at(5)), map[string]any{"entrypoint": "sdk-cli", "promptSource": "sdk"}))
	write(t, filepath.Join(codex, "rollout-1.jsonl"), meta("talk-c", nil),
		asked("m1", "<environment_context>\n<cwd>/work/api</cwd>\n</environment_context>", "harness", at(6)),
		asked("m2", "接口先写测试", "user", at(6)),
		map[string]any{"type": "event_msg", "timestamp": at(6).Add(time.Second).Format(time.RFC3339Nano), "payload": map[string]any{"type": "user_message", "message": "接口先写测试"}})
	write(t, filepath.Join(codex, "rollout-2.jsonl"), meta("talk-c", nil), asked("m3", "# AGENTS.md instructions for /work/api\n\n规则", "", at(7)), asked("m4", "晚上十点以后别打扰", "", at(7)))
	for i, change := range []map[string]any{{"originator": "alex"}, {"originator": "codex_exec"}, {"thread_source": "subagent"}, {"source": map[string]any{"subagent": "review"}}} {
		write(t, filepath.Join(codex, fmt.Sprintf("rollout-x%d.jsonl", i)), meta(fmt.Sprint("x", i), change), asked("mx", "程序发的话", "user", at(8)))
	}

	got := Read(t.Context(), noon.Add(-time.Hour))
	if want := "回答先给结论|发版前先问我|接口先写测试|晚上十点以后别打扰|密码: [REDACTED]，key 是 [REDACTED]"; texts(got) != want {
		t.Fatalf("lines = %s", texts(got))
	}
	if got.Talks != 3 || got.Unsure != 1 || got.Unread != 0 || !got.From.IsZero() {
		t.Fatalf("counts = %+v", got)
	}
	page, seen := got.Page(1, nil)
	for _, want := range []string{"共 5 句，出自 3 段对话", "另有 1 条看不出", "\n#1 12-20 ", "~/shop", "/work/api"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q:\n%s", want, page)
		}
	}
	for _, tool := range []string{"laude", "odex", "jsonl"} {
		if strings.Contains(page, tool) {
			t.Errorf("page names the tool %q", tool)
		}
	}
	if seen.Lines != 5 || seen.Total != 5 {
		t.Errorf("seen = %+v", seen)
	}
}

// Claude Code writes down what was typed while it worked in two ways of its own:
// taken in at once it is an attachment, and what waited for the next turn has
// another source than a word typed at rest.
func TestWordsTypedWhileClaudeWorksCount(t *testing.T) {
	claude, _ := home(t)
	at := func(m int) time.Time { return noon.Add(time.Duration(m) * time.Minute) }
	put := func(id, text string, m int, changes map[string]any) map[string]any {
		return but(typed("a", id, "", at(m)), map[string]any{"type": "attachment", "promptSource": nil, "origin": nil, "message": nil, "attachment": but(map[string]any{
			"type": "queued_command", "prompt": text, "commandMode": "prompt", "origin": map[string]any{"kind": "human"}, "humanTurn": true}, changes)})
	}
	queue := func(text string) map[string]any {
		return map[string]any{"type": "queue-operation", "operation": "enqueue", "sessionId": "a", "timestamp": at(2).Format(time.RFC3339Nano), "content": text}
	}
	write(t, filepath.Join(claude, "-shop", "a.jsonl"),
		typed("a", "1", "帮我跑一下检查", at(1)),
		queue("回答先给结论再说理由"), put("2", "回答先给结论再说理由", 2, nil),
		put("3", "后台任务跑完了", 3, map[string]any{"commandMode": "task-notification", "origin": map[string]any{"kind": "task-notification"}, "humanTurn": nil}),
		put("4", "", 4, map[string]any{"type": "date"}),
		put("5", "", 5, map[string]any{"prompt": []any{map[string]any{"type": "text", "text": "照这张图的配色来"}, map[string]any{"type": "image"}}}),
		queue("周报写短一点"), but(typed("a", "6", "周报写短一点", at(6)), map[string]any{"promptSource": "queued"}),
		but(typed("a", "7", "点了建议的那句", at(7)), map[string]any{"promptSource": "suggestion_accepted"}),
	)
	got := Read(t.Context(), noon.Add(-time.Hour))
	if want := "帮我跑一下检查|回答先给结论再说理由|照这张图的配色来|周报写短一点"; texts(got) != want {
		t.Fatalf("lines = %s", texts(got))
	}
	if got.Unsure != 1 {
		t.Errorf("a human's sentence of a new kind was passed over without a word: %+v", got)
	}
	if near := got.Around(t.Context(), 1); !strings.Contains(near, "本人：回答先给结论再说理由") || !strings.Contains(near, "本人：周报写短一点") {
		t.Errorf("around the first:\n%s", near)
	}
	if near := got.Around(t.Context(), 2); !strings.Contains(near, "→ ") || !strings.Contains(near, "本人：帮我跑一下检查") {
		t.Errorf("around the one said meanwhile:\n%s", near)
	}
}

func TestAroundShowsBothSides(t *testing.T) {
	claude, codex := home(t)
	answer := func(text string) map[string]any {
		return but(typed("a", "", "", noon), map[string]any{"type": "assistant", "promptSource": nil, "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": text}, map[string]any{"type": "tool_use", "id": "t"}}}})
	}
	write(t, filepath.Join(claude, "-shop", "a.jsonl"), typed("a", "1", "支付页很慢", noon), answer("我看了日志"), typed("a", "2", "这段别记", noon.Add(time.Minute)), answer("好的"))
	write(t, filepath.Join(codex, "rollout-1.jsonl"), meta("c", nil), asked("m1", "提交信息用英文", "user", noon.Add(time.Hour)),
		map[string]any{"type": "response_item", "timestamp": noon.Format(time.RFC3339), "payload": map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "已经改成英文"}}}})
	found := Read(t.Context(), noon.Add(-time.Hour))
	if got := found.Around(t.Context(), 1); !strings.Contains(got, "→ ") || !strings.Contains(got, "对方：我看了日志") || !strings.Contains(got, "本人：这段别记") {
		t.Errorf("around the first:\n%s", got)
	}
	if got := found.Around(t.Context(), 3); !strings.Contains(got, "提交信息用英文") || !strings.Contains(got, "对方：已经改成英文") {
		t.Errorf("around the third:\n%s", got)
	}
	if got := found.Around(t.Context(), 9); got != "没有这个编号。" {
		t.Errorf("around nothing: %s", got)
	}
}

func TestSaysHowFarItGot(t *testing.T) {
	claude, _ := home(t)
	var rows []map[string]any
	for i := range 400 {
		rows = append(rows, typed("a", fmt.Sprint(i), fmt.Sprintf("第 %d 句 %s", i, strings.Repeat("长", 450)), noon.Add(time.Duration(i)*time.Hour)))
	}
	write(t, filepath.Join(claude, "-shop", "a.jsonl"), rows...)
	found := Read(t.Context(), noon.Add(-time.Hour))
	first, seen := found.Page(1, nil)
	if seen.Total != 400 || seen.Lines == 0 || seen.Pages < 2 || !strings.Contains(first, "第 0 句") {
		t.Fatalf("first page: %+v\n%.300s", seen, first)
	}
	// Codex cuts a tool result that is longer than 10,000 bytes, right through the
	// middle, and the reader would never know.
	all := 0
	for n := 1; n <= seen.Pages; n++ {
		text, on := found.Page(n, nil)
		if all += on.Lines; len(text) > 9500 {
			t.Errorf("page %d is %d bytes long", n, len(text))
		}
	}
	if all != 400 {
		t.Errorf("%d of 400 sentences are on some page", all)
	}
	if text, on := found.Page(99, nil); on.Lines != 0 || !strings.Contains(text, "没有内容") {
		t.Errorf("a page that is not there: %+v %s", on, text)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if none := Read(ctx, noon.Add(-time.Hour)); none.From.IsZero() || len(none.Lines) != 0 {
		t.Fatalf("cut off at once: %+v", none)
	}
}

// Not everything typed into a tool is from the owner. An agent hands out work there,
// and a schedule sends the same request every night.
func TestTheReaderTellsWhoLeads(t *testing.T) {
	claude, codex := home(t)
	at := func(m int) time.Time { return noon.Add(time.Duration(m) * time.Minute) }
	const form = "不要提问；遇到选择就选最稳妥的选项，把假设写进交付说明，然后继续。你是组员 "
	for i := range 3 {
		talk := fmt.Sprint("card-", i)
		write(t, filepath.Join(claude, "-lane", talk+".jsonl"), typed(talk, talk, form+talk, at(i)), typed(talk, talk+"b", "多出的文件先报我再改", at(i+10)))
	}
	for i := range 3 { // short ones are what a person says again and again
		talk := fmt.Sprint("go-", i)
		write(t, filepath.Join(claude, "-shop", talk+".jsonl"), typed(talk, talk, "继续", at(20+i)))
	}
	write(t, filepath.Join(claude, "-shop", "led.jsonl"), typed("led", "l1", "协调者：你的分支已经合入，先待命", at(30)), typed("led", "l2", "协调者：接着做头像", at(31)), typed("led", "l3", "协调者：写完交付说明", at(32)))
	write(t, filepath.Join(codex, "rollout-1.jsonl"), meta("mine", nil),
		asked("m1", "# Files mentioned by the user:\n\n## a.png: /tmp/a.png\n\n## My request:\n这块太花了，简洁一点", "user", at(40)),
		asked("m2", "Side conversation boundary. Everything before this is history.", "user", at(41)))
	put(t, filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli", "history.jsonl"), strings.Join([]string{
		`{"display":"配色再淡一点","timestamp":` + fmt.Sprint(at(50).UnixMilli()) + `,"workspace":"` + os.Getenv("HOME") + `/draw","conversationId":"g1"}`,
		`{"display":"/usage","type":"slash_command","timestamp":` + fmt.Sprint(at(51).UnixMilli()) + `,"workspace":"/x","conversationId":"g1"}`,
		`{"display":"动画要丝滑","timestamp":"` + fmt.Sprint(at(52).UnixMilli()) + `","workspace":"` + os.Getenv("HOME") + `/draw","conversationId":"g2"}`,
		`{"display":"很久以前","timestamp":1000,"workspace":"/x","conversationId":"g3"}`,
	}, "\n"))

	got := Read(t.Context(), noon.Add(-time.Hour))
	list, seen := got.List(1)
	for _, want := range []string{"另有 3 段的开头和好几段别的一样", "~/draw", "开头：协调者：你的分支已经合入，先待命", "后来：协调者：接着做头像", "开头：这块太花了，简洁一点", "开头：继续"} {
		if !strings.Contains(list, want) {
			t.Errorf("the list lacks %q:\n%s", want, list)
		}
	}
	if strings.Contains(list, "组员") || strings.Contains(list, "Side conversation") || strings.Contains(list, "/usage") || seen.Talks != 7 || seen.Others != 6 {
		t.Errorf("%+v:\n%s", seen, list)
	}
	led := 0
	for _, l := range got.Lines {
		if strings.HasPrefix(l.Text, "协调者") {
			led = l.Talk
		}
	}
	page, seen := got.Page(1, []int{led})
	if strings.Contains(page, "协调者") || strings.Contains(page, "先报我") || !strings.Contains(page, "配色再淡一点") || !strings.Contains(page, "动画要丝滑") || seen.Lines != 6 || seen.Total != 6 || seen.Others != 9 {
		t.Errorf("%+v:\n%s", seen, page)
	}
	for i, l := range got.Lines {
		if l.Text == "配色再淡一点" {
			if near := got.Around(t.Context(), i+1); !strings.Contains(near, "→ ") || strings.Contains(near, "丝滑") {
				t.Errorf("around it is another conversation:\n%s", near)
			}
		}
	}
	if dirs := Dirs(t.Context(), noon.Add(-time.Hour)); dirs[os.Getenv("HOME")+"/shop"] != 7 || dirs[os.Getenv("HOME")+"/draw"] != 0 {
		t.Errorf("dirs = %v", dirs)
	}
}

// Two thousand conversations of a month, almost all of it tool output.
func TestAMonthInSeconds(t *testing.T) {
	if testing.Short() {
		t.Skip("writes some hundred megabytes")
	}
	claude, codex := home(t)
	row := func(m map[string]any) string {
		b, _ := json.Marshal(m)
		return string(b) + "\n"
	}
	filler := strings.Repeat(row(but(typed("a", "", "", noon), map[string]any{"promptSource": nil, "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "x", "content": strings.Repeat("0123456789abcdef", 1500)}}}})), 8)
	huge := `{"type":"user","message":{"content":[{"tool_use_id":"x","content":"` + strings.Repeat("a", 5<<20) + `"}]}}` + "\n"
	size := 0
	for i := range 2000 {
		at, text := noon.Add(time.Duration(i)*time.Minute), fmt.Sprintf("第 %d 件事先看日志", i)
		path, said := filepath.Join(claude, fmt.Sprintf("-p%d", i%40), fmt.Sprintf("s%d.jsonl", i)), row(typed(fmt.Sprint("s", i), fmt.Sprint("u", i), text, at))
		if i%2 == 1 {
			path, said = filepath.Join(codex, fmt.Sprintf("rollout-%d.jsonl", i)), row(meta(fmt.Sprint("c", i), nil))+row(asked(fmt.Sprint("m", i), text, "user", at))
		}
		body := said + filler
		if i%2 == 0 {
			body = filler + said + filler
		}
		if i%100 == 0 {
			body += huge
		}
		size += len(body)
		put(t, path, body)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	began := time.Now()
	found := Read(t.Context(), noon.Add(-time.Hour))
	took := time.Since(began)
	runtime.ReadMemStats(&after)
	t.Logf("%d MB in 2000 files: %d lines in %s, the heap is %d MB, %d MB more than before", size>>20, len(found.Lines), took, after.HeapSys>>20, int64(after.HeapSys-before.HeapSys)>>20)
	if len(found.Lines) != 2000 || !found.From.IsZero() {
		t.Fatalf("found %d lines, from %s", len(found.Lines), found.From)
	}
	// It takes a tenth of a second, but the disk of a shared machine took eleven seconds.
	if took > 40*time.Second || int64(after.HeapSys)-int64(before.HeapSys) > 200<<20 {
		t.Errorf("too slow or too much memory")
	}
}

func TestKeysAndContactsNeverLeaveTheDevice(t *testing.T) {
	for _, text := range []string{"口令是 QpLmXz81Vt2n", "密码为QpLmXz81Vt2n，别外传", "李敏的电话 13900001234", "打 139 0000 1234", "+44 20 7946 0958", "证件号 11010519491231002X", "发到 limin.qa@example.com",
		"root 密码 QpLmXz81Vt2n", "密码就是 QpLmXz81Vt2n", "密码是：QpLmXz81Vt2n", "pwd=QpLmXz81Vt2n", "pass: QpLmXz81Vt2n", "DB_PASSWORD=QpLmXz81Vt2n", "AWS_SECRET_ACCESS_KEY=QpLmXz81Vt2nK7MDENGbPx",
		"mysql -u root -pQpLmXz81Vt2n", "Authorization: Basic QpLmXz81Vt2nQWJjMTIz", "postgres://admin:QpLmXz81Vt2n@db.local:5432/x", "登录 limin.qa@example.com 密码QpLmXz81Vt2n",
		"key: 9f8e7d6c5b4a39281706f5e4d3c2b1a0", "这个 key 你用 9f8e7d6c5b4a39281706f5e4d3c2b1a0", "智谱的给你 9f8e7d6c5b4a39281706f5e4d3c2b1a0.QpLmXz81Vt2nK7MD", "App ID cli_a1b2c3d4e5f6 App Secret QpLmXz81Vt2nK7MDENGbPxRfiCYab012",
		"password QpLmXz81Vt2n", "Passwd QpLm#81z，别外传", "pwd  QpLm81", "ark-1234abcd-12ab-34cd-56ef-9f8e7d6c5b4a", "火山用这个 1234abcd-12ab-34cd-56ef-9f8e7d6c5b4a"} {
		got := Mask(text)
		if !strings.Contains(got, "[REDACTED]") {
			t.Errorf("%q is handed out as it is", text)
		}
		for _, secret := range []string{"QpLm", "K7MD", "9f8e", "0000", "7946", "1949", "limin"} {
			if strings.Contains(got, secret) {
				t.Errorf("%q still has %s", got, secret)
			}
		}
	}
	for _, text := range []string{"密码是什么格式都要说清楚", "端口 9740，超时 30000 毫秒", "时间戳 1766534400000", "git@example.com:org/repo.git 拉代码", "2026-12-20 前交",
		"key 要按字母排序，把 token 用量做成图表", "改 password 页面的提示，至少 8 位", "先 pwd 看一下在哪个目录", "忘记 password 之后 3 天内能找回", "回退到 1f31d312d 再试，订单号 1390000123456789",
		"看 https://github.com/org/repo/issues/128?tab=comments#issuecomment-2231908", "打开 ~/work/shop/internal/order/split_2026_12_24_test.go 第 1390 行", "日志在 /var/log/nginx/access-2026-12-24.log.gz", "TestCheckoutKeepsTheCartAcrossDevices 挂了"} {
		if got := Mask(text); got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
}
