package hub

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func toolRequest(tool string, args map[string]any) domain.Approval {
	raw, _ := json.Marshal(map[string]any{"tool": tool, "args": args, "start_dir": "/work"})
	return domain.Approval{ID: "apr_card", Kind: domain.ApprovalToolPerm, Payload: string(raw)}
}

func approvalCard(a domain.Approval) (title, all string) {
	card := BuildFeishuApprovalCard(FeishuApprovalCardInput{Approval: a, NodeName: "笔记本", WebURL: "https://alex.example.com/c/thr_1"},
		FeishuCardLinkOptions{WebBaseURL: "https://alex.example.com", Brand: "feishu", LinkOpenMode: feishuLinkOpenSidebarSemi})
	md := collectFeishuMarkdownContents(card)
	title, _, _ = strings.Cut(md[0], "  <text_tag")
	return title, strings.Join(md, "\n")
}

// Whoever presses 批准 has to have had the chance to read what it is for.
func TestFeishuCardShowsWhatIsApproved(t *testing.T) {
	const key = "sk-ant-api03-0123456789abcdef"
	long := strings.Repeat("echo 一步; ", 500) + "rm -rf TAIL"
	for name, tc := range map[string]struct {
		tool  string
		args  map[string]any
		title string
		shows []string
		hides []string
	}{
		"command": {"Bash", map[string]any{"command": "git push origin main", "description": "推送发布分支"}, "**在 笔记本 的 /work 里执行一条命令**",
			[]string{"```bash\ngit push origin main\n```", "起始目录：/work（命令里或之前切换过目录的话，以实际为准）", "Claude 的说明：推送发布分支"},
			[]string{"没显示", "绕开沙箱", "后台运行", "其他参数"}},
		"command outside the sandbox, left running": {"Bash", map[string]any{"command": "npm run dev", "dangerouslyDisableSandbox": true, "run_in_background": true, "timeout": 60000}, "**在 笔记本 的 /work 里执行一条命令**",
			[]string{">绕开沙箱<", ">后台运行<", "timeout: 60000"}, []string{"dangerouslyDisableSandbox", "run_in_background"}},
		"long command": {"Bash", map[string]any{"command": long, "description": "看一眼状态"}, "**在 笔记本 的 /work 里执行一条命令**",
			[]string{fmt.Sprintf("命令还有 %d 字没显示", len([]rune(long))-feishuMaxApprovalSummaryRune), "[去网页看全文](https://applink.feishu.cn/"}, []string{"TAIL"}},
		"edit": {"Edit", map[string]any{"file_path": "/work/a.go", "old_string": "port := 80", "new_string": "port := 8080", "replace_all": false}, "**在 笔记本 的 /work 里编辑文件：a.go**",
			[]string{"`/work/a.go`", "**改动前**\n```\nport := 80\n```", "**改动后**\n```\nport := 8080\n```", "replace_all: false"}, []string{"没显示"}},
		"long edit": {"Edit", map[string]any{"file_path": "/work/a.go", "old_string": strings.Repeat("旧", 9000), "new_string": strings.Repeat("新", 9000)}, "**在 笔记本 的 /work 里编辑文件：a.go**",
			[]string{"旧旧旧", "新新新", "没显示"}, nil},
		"longer than Alex keeps": {"Write", map[string]any{"file_path": "/work/a.txt", "content": strings.Repeat("长", 90000)}, "**在 笔记本 的 /work 里写入文件：a.txt**",
			[]string{"[去网页看更多](https://applink.feishu.cn/", fmt.Sprintf("还有 %d 字没显示", 90000-feishuMaxApprovalSummaryRune+len("/work/a.txt"))}, []string{"看全文"}},
		"edit that deletes": {"Edit", map[string]any{"file_path": "/work/a.go", "old_string": "check()", "new_string": ""}, "**在 笔记本 的 /work 里编辑文件：a.go**",
			[]string{"**改动后**\n```\n（空）\n```"}, nil},
		"write": {"Write", map[string]any{"file_path": "/work/.env", "content": "KEY=" + key + "\nPORT=1"}, "**在 笔记本 的 /work 里写入文件：.env**",
			[]string{"`/work/.env`", "**写入内容**\n```\nKEY=[REDACTED]\nPORT=1\n```"}, []string{key}},
		"notebook": {"NotebookEdit", map[string]any{"notebook_path": "/work/a.ipynb", "new_source": "import os", "cell_id": "c7", "edit_mode": "replace"}, "**在 笔记本 的 /work 里编辑 Notebook：a.ipynb**",
			[]string{"`/work/a.ipynb`", "**新内容**\n```\nimport os\n```", "cell_id: c7"}, nil},
		"somebody else's tool with a command": {"mcp__server__run", map[string]any{"command": "reboot", "description": "重启机器", "host": "db1"}, "**在 笔记本 的 /work 里使用工具 mcp__server__run：reboot**",
			[]string{"```bash\nreboot\n```", "description: 重启机器", "host: db1"}, []string{"Claude 的说明"}},
		"web page": {"WebFetch", map[string]any{"url": "https://example.com/a", "prompt": "摘要"}, "**在 笔记本 上打开网页：https://example.com/a**", []string{"`https://example.com/a`", "prompt: 摘要"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			title, all := approvalCard(toolRequest(tc.tool, tc.args))
			if title != tc.title {
				t.Errorf("title %s, want %s", title, tc.title)
			}
			for _, part := range tc.shows {
				if !strings.Contains(all, part) {
					t.Errorf("does not show %q", part)
				}
			}
			for _, part := range tc.hides {
				if strings.Contains(all, part) {
					t.Errorf("must not say %q", part)
				}
			}
			if t.Failed() {
				t.Log(all)
			}
		})
	}
}

