package hub

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// everyStep says for each state of a goal and for each thing the owner may do
// where the goal is then: its lane and phase on the page, what holds its files
// back, what the page says, and what he was answered. While the device is away
// that is what the page said meanwhile.
const everyStep = `
刚交代没开始 | 问一句 | 正在做 checking | 正在独立检查候选改动 |
刚交代没开始 | 再改东西 | 正在做 checking | 正在独立检查候选改动 |
刚交代没开始 | 停止 | 待开始 idle | 你停止了上一轮，还没有安排下一步。 | 已停止。
刚交代没开始 | 调整目标 | 正在做 queued | 等同一目录里的另一件做完 |
刚交代没开始 | 确认做完 | 正在做 queued | 等同一目录里的另一件做完 | 有对话正在执行或等待审批
刚交代没开始 | 设备断线 | 等你 working | 没有新进展 · 正在执行当前指令 | 没有新进展 · 正在执行当前指令
正在做 | 问一句 | 正在做 checking | 正在独立检查候选改动 |
正在做 | 再改东西 | 正在做 checking | 正在独立检查候选改动 |
正在做 | 停止 | 等你 review half | 你停下了这一轮，login.go 改了还没有检查和提交。 | 正在停止。
正在做 | 调整目标 | 等你 review revised | 执行期间目标或托管范围变了，login.go 改了还没有检查和提交。 |
正在做 | 确认做完 | 正在做 working | 正在执行当前指令 | 有对话正在执行或等待审批
正在做 | 设备断线 | 等你 working | 没有新进展 · 正在执行当前指令 | 没有新进展 · 正在执行当前指令
正在检查 | 问一句 | 正在做 checking | 正在独立检查候选改动 |
正在检查 | 再改东西 | 正在做 checking | 正在独立检查候选改动 |
正在检查 | 停止 | 等你 review stopped | 你停下了检查，login.go 改了还没有提交。 | 已停下检查，login.go 改了还没有提交。想接着做，在这里说一声。不用再改的话，回「检查并提交」。
正在检查 | 调整目标 | 正在做 checking | 正在独立检查候选改动 |
正在检查 | 确认做完 | 正在做 checking | 正在独立检查候选改动 | 有改动正在检查，还没有提交。等有了结果再确认做完
正在检查 | 设备断线 | 正在做 checking | 正在独立检查候选改动 · mac 在 * 回来，从那时起重新计时 | mac 不在线，等它回来接着检查，这段时间不计时
正在提交 | 问一句 | 正在做 closing | 检查通过，准备把已验证的提交快进到目标分支 |
正在提交 | 再改东西 | 正在做 closing | 检查通过，准备把已验证的提交快进到目标分支 |
正在提交 | 停止 | 正在做 closing | 检查通过，准备把已验证的提交快进到目标分支 | 检查已经通过，正在提交，停不下来。提交完会告诉你。
正在提交 | 调整目标 | 正在做 closing | 检查通过，准备把已验证的提交快进到目标分支 |
正在提交 | 确认做完 | 正在做 closing | 检查通过，准备把已验证的提交快进到目标分支 | 有改动正在提交。等有了结果再确认做完
正在提交 | 设备断线 | 正在做 closing | 检查通过，准备把已验证的提交快进到目标分支 · mac 在 * 回来，从那时起重新计时 | mac 不在线，等它回来接着检查，这段时间不计时
自动返修 | 问一句 | 正在做 checking | 正在独立检查候选改动 |
自动返修 | 再改东西 | 正在做 checking | 正在独立检查候选改动 |
自动返修 | 停止 | 等你 review failed | 独立检查尚未通过，请核对。calculation mismatch | 正在停止。
自动返修 | 调整目标 | 等你 review failed | 独立检查尚未通过，请核对。calculation mismatch |
自动返修 | 确认做完 | 正在做 repairing failed | 独立检查未通过，正在进行第 1 次返修 | 有改动没通过检查，正在返修，还没有提交。等有了结果再确认做完
自动返修 | 设备断线 | 等你 repairing failed | 没有新进展 · 独立检查未通过，正在进行第 1 次返修 | 没有新进展 · 独立检查未通过，正在进行第 1 次返修
等条件 | 问一句 | 等条件 waiting | 等待* |
等条件 | 再改东西 | 等条件 waiting | 等待*；改的东西另立一件在检查 |
等条件 | 停止 | 等条件 waiting | 等待* | 这条对话现在没有在跑的任务。
等条件 | 调整目标 | 待开始 idle | 第 2 版暂无执行指令，请在事项详情中安排下一步 |
等条件 | 确认做完 | 刚完成 done | 已标记完成，未核实独立交付 | 关了
等条件 | 设备断线 | 等条件 waiting | 等待* | 等待*
没通过 | 问一句 | 等你 review failed | 独立检查尚未通过，请核对。calculation mismatch |
没通过 | 再改东西 | 正在做 checking | 正在独立检查候选改动 |
没通过 | 停止 | 等你 review failed | 独立检查尚未通过，请核对。calculation mismatch | 这条对话现在没有在跑的任务。
没通过 | 调整目标 | 等你 review failed | 独立检查尚未通过，请核对。calculation mismatch |
没通过 | 确认做完 | 等你 review failed | 独立检查尚未通过，请核对。calculation mismatch | 还有 1 个文件改了没提交：login.go。算做完以后它们留在设备上不动。确定要这样，再确认一次
没通过 | 设备断线 | 等你 review failed | 独立检查尚未通过，请核对。calculation mismatch | 独立检查尚未通过，请核对。calculation mismatch
没法检查 | 问一句 | 等你 review blocked | 独立检查尚未通过，请核对。calculation mismatch |
没法检查 | 再改东西 | 正在做 checking | 正在独立检查候选改动 |
没法检查 | 停止 | 等你 review blocked | 独立检查尚未通过，请核对。calculation mismatch | 这条对话现在没有在跑的任务。
没法检查 | 调整目标 | 等你 review blocked | 独立检查尚未通过，请核对。calculation mismatch |
没法检查 | 确认做完 | 等你 review blocked | 独立检查尚未通过，请核对。calculation mismatch | 还有 1 个文件改了没提交：login.go。算做完以后它们留在设备上不动。确定要这样，再确认一次
没法检查 | 设备断线 | 等你 review blocked | 独立检查尚未通过，请核对。calculation mismatch | 独立检查尚未通过，请核对。calculation mismatch
等确认 | 问一句 | 等你 confirm | 检查通过，已提交到 mac 的 main，没有推送（login.go）。等你确认是否做完。 |
等确认 | 再改东西 | 正在做 checking | 正在独立检查候选改动 |
等确认 | 停止 | 等你 confirm | 检查通过，已提交到 mac 的 main，没有推送（login.go）。等你确认是否做完。 | 这条对话现在没有在跑的任务。
等确认 | 调整目标 | 待开始 idle | 第 2 版暂无执行指令，请在事项详情中安排下一步 |
等确认 | 确认做完 | 刚完成 done | 你已确认做完 · 检查通过，已提交到 mac 的 main，没有推送（login.go） | 关了
等确认 | 设备断线 | 等你 confirm | 检查通过，已提交到 mac 的 main，没有推送（login.go）。等你确认是否做完。 | 检查通过，已提交到 mac 的 main，没有推送（login.go）。等你确认是否做完。
连续失败暂停 | 问一句 | 等你 review failed | 独立检查尚未通过，请核对。calculation mismatch |
连续失败暂停 | 再改东西 | 正在做 checking | 正在独立检查候选改动 |
连续失败暂停 | 停止 | 等你 paused failed | 连续 3 次没做完，已自动暂停。最后一次：模型服务出错。还有 1 个文件改了没提交：login.go。想接着做，在原对话里说一声。 | 这条对话现在没有在跑的任务。
连续失败暂停 | 调整目标 | 等你 paused failed | 连续 3 次没做完，已自动暂停。最后一次：模型服务出错。还有 1 个文件改了没提交：login.go。想接着做，在原对话里说一声。 |
连续失败暂停 | 确认做完 | 等你 paused failed | 连续 3 次没做完，已自动暂停。最后一次：模型服务出错。还有 1 个文件改了没提交：login.go。想接着做，在原对话里说一声。 | 它已自动暂停。要算做完，在原对话里说一声
连续失败暂停 | 设备断线 | 等你 paused failed | 连续 3 次没做完，已自动暂停。最后一次：模型服务出错。还有 1 个文件改了没提交：login.go。想接着做，在原对话里说一声。 | 连续 3 次没做完，已自动暂停。最后一次：模型服务出错。还有 1 个文件改了没提交：login.go。想接着做，在原对话里说一声。
已做完 | 问一句 | 刚完成 done | 你已确认做完 · 检查通过，已提交到 mac 的 main，没有推送（login.go） |
已做完 | 再改东西 | 刚完成 done | 你已确认做完 · 检查通过，已提交到 mac 的 main，没有推送（login.go）；改的东西另立一件在检查 |
已做完 | 停止 | 刚完成 done | 你已确认做完 · 检查通过，已提交到 mac 的 main，没有推送（login.go） | 这条对话现在没有在跑的任务。
已做完 | 调整目标 | 刚完成 done | 你已确认做完 · 检查通过，已提交到 mac 的 main，没有推送（login.go） | 请先重新打开事项
已做完 | 确认做完 | 刚完成 done | 你已确认做完 · 检查通过，已提交到 mac 的 main，没有推送（login.go） | 请先重新打开事项
已做完 | 设备断线 | 刚完成 done | 你已确认做完 · 检查通过，已提交到 mac 的 main，没有推送（login.go） | 你已确认做完 · 检查通过，已提交到 mac 的 main，没有推送（login.go）
`

