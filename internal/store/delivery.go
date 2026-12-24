package store

import (
	"regexp"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// Derive the denominator from the policy pinned at the start of the job.
// An absent receipt is unknown, not a failure and never an implicit pass.
func (c MissionControl) DeliveryChecklist() []CheckResult {
	if c.Job == nil {
		return c.Evidence
	}
	// These names are what a receipt is stored under, whatever the language.
	steps := []string{say.Later("独立检查")}
	if c.Job.Finish == "staging" {
		steps = append(steps, say.Later("构建"))
	}
	if c.Job.Finish == "commit" || c.Job.Finish == "staging" {
		steps = append(steps, say.Later("分支集成"))
	}
	if c.Job.Finish == "staging" {
		steps = append(steps, say.Later("演练部署"), say.Later("健康回读"))
	}
	out := make([]CheckResult, 0, len(steps))
	for _, name := range steps {
		item := CheckResult{Step: name, Missing: true, Detail: say.T("尚未收到本次回执")}
		found := false
		for _, ev := range c.Evidence {
			if ev.Step != name {
				continue
			}
			if found {
				item = CheckResult{Step: name, Detail: say.T("收到重复回执，请核对")}
				break
			}
			item, found = ev, true
		}
		item.Step = say.T(name)
		out = append(out, item)
	}
	return out
}

var deliveryCommit = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
var deliveryHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

// A passed RPC must describe the same candidate across check, integration
// and release, even if the Hub restarted between steps.
func (c MissionControl) ReceiptProblem(r protocol.ProjectResult) string {
	q := c.Job
	if q == nil {
		return say.T("缺少交付任务")
	}
	if strings.TrimSpace(r.Summary) == "" || !deliveryCommit.MatchString(r.Commit) {
		return say.T("回执缺少结果说明或完整提交号")
	}
	if (q.Check == "regression" || r.BinaryHash != "") && !deliveryHash.MatchString(r.BinaryHash) {
		return say.T("回执缺少有效的构建 SHA-256")
	}
	if (q.Check != "go-test" && q.Check != "regression") || (q.Finish != "verify" && q.Finish != "commit" && q.Finish != "staging") || (q.Finish == "staging" && q.Check != "regression") {
		return say.T("检查与收尾策略不匹配")
	}
	switch q.Step {
	case "check":
		return ""
	case "integrate":
		if q.Finish == "verify" {
			return say.T("当前策略不包含分支集成")
		}
	case "release":
		if q.Finish != "staging" {
			return say.T("当前策略不包含演练部署")
		}
	default:
		return say.T("无法识别交付步骤")
	}
	var check, build, integrated CheckResult
	for _, ev := range c.Evidence {
		switch ev.Step {
		case "独立检查":
			check = ev
		case "构建":
			build = ev
		case "分支集成":
			integrated = ev
		}
	}
	// Older Hubs stored the full pair only in the generated build detail.
	legacy := q.Check == "regression" && build.Passed && build.Commit == "" && build.BinaryHash == "" && build.Detail == r.Commit+" · "+r.BinaryHash
	matches := func(ev CheckResult) bool {
		if legacy && ev.Commit == "" && ev.BinaryHash == "" {
			return ev.Passed
		}
		return ev.Passed && ev.Commit == r.Commit && ev.BinaryHash == r.BinaryHash
	}
	if !matches(check) {
		return say.T("回执与独立检查的提交号或构建 SHA-256 不一致")
	}
	if q.Check == "regression" && !matches(build) {
		return say.T("缺少对应版本的构建记录")
	}
	if q.Step == "release" && !matches(integrated) {
		return say.T("缺少对应版本的分支集成成功记录")
	}
	return ""
}

// VerifiedJob says that the receipts of the current job prove every step its
// project asks for. Whether that is all the goal asked for is not in them.
func (c MissionControl) VerifiedJob() bool {
	if c.Job == nil || c.WaitID != "" {
		return false
	}
	if map[string]string{"verify": "check", "commit": "integrate", "staging": "release"}[c.Job.Finish] != c.Job.Step {
		return false
	}
	seen := make(map[string]bool)
	for _, ev := range c.Evidence {
		if !ev.Passed || ev.Missing || seen[ev.Step] {
			return false
		}
		seen[ev.Step] = true
	}
	checks := c.DeliveryChecklist()
	for _, item := range checks {
		if item.Missing || !item.Passed {
			return false
		}
	}
	last := checks[len(checks)-1]
	if c.Job.Step == "release" {
		deploy := checks[len(checks)-2]
		if deploy.Commit != last.Commit || deploy.BinaryHash != last.BinaryHash {
			return false
		}
	}
	return c.ReceiptProblem(protocol.ProjectResult{Summary: last.Detail, Commit: last.Commit, BinaryHash: last.BinaryHash}) == ""
}

// SetAside makes room for what comes next. How far the goal had got stays on
// record until another change is checked, and so does a change that is not
// committed, with the check it is in.
func (c *MissionControl) SetAside() {
	if c.Phase == "review" && c.VerifiedJob() {
		c.Reached = &Reached{c.Generation, c.Detail, c.Job, c.Evidence}
	}
	c.Command = ""
	if !c.Uncommitted.Open() {
		c.Job, c.Evidence, c.Attempt = nil, nil, 0
	}
}

// Return puts a goal back to where it waited for its owner's word. It reports
// whether there was such a point.
func (c *MissionControl) Return() bool {
	r := c.Reached
	if r == nil {
		return false
	}
	c.Phase, c.Detail, c.Asked, c.AskAt = "review", r.Detail, true, time.Time{}
	c.Job, c.Evidence, c.Reached = r.Job, r.Evidence, nil
	return true
}

// Unfinished says why nobody can call a goal done yet, or nothing.
func (c MissionControl) Unfinished() string {
	u := c.Uncommitted
	switch {
	case c.Phase == "queued":
		return say.T("刚交代的事还没开始做")
	case c.Phase == "repairing":
		return say.T("有改动没通过检查，正在返修，还没有提交")
	case u.Open() && u.Hold == "" && c.Blind != nil:
		return say.T("有改动还没有检查，设备看不清项目目录：%s", c.Blind.Why)
	case u.Open() && u.Hold == "" && c.Job != nil && c.Job.Step != "check":
		return say.T("有改动正在提交")
	case u.Open() && u.Hold == "":
		return say.T("有改动正在检查，还没有提交")
	}
	return ""
}
