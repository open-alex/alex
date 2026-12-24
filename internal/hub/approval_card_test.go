package hub

import (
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
		"command": {"Bash", map[string]any{"command": "git push origin main", "description": "推送发布分支"}, "**请求执行终端命令**",
			[]string{"```bash\ngit push origin main\n```", "起始目录：/work（命令里或之前切换过目录的话，以实际为准）", "Claude 的说明：推送发布分支"},
			[]string{"没显示", "绕开沙箱", "后台运行", "其他参数"}},
		"command outside the sandbox, left running": {"Bash", map[string]any{"command": "npm run dev", "dangerouslyDisableSandbox": true, "run_in_background": true, "timeout": 60000}, "**请求执行终端命令**",
			[]string{">绕开沙箱<", ">后台运行<", "timeout: 60000"}, []string{"dangerouslyDisableSandbox", "run_in_background"}},
		"long command": {"Bash", map[string]any{"command": long, "description": "看一眼状态"}, "**请求执行终端命令**",
			[]string{fmt.Sprintf("还有 %d 字没显示", len([]rune(long))-feishuMaxApprovalSummaryRune), "[去网页看全文](https://applink.feishu.cn/"}, []string{"TAIL"}},
		"edit": {"Edit", map[string]any{"file_path": "/work/a.go", "old_string": "port := 80", "new_string": "port := 8080", "replace_all": false}, "**请求编辑文件：a.go**",
			[]string{"`/work/a.go`", "**改动前**\n```\nport := 80\n```", "**改动后**\n```\nport := 8080\n```", "replace_all: false"}, []string{"没显示"}},
		"long edit": {"Edit", map[string]any{"file_path": "/work/a.go", "old_string": strings.Repeat("旧", 9000), "new_string": strings.Repeat("新", 9000)}, "**请求编辑文件：a.go**",
			[]string{"旧旧旧", "新新新", "没显示"}, nil},
		"longer than Alex keeps": {"Write", map[string]any{"file_path": "/work/a.txt", "content": strings.Repeat("长", 20000)}, "**请求写入文件：a.txt**",
			[]string{"[去网页看更多](https://applink.feishu.cn/", fmt.Sprintf("还有 %d 字没显示", 20000-feishuMaxApprovalSummaryRune+len("/work/a.txt"))}, []string{"看全文"}},
		"edit that deletes": {"Edit", map[string]any{"file_path": "/work/a.go", "old_string": "check()", "new_string": ""}, "**请求编辑文件：a.go**",
			[]string{"**改动后**\n```\n（空）\n```"}, nil},
		"write": {"Write", map[string]any{"file_path": "/work/.env", "content": "KEY=" + key + "\nPORT=1"}, "**请求写入文件：.env**",
			[]string{"`/work/.env`", "**写入内容**\n```\nKEY=[REDACTED]\nPORT=1\n```"}, []string{key}},
		"notebook": {"NotebookEdit", map[string]any{"notebook_path": "/work/a.ipynb", "new_source": "import os", "cell_id": "c7", "edit_mode": "replace"}, "**请求编辑 Notebook：a.ipynb**",
			[]string{"`/work/a.ipynb`", "**新内容**\n```\nimport os\n```", "cell_id: c7"}, nil},
		"somebody else's tool with a command": {"mcp__server__run", map[string]any{"command": "reboot", "description": "重启机器", "host": "db1"}, "**请求使用工具 mcp__server__run：reboot**",
			[]string{"```bash\nreboot\n```", "description: 重启机器", "host: db1"}, []string{"Claude 的说明"}},
		"web page": {"WebFetch", map[string]any{"url": "https://example.com/a", "prompt": "摘要"}, "**请求打开网页：https://example.com/a**", []string{"`https://example.com/a`", "prompt: 摘要"}, nil},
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
		if !strings.Contains(all, tc.shows) || strings.Contains(all, "报价") || (tc.tool != "Bash") != strings.Contains(all, "全文请在网页上看") {
			t.Errorf("%s: %s", tc.tool, all)
		}
	}
}

// Codex names the first thing it recognizes in a command. The rest counts too.
func TestFeishuCardShowsTheWholeCodexCommand(t *testing.T) {
	title, all := approvalCard(domain.Approval{ID: "apr_codex", Kind: domain.ApprovalToolPerm,
		Payload: `{"command":"/bin/zsh -lc 'cat notes.md && rm -rf build'","commandActions":[{"type":"read","command":"cat notes.md"}],"cwd":"/work","reason":"读一下笔记"}`})
	if title != "**请求执行终端命令**" || !strings.Contains(all, "cat notes.md && rm -rf build") || !strings.Contains(all, "目录：/work") || !strings.Contains(all, "执行器的说明：读一下笔记") {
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
			if tc.title != "" && (title != "**"+tc.title+"**" || shown.Title != tc.title) {
				t.Errorf("the titles are %s and %s, want %s", title, shown.Title, tc.title)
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
