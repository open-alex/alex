package hub

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// talk is one conversation of the owner. The test speaks for the device.
type talk struct {
	*testing.T
	h     *Hub
	cmds  <-chan protocol.DispatchCommandParams
	tid   domain.ThreadID
	tools int
}

func newTalk(t *testing.T) *talk {
	t.Helper()
	cmds := make(chan protocol.DispatchCommandParams, 8)
	h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, cmds)
	t.Cleanup(func() { h.StopFeishu(context.Background()) })
	h.cfg.HomeDir = t.TempDir()
	node, err := h.store.GetNode(t.Context(), "nod_test")
	if err != nil {
		t.Fatal(err)
	}
	node.Harnesses = append(node.Harnesses, domain.NodeHarness{Harness: domain.HarnessCC, Status: "ready", Capabilities: map[string]any{"asks": true}})
	if err = h.store.UpsertNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	k := &talk{T: t, h: h, cmds: cmds}
	k.call("PUT", "/api/v1/settings", map[string]any{"revision": "new", "name": "林舟", "style": "先给结论\n少用术语", "on": true})
	return k
}

func (k *talk) call(method, path string, body any) []byte {
	k.Helper()
	w := webCall(k.T, k.h, method, path, body, nil)
	if w.Code != 200 {
		k.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	return w.Body.Bytes()
}

// send is one sentence typed on the page, with what else the page sends along.
func (k *talk) send(text string, more map[string]any, via func(*http.Request)) protocol.DispatchCommandParams {
	k.Helper()
	body := map[string]any{"prompt": text, "node": "TestNode", "harness": "codex", "thread_id": k.tid}
	for key, v := range more {
		body[key] = v
	}
	if w := webCall(k.T, k.h, "POST", "/api/v1/chat/send", body, via); w.Code != 200 {
		k.Fatalf("%s: %d %s", text, w.Code, w.Body)
	}
	return k.heard()
}

func (k *talk) heard() protocol.DispatchCommandParams {
	k.Helper()
	cmd := nextDispatch(k.T, k.cmds)
	if k.tid != "" && cmd.ThreadID != k.tid {
		k.Fatalf("moved to another conversation: %s", cmd.ThreadID)
	}
	k.tid = cmd.ThreadID
	return cmd
}

func (k *talk) event(cmd protocol.DispatchCommandParams, kind string, payload map[string]any) {
	raw, _ := json.Marshal(ending(cmd, payload))
	k.h.handleNodeEvent(k.Context(), protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: kind, Payload: raw})
}

func (k *talk) starts(cmd protocol.DispatchCommandParams) {
	k.event(cmd, protocol.EventSessionStarted, map[string]any{"cli_session_ref": "native-" + string(cmd.SessionID)})
}

func (k *talk) runs(cmd protocol.DispatchCommandParams, kind, tool, target, input, output, status string) {
	k.tools++
	k.event(cmd, protocol.EventToolCompleted, map[string]any{"id": "call_" + strings.Repeat("i", k.tools), "kind": kind, "tool": tool, "target": target,
		"input_preview": input, "output_preview": output, "status": status})
}

func (k *talk) answers(cmd protocol.DispatchCommandParams, text string) {
	k.starts(cmd)
	k.event(cmd, protocol.EventAssistantMessage, map[string]any{"text": text})
	k.event(cmd, protocol.EventSessionCompleted, map[string]any{})
}

func (k *talk) fails(cmd protocol.DispatchCommandParams, class, message string) {
	k.starts(cmd)
	k.event(cmd, protocol.EventSessionError, map[string]any{"error_class": class, "message": message})
}

func (k *talk) page() []domain.Message {
	k.Helper()
	list, err := k.h.store.ListMessages(k.Context(), k.tid, 0)
	if err != nil {
		k.Fatal(err)
	}
	return list
}

// told lists what the conversation says about new sessions.
func (k *talk) told() []string {
	k.Helper()
	var lines []string
	for _, m := range k.page() {
		if m.SenderType == "system" && strings.Contains(m.Content, "新会话") {
			lines = append(lines, m.Content)
		}
	}
	return lines
}

func (k *talk) wantTold(want ...string) {
	k.Helper()
	if got := k.told(); !slices.Equal(got, want) {
		k.Fatalf("the conversation says\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func (k *talk) wantIn(text string, want ...string) {
	k.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			k.Errorf("missing %q in\n%s", w, text)
		}
	}
}

func (k *talk) wantOut(text string, bad ...string) {
	k.Helper()
	for _, b := range bad {
		if strings.Contains(text, b) {
			k.Errorf("%q got into\n%s", b, text)
		}
	}
}

const (
	carried    = "。最初的要求、改过的文件和最近几轮对话已经带过去。"
	notCarried = "。之前的内容没有带过去。"
)