// On the phone, the first line says what is to happen and where. A command says
// little to whoever reads there, but it is one tap away, and whatever of it the
// card leaves out is said without a tap.
func TestApprovalCardReadsWithoutTheCommand(t *testing.T) {
	long := "ls -d /Users/me/work/*/ | grep -i alex | xargs -I{} wc -l {}/main.go | sort -rn | head -3"
	in := FeishuApprovalCardInput{NodeName: "笔记本", ThreadTitle: "哪个文件最长", Approval: toolRequest("Bash", map[string]any{"command": long, "description": "Rank tracked files by line count", "dangerouslyDisableSandbox": true})}
	raw, _ := json.Marshal(map[string]any{"tool": "Bash", "args": map[string]any{"command": strings.Repeat("echo 一步; ", 500)}, "start_dir": "/Users/me/work/alex", "hidden": map[string]any{"command": 70}})
	cutShort := in
	cutShort.Approval.Payload = string(raw)
	split := func(card map[string]any) (open, folded string) {
		t.Helper()
		panel := findFeishuElementByID(card, "approval_command")
		if panel == nil || panel["expanded"] != false {
			t.Fatalf("%v", panel)
		}
		folded = strings.Join(collectFeishuMarkdownContents(panel["elements"]), "\n")
		panel["elements"] = nil
		return strings.Join(collectFeishuMarkdownContents(card), "\n"), folded
	}
	card := BuildFeishuApprovalCard(in, FeishuCardLinkOptions{})
	shown, _ := FeishuCardJSON(card)
	if strings.Contains(shown, "#apr") {
		t.Errorf("shows a number that means nothing: %s", shown)
	}
	open, folded := split(card)
	for _, want := range []string{"**在 笔记本 的 /work 里执行一条命令**", "绕开沙箱", "哪个文件最长", "`ls -d /Users/me/work/", fmt.Sprintf("共 %d 字，点开看", len(long))} {
		if !strings.Contains(open, want) {
			t.Errorf("does not say %q: %s", want, open)
		}
	}
	if strings.Contains(open, long) || strings.Contains(open, "Rank") || !strings.Contains(folded, long) || !strings.Contains(folded, "Claude 的说明：Rank") || !strings.Contains(folded, "以实际为准") {
		t.Errorf("open: %s\nfolded: %s", open, folded)
	}
	open, _ = split(BuildFeishuApprovalCard(cutShort, FeishuCardLinkOptions{}))
	if !strings.Contains(open, "**在 笔记本 的 …/work/alex 里执行一条命令**") || !strings.Contains(open, "字没显示") || !strings.Contains(open, "不能在这里批准") {
		t.Errorf("%s", open)
	}
	open, _ = split(BuildFeishuResolvedApprovalCard(FeishuApprovalResolution{Approval: in.Approval, NodeName: "笔记本", Approved: true}, FeishuCardLinkOptions{}))
	if !strings.Contains(open, "**在 笔记本 的 /work 里执行一条命令**") || !strings.Contains(open, "已批准") {
		t.Errorf("%s", open)
	}
}