func TestEveryStepFromEveryState(t *testing.T) {
	want := map[string][2]string{}
	for line := range strings.Lines(strings.TrimSpace(everyStep)) {
		cells := strings.Split(line, "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		want[cells[0]+"/"+cells[1]] = [2]string{cells[2] + " | " + cells[3], cells[4]}
	}
	if len(want) != len(standings)*len(actions) {
		t.Fatalf("%d rows", len(want))
	}
	like := func(text, pattern string) bool {
		ok, err := regexp.MatchString("^"+strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*")+"$", text)
		return ok && err == nil
	}
	for _, st := range standings {
		for _, act := range actions {
			name := st.name + "/" + act.name
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				c := &aCase{world: newWorld(t, 0)}
				st.get(c)
				act.do(c)
				if got := c.stands(); !like(got, want[name][0]) {
					c.fail("现在是 %s\n应当是 %s", got, want[name][0])
				}
				if !like(c.said, want[name][1]) {
					c.fail("回答是 %q，应当是 %q", c.said, want[name][1])
				}
				c.look()
				c.goesOn(c.goals[0], c.tid) // whatever it is, there is a way on
			})
		}
	}
}

// aCase is one goal in one state, to which the owner does one thing.
type aCase struct {
	*world
	tid  domain.ThreadID
	mid  domain.MissionID
	said string // what the action was answered with
}