// The owner has Codex change a file, one attempt fails, and Claude takes over.
// Claude has to know the goal, the file, the failure and the last three rounds,
// but no secret, nothing the owner withdrew and nothing Alex said for itself.
func TestSwitchingExecutorsHandsOverTheWork(t *testing.T) {
	k := newTalk(t)
	const goal = "给导出加上重试，端口用 8080，先别动登录页"
	k.answers(k.send(goal, nil, nil), "明白，只改导出")
	k.answers(k.send("现状怎么样", nil, nil), "older answer，现在没有重试")

	work := k.send("加上重试", nil, nil)
	if work.ResumeRef == "" || work.LedgerBlock != "" {
		t.Fatalf("an ordinary follow-up was handed something: %+v", work)
	}
	k.runs(work, "file", "Read", "docs/only-read.md", "", "", "ok")
	k.runs(work, "file", "file_change", "export/a.go", `[{"path":"export/a.go","kind":"update"},{"path":"export/b.go","kind":"add"}]`, "", "ok")
	k.runs(work, "command", "shell", "go test ./export", "go test ./export", "want 3 retries, got 1\nexit status 1", "error")
	k.runs(work, "command", "shell", "deploy --check", "deploy --check", "DB_PASSWORD=hunter2hunter2 used https://ops:pa55word@db.example", "ok")
	k.answers(work, "改了 a.go，测试还没过。密钥 sk-exampleexampleexample，登录口令是 correct-horse")

	taken := k.send("顺便告诉你我的门牌号", nil, nil)
	k.runs(taken, "command", "shell", "grep 1207 address.txt", "", "", "error")
	k.answers(taken, "门牌号 1207 记住了")
	k.recall("顺便告诉你我的门牌号")
	k.answers(k.send("换成指数退避", nil, nil), "已改成指数退避")
	k.fails(k.send("再跑一次测试", nil, nil), string(domain.ErrProtocol), "503 upstream unavailable")

	taken = k.send("继续改", map[string]any{"harness": "cc"}, nil)
	if taken.Harness != domain.HarnessCC || taken.ResumeRef != "" {
		t.Fatalf("not a new Claude session: %+v", taken)
	}
	note := taken.LedgerBlock
	k.wantIn(note, goal, "export/a.go", "export/b.go", "go test ./export", "want 3 retries, got 1", "加上重试", "改了 a.go，测试还没过", "换成指数退避", "已改成指数退避", "再跑一次测试", "中途报错", "执行器从 Codex 换成了 Claude Code")
	k.wantOut(note, "older answer", "only-read", "sk-example", "correct-horse", "hunter2", "pa55word", "门牌号", "1207", "503 upstream", "继续改", "ses_")
	k.wantOut(taken.PrefixBlock+taken.UserPrompt, "指数退避")
	k.wantTold("已换新会话，原因是执行器从 Codex 换成了 Claude Code" + carried)
	sess, err := k.h.store.GetSession(t.Context(), taken.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	ledger, _ := json.Marshal(sess.Ledger)
	k.wantOut(string(ledger), "指数退避")
	k.answers(taken, "接着改完了，测试过了")

	next := k.send("再加一条日志", map[string]any{"harness": "cc"}, nil)
	if next.SessionID != taken.SessionID || next.ResumeRef == "" || strings.Contains(next.LedgerBlock, "指数退避") {
		t.Fatalf("handed over twice: %+v", next)
	}
	k.answers(next, "日志加好了")

	where := k.send("现在到哪了", map[string]any{"harness": "cc", "permission_mode": "plan"}, nil)
	k.wantIn(where.LedgerBlock, goal, "export/a.go", "再跑一次测试", "接着改完了，测试过了", "日志加好了")
	k.wantOut(where.LedgerBlock, "1207", "hunter2")
	k.wantTold("已换新会话，原因是执行器从 Codex 换成了 Claude Code"+carried, "已换新会话，原因是换了权限"+carried)
}

func TestScrubTakesSecretsAndLeavesTheRest(t *testing.T) {
	const key = "blue-whale-77"
	for _, text := range []string{
		"密码是 " + key, "口令：" + key, "登录密钥 `" + key + "`", "验证码为" + key, "password: " + key + "，别外传", "DB_PASSWORD='" + key + "'",
		`{"api_key":"` + key + `","user":"lin"}`, `{\"token\": \"` + key + `\"}`, "deploy --token " + key + " --dry-run", "curl -H 'Authorization: Basic " + key + "' https://a.example",
		"postgres://ops:" + key + "@db.example/app", "-----BEGIN RSA PRIVATE KEY-----\n" + key + "\n-----END RSA PRIVATE KEY-----", "-----BEGIN PRIVATE KEY-----\n" + key,
	} {
		if got := scrub(text); strings.Contains(got, key) || !strings.Contains(got, "[REDACTED]") {
			t.Errorf("%s\nbecame %s", text, got)
		}
	}
	for _, token := range []string{"ghp_", "gho_", "github_pat_", "glpat-", "xoxb-", "AKIA", "AIza", "sk-", "Bearer "} {
		if got := scrub("用这个 " + token + "A1B2C3D4E5F6G7H8I9J0 试试"); strings.Contains(got, "E5F6") || !strings.HasSuffix(got, " 试试") {
			t.Errorf("%s got through: %s", token, got)
		}
	}
	for _, text := range []string{"密码为空时要报错", "密码：首次登录后再改", "忘记密码的入口放哪", "password reset flow", "token usage is high", `if password == "" {`, "token := next()", "端口用 8080，见 https://a.example:8443/x"} {
		if got := scrub(text); got != text {
			t.Errorf("%s\nbecame %s", text, got)
		}
	}
}

// People write a secret down in many ways, and so do programs. In each of these
// KEY stands for one, and what is around it still says what the line is about.
func TestScrubKnowsHowSecretsAreWritten(t *testing.T) {
	const long = "A1b2C3d4E5f6G7h8I9j0K1l2"
	for _, tc := range []struct{ text, want string }{
		{"密码是：KEY", "密码是：[REDACTED]"},
		{"密码改成 KEY，记得同步", "密码改成 [REDACTED]，记得同步"},
		{"密码设为KEY", "密码设为[REDACTED]"},
		{"密码就用 KEY 吧", "密码就用 [REDACTED] 吧"},
		{"密码现在是 KEY", "密码现在是 [REDACTED]"},
		{"新密码是「KEY prod」", "新密码是「[REDACTED]」"},
		{"数据库密码（测试环境）：KEY", "数据库密码（测试环境）：[REDACTED]"},
		{"账号密码：admin / KEY", "账号密码：[REDACTED]"},
		{"密码从 KEY 改成 KEY 了", "密码从 [REDACTED] 改成 [REDACTED] 了"},
		{"API Key: KEY", "API Key: [REDACTED]"},
		{"API key 是 KEY", "API key 是 [REDACTED]"},
		{"token 是 KEY", "token 是 [REDACTED]"},
		{"token 用 KEY", "token 用 [REDACTED]"},
		{"the password is KEY, keep it", "the password is [REDACTED] keep it"},
		{"I set the password to KEY", "I set the password to [REDACTED]"},
		{"the token is `KEY`", "the token is `[REDACTED]`"},
		{"passphrase: KEY", "passphrase: [REDACTED]"},
		{"DB_PASS=KEY", "DB_PASS=[REDACTED]"},
		{"user=ops pass=KEY host=db", "user=ops pass=[REDACTED] host=db"},
		{`auth: { user: "ops", pass: "KEY" }`, `auth: { user: "ops", pass: "[REDACTED]" }`},
		{"MYSQL_PWD=KEY mysql", "MYSQL_PWD=[REDACTED] mysql"},
		{`password := "KEY prod"`, `password := "[REDACTED]"`},
		{`smtpPass: "KEY"`, `smtpPass: "[REDACTED]"`},
		{"PASS=KEY make", "PASS=[REDACTED] make"},
		{"AccountKey=KEY", "AccountKey=[REDACTED]"},
		{"<password>KEY</password>", "<password>[REDACTED]</password>"},
		{`"password": "KEY prod it's long", "user": "lin"`, `"password": "[REDACTED]", "user": "lin"`},
		{`{\"password\": \"KEY prod long\", \"user\": \"lin\"}`, `{\"password\": \"[REDACTED]\", \"user\": \"lin\"}`},
		{"PASSWORD='KEY prod \"long\"' make", "PASSWORD='[REDACTED]' make"},
		{"postgres://ops:p@KEY@db.example/app", "postgres://ops:[REDACTED]@db.example/app"},
		{"postgres://ops:p/KEY@db.example/app", "postgres://ops:[REDACTED]@db.example/app"},
		{"redis://:KEY@cache:6379/0", "redis://:[REDACTED]@cache:6379/0"},
		{"curl -u ops:KEY https://a.example", "curl -u [REDACTED] https://a.example"},
		{`curl -sS -X POST --user "ops:KEY x" https://a.example`, "curl -sS -X POST --user \"[REDACTED]\" https://a.example"},
		{"curl \\\n  -fsSu ops:KEY https://a.example", "curl \\\n  -fsSu [REDACTED] https://a.example"},
		{"curl -b 'sid=KEY; theme=dark' https://a.example", "curl -b '[REDACTED]' https://a.example"},
		{"curl -u ops:'KEY x' https://a.example", "curl -u [REDACTED] https://a.example"},
		{"mysql -h db -u root -pKEY app", "mysql -h db -u root -p[REDACTED] app"},
		{"mysqldump -p'KEY x' app", "mysqldump -p'[REDACTED]' app"},
		{"sshpass -p KEY ssh ops@db", "sshpass -p [REDACTED] ssh ops@db"},
		{"redis-cli -h cache -a KEY ping", "redis-cli -h cache -a [REDACTED] ping"},
		{"docker login -u ops -p KEY registry.example", "docker login -u ops -p [REDACTED] registry.example"},
		{"deploy --passphrase 'KEY x' --dry-run", "deploy --passphrase '[REDACTED]' --dry-run"},
		{"machine git.example login ops password KEY", "machine git.example login ops password [REDACTED]"},
		{"machine git.example\n  login ops\n  password KEY\n", "machine git.example\n  login ops\n  password [REDACTED]\n"},
		{"Cookie: session=KEY; theme=dark", "Cookie: [REDACTED]"},
		{"curl -H 'Cookie: session=KEY' https://a.example", "curl -H 'Cookie: [REDACTED]' https://a.example"},
		{"https://a.example/f?se=1&sig=KEY&x=1", "https://a.example/f?se=1&sig=[REDACTED]&x=1"},
		{"https://b.example/o?X-Amz-Signature=KEY", "https://b.example/o?X-Amz-Signature=[REDACTED]"},
		{"https://hooks.slack.com/services/T01/B02/KEY", "https://hooks.slack.com/services/[REDACTED]"},
		{"https://open.feishu.cn/open-apis/bot/v2/hook/KEY 发到群里", "https://open.feishu.cn/open-apis/bot/v2/hook/[REDACTED] 发到群里"},
		{"https://open.larksuite.com/open-apis/bot/hook/KEY", "https://open.larksuite.com/open-apis/bot/hook/[REDACTED]"},
		{"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=KEY", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=[REDACTED]"},
		{"用 npm_" + long + " 发布", "用 [REDACTED] 发布"},
		{"用 hf_" + long + " 下载", "用 [REDACTED] 下载"},
		{"sk_live_" + long, "[REDACTED]"},
	} {
		for _, key := range []string{"blue-whale-77", "Tr0ub4dor$3"} {
			if got := scrub(strings.ReplaceAll(tc.text, "KEY", key)); got != tc.want {
				t.Errorf("%s\nbecame %s\nwant   %s", tc.text, got, tc.want)
			}
		}
	}
	if got := scrub("AGE-SECRET-KEY-1" + strings.ToUpper(long)); got != "[REDACTED]" {
		t.Errorf("an age key became %s", got)
	}
	for _, text := range []string{
		"the password is required", "the token is expired, log in again", "password must not be empty", "密码改成八位以上", "密码用 bcrypt 存", "token 用 Redis 存",
		"token 是 undefined", "cookie 过期要重新登录", "cookie: httpOnly", "--- PASS: TestStopRacingTheNaturalEnd (0.01s)", `password: "请输入密码"`, "bypass=never",
		"mkdir -p internal/hub", "ssh -p 2222 ops@db", "docker run -u 1000:1000 -p 8080:80 app", "mysql -h db -P 3306 -p app", "npm_config_registry=https://r.example", "hf_hub_download(repo)",
		"http://localhost:5173/@vite/client", "max_tokens: 4096", "https://a.example/webhook/settings",
		`["end", "切换口令", 1, "写在最后一句"]`, "a low-token patrol every day", "missing-secret case first", `return { pass: false, out: "" }`, "pass --pair-token or pair first",
	} {
		if got := scrub(text); got != text {
			t.Errorf("%s\nbecame %s", text, got)
		}
	}
}

func (k *talk) recall(text string) {
	k.Helper()
	for _, m := range k.page() {
		if m.Content != text {
			continue
		}
		if _, err := k.h.store.Writer().ExecContext(k.Context(), "UPDATE messages SET external_msg_id='om_back' WHERE id=?", m.ID); err != nil {
			k.Fatal(err)
		}
		if _, err := k.h.HandleFeishuRecall(k.Context(), "om_back"); err != nil {
			k.Fatal(err)
		}
		return
	}
	k.Fatalf("%q was never said", text)
}

// Whoever may not see what was said before gets nothing of it, and neither does
// a session that was started to leave something behind. The page says so.
func TestNothingIsHandedOverWithoutTheRightToSeeIt(t *testing.T) {
	stranger := func(r *http.Request) { r.RemoteAddr = "192.0.2.3:2345" }
	settings := func(k *talk, change func(map[string]any)) {
		k.Helper()
		var now map[string]any
		if err := json.Unmarshal(k.call("GET", "/api/v1/settings", nil), &now); err != nil {
			k.Fatal(err)
		}
		change(now)
		k.call("PUT", "/api/v1/settings", now)
	}
	const (
		noProfile = "原会话里有你的个人档案，这一轮不能用"
		forgot    = "你改过记忆或个人档案，旧会话里可能还留着删掉的内容"
	)
	for _, tc := range []struct {
		name string
		cut  func(*talk)
		more map[string]any
		via  func(*http.Request)
		why  string
		back func(*talk)
		// whether the owner's next new session may know the beginning again
		later bool
		// He removed something, and that is not what was said here: the words go along.
		kept bool
	}{
		{name: "不是本人", via: stranger, why: noProfile, later: true},
		{name: "关掉了档案共用", why: noProfile, later: true,
			cut:  func(k *talk) { settings(k, func(s map[string]any) { s["on"] = false }) },
			back: func(k *talk) { settings(k, func(s map[string]any) { s["on"] = true }) }},
		{name: "点了重新开始", more: map[string]any{"force_new_session": true}, why: "你选了重新开始"},
		{name: "忘掉一条记忆", why: forgot, later: true, kept: true, cut: func(k *talk) {
			var saved []struct{ ID string }
			if err := json.Unmarshal(k.call("GET", "/api/v1/settings/memories", nil), &saved); err != nil || len(saved) != 1 {
				k.Fatal(saved, err)
			}
			k.call("DELETE", "/api/v1/settings/memories?id="+saved[0].ID, nil)
		}},
		{name: "忘掉记忆的同时换了执行器", why: forgot, later: true, kept: true, more: map[string]any{"harness": "cc"}, cut: func(k *talk) {
			var saved []struct{ ID string }
			if err := json.Unmarshal(k.call("GET", "/api/v1/settings/memories", nil), &saved); err != nil || len(saved) != 1 {
				k.Fatal(saved, err)
			}
			k.call("DELETE", "/api/v1/settings/memories?id="+saved[0].ID, nil)
		}},
		{name: "删掉档案里的一行", why: forgot, later: true, kept: true, cut: func(k *talk) {
			settings(k, func(s map[string]any) { s["style"] = "先给结论" })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTalk(t)
			k.call("POST", "/api/v1/settings/memories", map[string]string{"title": "蓝鸟", "content": "蓝鸟周五交付"})
			k.answers(k.send("先定下端口用 8080", nil, nil), "端口 8080 记下了")
			if tc.cut != nil {
				tc.cut(k)
			}
			cmd := k.send("接着刚才的", tc.more, tc.via)
			if cmd.ResumeRef != "" {
				t.Fatal("went on in the old session")
			}
			if told := cmd.LedgerBlock + cmd.UserPrompt + cmd.PrefixBlock; tc.kept {
				k.wantIn(cmd.LedgerBlock, "端口 8080 记下了", "本人后来删掉过记忆或个人档案里的内容")
				k.wantOut(told, "蓝鸟")
				k.wantTold("已换新会话，原因是" + tc.why + "。最初的要求、改过的文件和最近几轮对话已经带过去。")
			} else {
				k.wantOut(told, "8080")
				k.wantTold("已换新会话，原因是" + tc.why + notCarried)
			}
			k.answers(cmd, "好的，从头来")
			if tc.back != nil {
				tc.back(k)
			}
			other := "cc"
			if cmd.Harness == domain.HarnessCC {
				other = "codex"
			}
			again := k.send("换一个来做", map[string]any{"harness": other}, nil).LedgerBlock
			k.wantIn(again, "接着刚才的", "好的，从头来")
			if strings.Contains(again, "8080") != tc.later {
				t.Errorf("the beginning came back = %v, want %v in\n%s", !tc.later, tc.later, again)
			}
		})
	}
}

// None of this has to do with the profile. A conversation is the owner's own.
func TestTheNoteIsOnlyForTheOwner(t *testing.T) {
	for _, tc := range []struct {
		name string
		more map[string]any
		via  func(*http.Request)
		want string
		out  string
	}{
		{name: "本人", want: "端口 8080 记下了"},
		{name: "不是本人", via: func(r *http.Request) { r.RemoteAddr = "192.0.2.3:2345" }, out: "8080"},
		{name: "交给另一个角色", more: map[string]any{"persona": "审稿"}, out: "8080"},
		{name: "回答撤回了", want: "先定下端口用 8080", out: "记下了"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTalk(t)
			k.call("PUT", "/api/v1/settings", map[string]any{"revision": k.revision(), "on": false})
			first := k.send("先定下端口用 8080", nil, nil)
			k.answers(first, "端口 8080 记下了")
			if err := k.h.store.CreatePersona(t.Context(), domain.Persona{ID: "per_other", Name: "审稿"}); err != nil {
				t.Fatal(err)
			}
			if tc.out == "记下了" {
				if _, err := k.h.store.Writer().ExecContext(t.Context(), "UPDATE messages SET recalled=1 WHERE sender_type='assistant'"); err != nil {
					t.Fatal(err)
				}
			}
			more := map[string]any{"harness": "cc"}
			maps.Copy(more, tc.more)
			note := k.send("接着刚才的", more, tc.via).LedgerBlock
			if !strings.Contains(note, tc.want) || tc.out != "" && strings.Contains(note, tc.out) {
				t.Fatalf("handed over %q", note)
			}
		})
	}
}

// Learning something new about the owner, or correcting it, takes nothing away.
func TestLearningSomethingNewKeepsTheContext(t *testing.T) {
	for told, learn := range map[string]func(*talk){
		"多用表格": func(k *talk) {
			p, err := k.h.readSettings()
			if err != nil {
				k.Fatal(err)
			}
			p.Style += "\n多用表格"
			k.call("PUT", "/api/v1/settings", p)
		},
		"林小舟": func(k *talk) {
			p, err := k.h.readSettings()
			if err != nil {
				k.Fatal(err)
			}
			p.Name = "林小舟"
			k.call("PUT", "/api/v1/settings", p)
		},
		"蓝鸟周四交付": func(k *talk) { // which the next sentence has nothing to do with
			putRight(k, "蓝鸟周四交付")
		},
	} {
		t.Run(told, func(t *testing.T) {
			k := newTalk(t)
			k.call("POST", "/api/v1/settings/memories", map[string]string{"title": "蓝鸟", "content": "蓝鸟周五交付"})
			k.answers(k.send("先定下端口用 8080", nil, nil), "端口 8080 记下了")
			learn(k)
			cmd := k.send("接着刚才的", nil, nil)
			if cmd.ResumeRef == "" {
				t.Fatal("began a new session")
			}
			k.wantTold()
			k.wantIn(cmd.LedgerBlock, told)
			k.answers(cmd, "好")
			if again := k.send("再接着", nil, nil); strings.Contains(again.LedgerBlock, told) {
				t.Fatalf("told twice: %q", again.LedgerBlock)
			}
		})
	}
}

// Alex puts a memory right while another conversation waits for its device.
func TestAMemoryPutRightDoesNotTurnAwayWhatWaits(t *testing.T) {
	k := newTalk(t)
	k.h.slots.SetCaps(map[domain.NodeID]int{"nod_test": 1})
	k.call("POST", "/api/v1/settings/memories", map[string]string{"title": "蓝鸟", "content": "蓝鸟周五交付"})
	first := k.send("蓝鸟改到周四了，记一下", nil, nil)
	k.starts(first)
	if w := webCall(t, k.h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "蓝鸟哪天交付", "node": "TestNode", "harness": "codex", "new_thread": true}, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	putRight(k, "蓝鸟周四交付")
	k.answers(first, "记下了")
	next := nextDispatch(t, k.cmds)
	k.wantIn(next.UserPrompt, "蓝鸟哪天交付", "蓝鸟周四交付")
}

// putRight is the owner putting the only memory right.
func putRight(k *talk, content string) {
	k.Helper()
	var list []struct{ ID, Revision string }
	if err := json.Unmarshal(k.call("GET", "/api/v1/settings/knowledge", nil), &list); err != nil || len(list) != 1 {
		k.Fatal(list, err)
	}
	k.call("POST", "/api/v1/settings/knowledge", map[string]string{"action": "correct", "id": list[0].ID, "revision": list[0].Revision, "content": content})
}

func TestEveryMoveHasAReason(t *testing.T) {
	h := newTestHub(t)
	last := domain.Session{ID: "ses_1", NodeID: "nod_1", Harness: domain.HarnessCodex, PermissionMode: domain.PermDefault, CWD: ".", Status: domain.SessionCompleted}
	for want, change := range map[string]func(last, next *domain.Session){
		"":             func(_, _ *domain.Session) {},
		"换了设备":         func(_, next *domain.Session) { next.NodeID = "nod_2" },
		"换了模型或思考强度":    func(_, next *domain.Session) { next.Effort = "high" },
		"换了权限":         func(_, next *domain.Session) { next.PermissionMode = domain.PermPlan },
		"换了目录":         func(_, next *domain.Session) { next.CWD = "/srv/app" },
		"上一轮还没有结束":     func(last, _ *domain.Session) { last.Status = domain.SessionWaitingApproval },
		"还不能确定上一轮已经停下": func(last, _ *domain.Session) { last.Status = domain.SessionOutcomeUnknown },
		"执行器从 Codex 换成了 Antigravity": func(_, next *domain.Session) { next.Harness = domain.HarnessAgy },
	} {
		from, to := last, last
		change(&from, &to)
		if got := whyMoved(t.Context(), h, &from, to); got != want {
			t.Errorf("says %q, want %q", got, want)
		}
	}
}

// However long the conversation was, the note stays short and keeps the end.
func TestHandoffNoteStaysShort(t *testing.T) {
	k := newTalk(t)
	for range 5 {
		cmd := k.send("请看这段日志。"+strings.Repeat("\"<日志>\"\n", 900)+"问题在最后一行", nil, nil)
		for range 12 {
			k.runs(cmd, "command", "shell", "grep -n "+strings.Repeat("x", 300), "", strings.Repeat("\"<行>\"\n", 400)+"FAIL at the end", "error")
			k.runs(cmd, "file", "Edit", "src/"+strings.Repeat("深/", 60)+"a.go", "", "", "ok")
		}
		k.answers(cmd, "开头。"+strings.Repeat("分析", 1500)+"结论是重试次数不对")
	}
	cmd := k.send("继续", map[string]any{"harness": "cc"}, nil)
	k.wantIn(cmd.LedgerBlock, "请看这段日志", "问题在最后一行", "结论是重试次数不对", "FAIL at the end", "a.go")
	if n := utf8.RuneCountInString(cmd.LedgerBlock); n > 8200 {
		t.Fatalf("the note has %d characters", n)
	}
}

// A limit moves the work to the other executor by itself. That one gets the
// same note, and the page says it in one plain line without internal numbers.
func TestSwitchAtALimitHandsOverTheWork(t *testing.T) {
	k := newTalk(t)
	k.call("PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "codex"}, {"harness": "cc"}}, "is_default": true})
	tier := map[string]any{"tier": "workhorse", "node": nil, "harness": nil}
	k.answers(k.send("先定下端口用 8080", tier, nil), "端口 8080 记下了")
	work := k.send("开始改配置", nil, nil)
	k.runs(work, "file", "file_change", "deploy/app.yaml", `[{"path":"deploy/app.yaml"}]`, "", "ok")
	k.fails(work, "rate_limit", "429 slow down")
	moved := k.heard()
	if moved.Harness != domain.HarnessCC || moved.UserPrompt != "开始改配置" {
		t.Fatalf("not switched: %+v", moved)
	}
	k.wantIn(moved.LedgerBlock, "先定下端口用 8080", "端口 8080 记下了", "deploy/app.yaml", "碰到限流")
	k.wantTold("已换新会话，原因是 Codex（TestNode）被限流或额度用完了，改由 Claude Code（TestNode）接着做" + carried)
	var page strings.Builder
	for _, m := range k.page() {
		if m.SenderType == "system" {
			page.WriteString(m.Content)
		}
	}
	k.wantOut(page.String(), "ses_", "nod_", "Ledger")

	// The sentence goes on under its own name and is nowhere said twice.
	if said := slices.DeleteFunc(k.page(), func(m domain.Message) bool { return m.SenderType != "user" }); len(said) != 2 || said[1].Content != "开始改配置" {
		t.Fatalf("the owner's sentences are %+v", said)
	}
	k.answers(moved, "配置改好了")
	later := k.send("接着说", map[string]any{"harness": "cc", "permission_mode": "plan"}, nil).LedgerBlock
	if strings.Count(later, "开始改配置") != 1 || !strings.Contains(later, "配置改好了") {
		t.Fatalf("handed over %s", later)
	}
}

// What the owner takes back must not be passed on, and neither may what was said
// with a profile he has closed since. Whoever took over then would know nothing
// of what was done, and would do it again.
func TestNobodyTakesOverWithoutTheNote(t *testing.T) {
	for _, tc := range []struct {
		name, why string
		happens   func(k *talk)
	}{
		{"忘掉了一条记忆", "没有自动换执行器：做的时候有记忆或个人档案被删掉", func(k *talk) {
			var saved []struct{ ID string }
			if err := json.Unmarshal(k.call("GET", "/api/v1/settings/memories", nil), &saved); err != nil || len(saved) != 1 {
				k.Fatal(saved, err)
			}
			k.call("DELETE", "/api/v1/settings/memories?id="+saved[0].ID, nil)
		}},
		{"关掉了个人档案", "没有自动换执行器：做的时候个人档案关掉了", func(k *talk) {
			k.call("PUT", "/api/v1/settings", map[string]any{"revision": k.revision(), "name": "林舟", "style": "先给结论\n少用术语", "on": false})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTalk(t)
			k.call("POST", "/api/v1/settings/memories", map[string]string{"title": "蓝鸟", "content": "蓝鸟周五交付"})
			k.call("PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "codex"}, {"harness": "cc"}}, "is_default": true})
			work := k.send("把改动推上去", map[string]any{"tier": "workhorse", "node": nil, "harness": nil}, nil)
			k.runs(work, "command", "shell", "git push origin main", "", "", "ok")
			time.Sleep(2 * time.Millisecond)
			tc.happens(k)
			k.h.mu.Lock()
			turn := k.h.turnPrompt[work.SessionID]
			k.h.mu.Unlock()
			k.fails(work, "rate_limit", "429 slow down")
			select {
			case next := <-k.cmds:
				t.Fatalf("%s got %q with\n%s", next.Harness, next.UserPrompt, next.LedgerBlock)
			case <-time.After(200 * time.Millisecond):
			}
			page := k.page()
			if last := page[len(page)-1].Content; !strings.Contains(last, tc.why) {
				t.Fatalf("it says %q", last)
			}
			// It can happen a moment later as well, and still nobody else begins.
			_, err := k.h.Send(t.Context(), SendRequest{Channel: "handoff", ExternalChatID: "main", ThreadID: work.ThreadID, Harness: domain.HarnessCC, NodeName: "TestNode",
				Prompt: turn.text, modelPrompt: turn.modelPrompt, ownerBinding: turn.ownerBinding, taken: &turn, executorSwitchReason: "x", switchedFrom: work.SessionID})
			if last, e := k.h.store.GetLatestSessionByThread(t.Context(), work.ThreadID); err == nil || e != nil || last.ID != work.SessionID || len(k.page()) != len(page) {
				t.Fatalf("%v, now in %+v %v", err, last, e)
			}
		})
	}
}

// The program never got to open the conversation, so it knows nothing of what
// the owner said there. The next sentence has to bring it along.
func TestSentenceThatNeverArrivedIsNotLost(t *testing.T) {
	k := newTalk(t)
	first := k.send("先定下端口用 8080", nil, nil)
	k.event(first, protocol.EventSessionError, map[string]any{"error_class": "not_run", "message": "codex is not installed"})
	next := k.send("继续", nil, nil)
	if next.SessionID != first.SessionID {
		t.Fatalf("started another session: %+v", next)
	}
	k.wantIn(next.LedgerBlock, "先定下端口用 8080")
	k.wantTold()
}

// What is handed over may be private, so a waiting turn does not keep a copy. After a
// restart it is put together again.
func TestHandoffNoteIsNotKept(t *testing.T) {
	k := newTalk(t)
	k.call("PUT", "/api/v1/settings", map[string]any{"revision": k.revision(), "on": false})
	k.answers(k.send("先定下端口用 8080", nil, nil), "端口 8080 记下了")
	oneAtATime(t, k.h)
	busy := &talk{T: t, h: k.h, cmds: k.cmds}
	other := busy.send("另一件事", nil, nil)
	w := webCall(t, k.h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "继续", "node": "TestNode", "harness": "cc", "thread_id": k.tid}, nil)
	var res SendResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || !res.Queued {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var kept string
	if err := k.h.store.Reader().QueryRowContext(t.Context(), "SELECT queue_json FROM instructions WHERE session_id=?", res.SessionID).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept == "" || strings.Contains(kept, "8080") {
		t.Fatalf("it keeps %q", kept)
	}
	nodes := k.h.nodes
	k.h = restarted(t, k.h)
	k.h.nodes, busy.h = nodes, k.h
	k.h.reconcileDeliveries(t.Context(), "nod_test", []domain.SessionID{other.SessionID})
	busy.answers(other, "好了")
	sendWaiting(t.Context(), k.h)
	k.wantIn(nextDispatch(t, k.cmds).LedgerBlock, "先定下端口用 8080", "端口 8080 记下了")
}

// Feishu has no page with system lines, so the reply itself says it, and only
// where the owner is alone.
func TestFeishuReplySaysWhyThereIsANewSession(t *testing.T) {
	for _, tc := range []struct {
		name       string
		live, want bool
	}{{"私聊", false, true}, {"私聊看过程", true, true}, {"没核验过的私聊", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newMockFeishuOpenAPI(t)
			h, client := setupFeishuLiveHub(t, mock, tc.live)
			defer h.StopFeishu(context.Background())
			th, sess := seedWarmDM(t, h, domain.SessionCompleted, time.Minute)
			target := feishu.ReplyTarget{ChatID: "oc_dm", OriginMessageID: "om_1", ChatType: "p2p", Restricted: !tc.want}
			h.feishuLive.StartTurn(t.Context(), client, SendResult{ThreadID: th.ID, SessionID: sess.ID, Harness: domain.HarnessCC, Notice: "已换新会话，原因是换了权限" + carried}, target, tc.live, "")
			h.feishuLive.OnAssistantMessage(sess.ID, "msg_1", "接着改完了", "")
			h.feishuLive.OnSessionTerminal(t.Context(), th.ID, sess.ID, feishu.TurnStateCompleted, "")
			waitForCondition(t, 5*time.Second, func() bool { return h.feishuLive.findTurn(th.ID, sess.ID) == nil }, "the reply")
			var last string
			for _, call := range mock.snapshotCalls() {
				if strings.Contains(call.Body, "接着改完了") {
					last = call.Body
				}
			}
			if last == "" || strings.Contains(last, "原因是换了权限") != tc.want {
				t.Fatalf("says why = %v, want %v: %s", !tc.want, tc.want, last)
			}
			if !strings.Contains(strings.ReplaceAll(last, `\`, ""), `"summary":{"content":"接着改完了`) {
				t.Fatalf("the phone does not show the answer first: %s", last)
			}
		})
	}
}

// forgets reports whether what happens counts as the owner taking something back.
func forgets(t *testing.T, h *Hub, do func()) bool {
	t.Helper()
	at := func() time.Time {
		last, err := h.gateway.sag2().ForgottenAt(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return last
	}
	before := at()
	time.Sleep(2 * time.Millisecond)
	do()
	return at().After(before)
}

func (k *talk) revision() string {
	k.Helper()
	p, err := k.h.readSettings()
	if err != nil {
		k.Fatal(err)
	}
	return p.Revision
}

// The next executor has to see the picture itself. Its name alone sent Claude
// searching the whole disk for it.
func TestSwitchingExecutorsHandsOverThePictures(t *testing.T) {
	k := newTalk(t)
	k.h.assets = feishu.NewAssetStore(k.h.store, t.TempDir(), 0)
	file := func(id, name, kind string, size int64) string {
		if _, err := k.h.store.CreateAsset(t.Context(), domain.Asset{ID: id, Name: name, ContentType: kind, SizeBytes: size, SHA256: id, StoragePath: id}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ids := func(cmd protocol.DispatchCommandParams) string {
		var list []string
		for _, a := range cmd.Attachments {
			list = append(list, a.ID)
		}
		return strings.Join(list, " ")
	}
	k.answers(k.send("这啥意思", map[string]any{"asset_ids": []string{file("ast_pay", "pay.png", "image/png", 3)}}, nil), "付款失败的截图")
	k.answers(k.send("别看这张", map[string]any{"asset_ids": []string{file("ast_gone", "gone.png", "image/png", 3)}}, nil), "好")
	k.recall("别看这张")
	k.answers(k.send("还有合同", map[string]any{"asset_ids": []string{file("ast_lease", "lease.pdf", "application/pdf", 3)}}, nil), "看过了")
	if more := k.send("再说一遍", nil, nil); len(more.Attachments) != 0 {
		t.Fatalf("Codex has the files already and got %s again", ids(more))
	} else {
		k.answers(more, "好")
	}

	taken := k.send("图上的订单号发我", map[string]any{"harness": "cc", "asset_ids": []string{file("ast_new", "new.png", "image/png", 3)}}, nil)
	if got := ids(taken); got != "ast_new ast_lease ast_pay" {
		t.Errorf("Claude got %q", got)
	}
	k.wantIn(taken.LedgerBlock, "pay.png", "之前的附件已经随这次一起给你")
	const why = "已换新会话，原因是执行器从 Codex 换成了 Claude Code"
	k.wantTold(why + "。最初的要求、改过的文件、最近几轮对话和 2 个附件已经带过去。")
	k.answers(taken, "订单号 1024")
	if more := k.send("电话呢", map[string]any{"harness": "cc"}, nil); len(more.Attachments) != 0 {
		t.Errorf("the same session got %s again", ids(more))
	} else {
		k.answers(more, "没有")
	}

	// Whoever wants to begin afresh gets nothing of it.
	afresh := k.send("重新来", map[string]any{"harness": "cc", "force_new_session": true}, nil)
	if len(afresh.Attachments) != 0 {
		t.Errorf("a fresh start got %s", ids(afresh))
	}
	k.answers(afresh, "好")

	// There is a limit to it, and the owner is told what stays behind.
	k.answers(k.send("大文件", map[string]any{"harness": "cc", "asset_ids": []string{file("ast_big", "big.zip", "application/zip", carriedFileBytes-1), file("ast_big2", "big2.zip", "application/zip", 2)}}, nil), "收到")
	taken = k.send("接着看", nil, nil)
	if got := ids(taken); got != "ast_big" {
		t.Errorf("Codex got %q", got)
	}
	k.wantIn(k.told()[len(k.told())-1], "和 1 个附件已经带过去", "还有 1 个没有带")
	k.answers(taken, "好")

	// What comes with the sentence itself need not come twice.
	bill := map[string]any{"asset_ids": []string{file("ast_bill", "bill.png", "image/png", 3)}}
	k.answers(k.send("看下发票", bill, nil), "看不清")
	bill["harness"] = "cc"
	if got := ids(k.send("看下发票", bill, nil)); strings.Count(got, "ast_bill") != 1 {
		t.Errorf("Claude got %q", got)
	}
}

func TestNewSessionNamesEverythingThatChanged(t *testing.T) {
	last := domain.Session{NodeID: "a", Harness: domain.HarnessCC, Model: "opus", PermissionMode: domain.PermDefault, CWD: "."}
	next := last
	next.NodeID, next.Harness, next.Model, next.PermissionMode = "b", domain.HarnessCodex, "", domain.PermPlan
	if got, want := whyOther(last, next), "换了设备、执行器从 Claude Code 换成了 Codex、换了权限"; got != want {
		t.Errorf("told %q, want %q", got, want)
	}
	next = last
	next.Model, next.CWD = "haiku", "/work"
	if got, want := whyOther(last, next), "换了模型或思考强度、换了目录"; got != want {
		t.Errorf("told %q, want %q", got, want)
	}
}