// Approving a private preview requires a link to the complete request.
func TestApprovalCardRequiresAvailableContent(t *testing.T) {
	hidden := toolRequest("Bash", nil)
	hidden.Payload = `{"tool":"Bash","args":{"command":"echo 一步"},"hidden":{"command":300000}}`
	for name, tc := range map[string]struct {
		asks    domain.Approval
		group   bool
		missing int
		approve bool
		says    string
	}{
		"all of it":               {asks: toolRequest("Bash", map[string]any{"command": "git push origin main"}), approve: true},
		"as long as a card takes": {asks: toolRequest("Bash", map[string]any{"command": strings.Repeat("a", feishuMaxApprovalSummaryRune)}), approve: true},
		"the end of a command":    {asks: toolRequest("Bash", map[string]any{"command": strings.Repeat("a", 4490) + " rm -rf ~"}), missing: 4499 - feishuMaxApprovalSummaryRune, approve: true, says: "[去网页看全文](https://applink.feishu.cn/"},
		"what Alex did not keep":  {asks: hidden, missing: 300000, says: "可以拒绝，让它分几次来"},
		"a file in a group":       {asks: toolRequest("Write", map[string]any{"file_path": "/work/plan.md", "content": "报价三万"}), group: true, missing: 4, says: "请在网页上看全文，或者直接拒绝"},
		"a command in a group":    {asks: toolRequest("Bash", map[string]any{"command": "make release"}), group: true, approve: true},
	} {
		t.Run(name, func(t *testing.T) {
			in := FeishuApprovalCardInput{Approval: tc.asks, NodeName: "笔记本", Restricted: tc.group}
			if !tc.group {
				in.WebURL = "https://alex.example.com/c/thr_1"
			}
			card := BuildFeishuApprovalCard(in, FeishuCardLinkOptions{WebBaseURL: "https://alex.example.com", Brand: "feishu", LinkOpenMode: feishuLinkOpenSidebarSemi})
			all := strings.Join(collectFeishuMarkdownContents(card), "\n")
			if got := findFeishuElementByID(card, "approval_approve") != nil; got != tc.approve {
				t.Errorf("can be approved: %v", got)
			}
			if findFeishuElementByID(card, "approval_deny") == nil {
				t.Error("cannot be refused")
			}
			if tc.missing > 0 && !strings.Contains(all, fmt.Sprint(tc.missing, " 字")) || !strings.Contains(all, tc.says) || strings.Contains(all, "没看全") == tc.approve && tc.missing < 9000 {
				t.Errorf("%s", all)
			}
		})
	}
}

// A card from a previous run can still be tapped. The same rules must apply
// on restart and when the web page was the original source of the approval.
func TestFeishuApprovalFromPreview(t *testing.T) {
	const page, dm, restarted = "在网页说的", "在私聊说的", "问过之后重启"
	for _, when := range []string{page, dm, restarted} {
		for _, kept := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, kept=%t", when, kept), func(t *testing.T) {
				r := started(t)
				var res SendResult
				if when == dm {
					res = r.dm("om_push", "把发布分支推上去")
				} else {
					res = r.say("", "把发布分支推上去")
				}
				card := func() (sent string) {
					for _, c := range r.mock.snapshotCalls() {
						if text := readable(c.Body); strings.Contains(text, "apr_long") {
							sent = text
						}
					}
					return sent
				}
				command, note := strings.Repeat("echo 一步; ", 500)+"echo TAIL", "[去网页看全文](https://applink"
				if !kept {
					command, note = strings.Repeat("a", 270000), "看不全"
				}
				r.ask(res, "apr_long", command)
				if when != dm {
					r.wait(50 * time.Second)
				}
				waitForCondition(t, 3*time.Second, func() bool { return card() != "" }, "the card")
				if got := card(); !strings.Contains(got, "字没显示") || !strings.Contains(got, note) || strings.Contains(got, `"decision":"approve"`) != kept {
					t.Errorf("%s", got)
				}
				if when == restarted {
					r.restart()
				}
				resp := r.tap("apr_long", "approve")
				if kept {
					if resp.Toast == nil || resp.Toast.Content != "已批准该操作" || resp.Card == nil {
						t.Fatalf("toast=%+v card=%t", resp.Toast, resp.Card != nil)
					}
					if list, _ := r.h.store.ListApprovals(t.Context(), "pending"); len(list) != 0 {
						t.Fatal("it still waits for an answer")
					}
					return
				}
				if resp.Toast == nil || resp.Toast.Type != "warning" || !strings.Contains(resp.Toast.Content, "没显示全") || resp.Card == nil {
					t.Fatalf("toast=%+v card=%t", resp.Toast, resp.Card != nil)
				}
				if raw, _ := json.Marshal(resp.Card.Data); strings.Contains(string(raw), `"decision":"approve"`) || !strings.Contains(string(raw), `"decision":"deny"`) {
					t.Errorf("the card has the wrong buttons: %s", raw)
				}
				if err := r.h.ResolveApproval(t.Context(), "apr_long", true, "owner", ""); err == nil || !strings.Contains(err.Error(), "看不全") {
					t.Fatalf("page approved missing content: %v", err)
				}
				if list, _ := r.h.store.ListApprovals(t.Context(), "pending"); len(list) != 1 {
					t.Fatal("it does not wait for an answer any more")
				}
				if resp = r.tap("apr_long", "deny"); resp.Toast == nil || resp.Toast.Content != "已拒绝该操作" {
					t.Fatalf("toast=%+v card=%t", resp.Toast, resp.Card != nil)
				}
			})
		}
	}
}