// given is a goal whose first turn has begun, and has done nothing yet.
func (c *aCase) given() *aTurn {
	c.t.Helper()
	tid, mid, turn := c.goal(c.text("登录页你盯到上线"), "登录页上线")
	c.tid, c.mid = tid, mid
	c.goals = append(c.goals, &aGoal{mid: mid, tids: []domain.ThreadID{tid}})
	return turn
}

func (c *aCase) changes(turn *aTurn, how string) {
	c.t.Helper()
	c.edit("login.go", c.text("改"))
	c.over(turn, how)
}

func (c *aCase) changed() {
	c.t.Helper()
	c.changes(c.given(), "done")
}

func (c *aCase) results(verdict string) {
	c.t.Helper()
	c.checks(verdict)
	c.settle()
}

func (c *aCase) committed() {
	c.t.Helper()
	c.changed()
	c.results("passed")
	c.checks("")
}

// stands is where the goal is shown, what holds its files, how many are not
// committed, and whether it can be called done right now.
func (c *aCase) stands() string {
	c.t.Helper()
	lane, phase, detail, _ := c.shows(c.mid)
	hold := ""
	if u := c.control(c.mid).Uncommitted; u != nil {
		hold = " " + string(u.Hold)
	}
	where := strings.TrimSpace(lane+" "+phase+hold) + " | " + detail
	if mid, _, _ := beingChecked(c.t.Context(), c.h, c.tid); mid != "" && mid != c.mid {
		where += "；改的东西另立一件在检查"
	}
	return where
}