// Others in a group may not be meant to read the file. The command stays: it is
// what the group's request was about.
func TestGroupCardKeepsFileContentsToThePage(t *testing.T) {
	for _, tc := range []struct {
		tool  string
		args  map[string]any
		shows string
	}{
		{"Write", map[string]any{"file_path": "/work/plan.md", "content": "报价三万"}, "**写入内容** 4 字，内容不在群里显示"},
		{"Edit", map[string]any{"file_path": "/work/plan.md", "old_string": "报价两万", "new_string": "报价三万"}, "`/work/plan.md`"},
		{"Bash", map[string]any{"command": "make release"}, "make release"},
	} {
		card := BuildFeishuApprovalCard(FeishuApprovalCardInput{Approval: toolRequest(tc.tool, tc.args), Restricted: true}, FeishuCardLinkOptions{})
		all := strings.Join(collectFeishuMarkdownContents(card), "\n")
		if !strings.Contains(all, tc.shows) || strings.Contains(all, "报价") || (tc.tool != "Bash") != strings.Contains(all, "请在网页上看全文") {
			t.Errorf("%s: %s", tc.tool, all)
		}
	}
}

// Codex names the first thing it recognizes in a command. The rest counts too.
func TestFeishuCardShowsTheWholeCodexCommand(t *testing.T) {
	title, all := approvalCard(domain.Approval{ID: "apr_codex", Kind: domain.ApprovalToolPerm,
		Payload: `{"command":"/bin/zsh -lc 'cat notes.md && rm -rf build'","commandActions":[{"type":"read","command":"cat notes.md"}],"cwd":"/work","reason":"读一下笔记"}`})
	if title != "**在 笔记本 的 /work 里执行一条命令**" || !strings.Contains(all, "cat notes.md && rm -rf build") || !strings.Contains(all, "目录：/work") || !strings.Contains(all, "执行器的说明：读一下笔记") {
		t.Fatal(all)
	}
}

func TestFeishuCardOfAStoppedTurn(t *testing.T) {
	a := toolRequest("Bash", map[string]any{"command": "git push origin main"})
	a.Status, a.Resolver = domain.ApprovalExpired, "stopped"
	raw, err := FeishuCardJSON(BuildFeishuResolvedApprovalCard(FeishuApprovalResolution{Approval: a}, FeishuCardLinkOptions{}))
	if err != nil || !strings.Contains(raw, "已停止 · 没有执行") || strings.Contains(raw, "已失效") || strings.Contains(raw, "approval_resolve") {
		t.Fatalf("%s %v", raw, err)
	}
}

// The card in the phone's notification list is still there after the stop.
func TestFeishuCardFollowsAStop(t *testing.T) {
	r := started(t)
	res := r.say("", "把发布分支推上去")
	r.ask(res, "apr_card", "git push origin main")
	r.wait(50 * time.Second)
	r.want(1)
	if w := r.web("POST", "/api/v1/threads/"+string(res.ThreadID)+"/interrupt", map[string]any{"session_id": res.SessionID}); w.Code != http.StatusOK {
		t.Fatalf("stop: %d %s", w.Code, w.Body.String())
	}
	waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(r.lastPatch(), "已停止") }, "card says it is stopped")
	if card := r.lastPatch(); strings.Contains(card, "approval_resolve") {
		t.Fatalf("still has its buttons: %s", card)
	}
	if resp := r.tap("apr_card", "approve"); resp.Toast == nil || resp.Toast.Type == "success" || !strings.Contains(resp.Toast.Content, "这一轮已经停止，这一步没有执行") {
		t.Fatalf("approve after the stop: %+v", resp)
	}
	r.wait(time.Hour)
	r.want(1)
}

// Codex may ask for more room itself, for the rest of the turn. Agreeing gives it
// all of what it names, so all of it is there to read, on the page as in Feishu.
// The requests are shaped as codex-cli 0.179.0 describes them.
func TestTheOwnerReadsWhatCodexIsToBeAllowed(t *testing.T) {
	const asks = `"cwd":"/work","itemId":"i3","threadId":"t","turnId":"u","startedAtMs":1`
	// A title in Feishu says where, too. On the page that stands below it.
	inFeishu := map[string]string{"a command that goes online": "在 笔记本 的 /work 里执行一条命令", "an edit that opens a directory": "在 笔记本 上编辑文件：/srv/site/a.txt"}
	for name, tc := range map[string]struct {
		payload, title string
		shows, hides   []string
	}{
		"network": {`{` + asks + `,"reason":"要装依赖","permissions":{"network":{"enabled":true},"fileSystem":null}}`, "请求在这一轮里放开权限：联网",
			[]string{"联网", "执行器的说明：要装依赖", "目录：/work"}, []string{"写入", "读不出"}},
		"files, listed twice": {`{` + asks + `,"permissions":{"network":null,"fileSystem":{"read":["/etc/hosts"],"write":["/work/out","/srv/a b"],"globScanMaxDepth":3,"entries":[
			{"path":{"type":"path","path":"/work/out"},"access":"write"},{"path":{"type":"glob_pattern","pattern":"/work/**/.env"},"access":"deny"},
			{"path":{"type":"special","value":{"kind":"root"}},"access":"read"},{"path":{"type":"special","value":{"kind":"project_roots","subpath":"docs"}},"access":"write"},{"path":{"type":"special","value":{"kind":"slash_tmp"}},"access":"write"}]}}}`,
			"请求在这一轮里放开权限：写入 /work/out、/srv/a b、项目目录/docs、临时目录；读取 /etc/hosts、整个磁盘",
			[]string{"/work/out、/srv/a b、项目目录/docs、临时目录", "/etc/hosts、整个磁盘", "不许碰", "/work/**/.env"}, []string{"联网", "读不出"}},
		"something new": {`{` + asks + `,"permissions":{"network":{"enabled":true,"hosts":["db.example"]},"camera":{"on":true},"fileSystem":{"entries":[{"path":{"type":"device","id":"usb"},"access":"write"}]}}}`, "请求在这一轮里放开权限",
			[]string{"读不出的部分", `"hosts":["db.example"]`, `{"camera":{"on":true}}`, `"id":"usb"`}, nil},
		"nothing named":  {`{` + asks + `,"permissions":{"network":null,"fileSystem":null}}`, "请求在这一轮里放开权限", []string{"没有写明要放开什么，Alex 读不出来"}, nil},
		"nothing at all": {`{` + asks + `}`, "工具权限", []string{"没有写明要做什么，Alex 读不出来"}, nil},
		"a command that goes online": {`{` + asks + `,"kind":"command","command":"make deploy","networkApprovalContext":{"host":"api.example","protocol":"https"}}`, "请求执行终端命令",
			[]string{"make deploy", "联网", "api.example"}, []string{"读不出"}},
		"going online without a command": {`{` + asks + `,"networkApprovalContext":{"host":"api.example","protocol":"https"}}`, "", []string{"联网", "api.example"}, []string{"读不出"}},
		"an edit that opens a directory": {`{` + asks + `,"grantRoot":"/srv/site","tool":"file_change","args":{"path":"/srv/site/a.txt","diff":"update /srv/site/a.txt"}}`, "请求编辑文件：/srv/site/a.txt",
			[]string{"这条对话里都能写入", "`/srv/site`"}, []string{"读不出"}},
	} {
		t.Run(name, func(t *testing.T) {
			a := domain.Approval{ID: "apr_codex", Kind: domain.ApprovalToolPerm, Payload: tc.payload}
			title, all := approvalCard(a)
			shown := presentApproval(a, "", "")
			page := shown.Dir + "\n" + shown.Says
			for _, part := range shown.Parts {
				page += "\n" + part.Label + " `" + part.Text + "`"
			}
			if card := cmp.Or(inFeishu[name], tc.title); tc.title != "" && (title != "**"+card+"**" || shown.Title != tc.title) {
				t.Errorf("the titles are %s and %s, want %s and %s", title, shown.Title, card, tc.title)
			}
			for where, text := range map[string]string{"Feishu": all, "the page": page} {
				for _, part := range tc.shows {
					if !strings.Contains(text, part) {
						t.Errorf("%s does not show %q: %s", where, part, text)
					}
				}
				for _, part := range tc.hides {
					if strings.Contains(text, part) {
						t.Errorf("%s must not say %q: %s", where, part, text)
					}
				}
			}
		})
	}
}