// says of an aCase has the model answer, with or without changing something.
func (c *aCase) turn(text string, edits bool) {
	c.t.Helper()
	c.speaks(c.tid, c.text(text), "") // less than the conversation has would stop what runs there
	for range 5 {
		turn := c.running()
		if turn == nil {
			return
		}
		mine := strings.Contains(turn.cmd.UserPrompt, text)
		if !mine && turn.cmd.ThreadID == c.tid || mine && edits {
			c.edit(map[bool]string{true: "title.go", false: "login.go"}[mine], c.text("改"))
		}
		c.over(turn, "done")
		if mine {
			return
		}
	}
	c.fail("「%s」一直没轮到", text)
}

var standings = []struct {
	name string
	get  func(*aCase)
}{
	{"刚交代没开始", func(c *aCase) {
		c.over(c.given(), "done")
		atHome(c.t, c.h, c.text("另一件事，先占着目录"), nil)
		c.settle()
		c.speaks(c.tid, c.text("开始做"), "default")
	}},
	{"正在做", func(c *aCase) {
		c.given()
		c.edit("login.go", "改到一半")
	}},
	{"正在检查", (*aCase).changed},
	{"正在提交", func(c *aCase) { c.changed(); c.results("committing") }},
	{"自动返修", func(c *aCase) { c.changed(); c.results("failed"); c.checks("") }},
	{"等条件", func(c *aCase) {
		c.committed()
		turn := c.speaks(c.tid, c.text("明天再接着做"), "default")
		asks(c.t, c.h, turn.cmd, map[string]any{"action": "wait", "until": "time", "seconds": 86400, "then": "接着做"})
		c.over(turn, "done")
	}},
	{"没通过", func(c *aCase) {
		c.changed()
		for range 3 {
			c.results("failed")
			if turn := c.running(); turn != nil {
				c.changes(turn, "done")
			}
		}
		c.checks("")
	}},
	{"没法检查", func(c *aCase) { c.changed(); c.results("review"); c.checks("") }},
	{"等确认", (*aCase).committed},
	{"连续失败暂停", func(c *aCase) {
		c.committed()
		c.breaksDown(c.tid)
		c.checks("")
	}},
	{"已做完", func(c *aCase) {
		c.committed()
		if code, body := c.confirms(c.mid, ""); code != 200 {
			c.fail("%d %s", code, body)
		}
	}},
}

var actions = []struct {
	name string
	do   func(*aCase)
}{
	{"问一句", func(c *aCase) { c.turn("做到哪了", false) }},
	{"再改东西", func(c *aCase) { c.turn("标题再改短", true) }},
	{"停止", func(c *aCase) {
		turn := c.running()
		var out struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal([]byte(c.stopsWork(c.tid)), &out); err != nil {
			c.t.Fatal(err)
		}
		c.said = out.Message
		if c.stops[turn] {
			c.over(turn, "killed")
		}
	}},
	{"调整目标", func(c *aCase) {
		code, body := c.onPage(c.mid, "revise", map[string]any{"goal": "登录页上线，含找回密码", "reason": "加一条"})
		c.said = body
		if code == 200 {
			c.said = ""
		}
		if turn := c.running(); turn != nil && turn.cmd.SessionID == latestSession(c.t, c.h, c.tid) {
			c.over(turn, "done")
		}
		c.settle()
	}},
	{"确认做完", func(c *aCase) {
		code, body := c.confirms(c.mid, "")
		c.said = body
		if code == 200 {
			c.said = "关了"
		}
		c.settle()
	}},
	{"设备断线", func(c *aCase) {
		c.drop()
		c.later(2 * time.Hour)
		c.settle()
		_, _, c.said, _ = c.shows(c.mid)
		c.returns()
	}},
}
