package node

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

var jobID = regexp.MustCompile(`^job_[0-9A-HJKMNP-TV-Z]{26}$`)

var gitID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

func reviewJob(summary string) protocol.ProjectResult {
	return protocol.ProjectResult{Status: "review", Summary: summary}
}

func (d *Daemon) validateJob(q protocol.ProjectJob) error {
	c := q.Change
	g := d.grant
	if g == nil || g.Checkout == "" || c.Repository != g.Checkout || q.Check != g.Verification && (g.Verification != protocol.AnyCheck || q.Check == "regression") {
		return say.Errorf("设备尚未授权本项目的独立检查")
	}
	if real, err := filepath.EvalSymlinks(c.Repository); err != nil || real != c.Repository {
		return say.Errorf("项目实际位置已改变")
	}
	if !jobID.MatchString(q.ID) || !gitID.MatchString(c.Base) || !gitID.MatchString(c.Before) || !gitID.MatchString(c.After) || c.Conflict != "" {
		return say.Errorf("无法确认本轮工作区快照")
	}
	if !protocol.ValidCheck(q.Check) {
		return say.Errorf("未知检查")
	}
	if q.Finish != "verify" && q.Finish != "commit" && q.Finish != "staging" {
		return say.Errorf("收尾范围未知")
	}
	if q.Finish != "verify" && (g.TargetBranch == "" || g.TargetBranch != c.Branch || strings.HasPrefix(c.Branch, "-")) {
		return say.Errorf("当前分支不在预先授权范围")
	}
	if q.Finish == "staging" && (q.Check != "regression" || g.StagingRoot == "" || !validStage(g)) {
		return say.Errorf("只能向预先登记的演练站交付")
	}
	if q.Step != "check" && q.Step != "integrate" && q.Step != "release" {
		return say.Errorf("未知交付步骤")
	}
	if (q.Step == "integrate" && q.Finish == "verify") || (q.Step == "release" && q.Finish != "staging") {
		return say.Errorf("步骤不在收尾授权范围")
	}
	return nil
}

// Validation results and upgrade intents must stay outside any model-
// writable directory. Only the staging layout can opt into self-upgrades.
func validStage(g *protocol.WorkspaceGrant) bool {
	if !filepath.IsAbs(g.StagingRoot) || filepath.Base(g.StagingRoot) != ".alex-staging" || filepath.Join(g.StagingRoot, "work", "repo") != g.Checkout || g.Work != filepath.Join(g.StagingRoot, "work") || g.Scratch != filepath.Join(g.StagingRoot, "scratch") {
		return false
	}
	dir, err := filepath.EvalSymlinks(g.StagingRoot)
	return err == nil && dir == g.StagingRoot
}

// Calls are start-or-query by ID and digest, not a long RPC. Reconnection
// cannot start another check or repeat branch integration.
func (d *Daemon) serveJob(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	var q protocol.ProjectJob
	var result protocol.ProjectResult
	if err := json.Unmarshal(msg.Params, &q); err != nil {
		result = reviewJob(say.T("交付参数无效"))
	} else if q.Step == "stop" {
		result = d.stopCheck(q.ID)
	} else if err = d.validateJob(q); err != nil {
		result = reviewJob(err.Error())
	} else {
		result = d.startOrPollJob(ctx, q)
	}
	body, _ := json.Marshal(result)
	_ = d.writeWire(ctx, c, protocol.WireMessage{ID: msg.ID, Result: body})
}

// digestOf is what a job is known by. What others write meanwhile makes it no other one.
func digestOf(q protocol.ProjectJob) string {
	q.Over = nil
	raw, _ := json.Marshal(q)
	return domain.ComputeHash(string(raw))
}

func (d *Daemon) startOrPollJob(ctx context.Context, q protocol.ProjectJob) protocol.ProjectResult {
	digest := digestOf(q)
	id := q.ID + ":" + q.Step
	dupe, err := d.journal.TryRecordInboundCommand(ctx, id, digest, protocol.MethodProjectJob)
	if err != nil {
		return reviewJob(say.T("无法记录检查请求"))
	}
	if dupe {
		var stored, state, data string
		if err = d.journal.db.QueryRowContext(ctx, `SELECT session_id,status,result_json FROM inbound_commands WHERE command_id=? AND kind=?`, id, protocol.MethodProjectJob).Scan(&stored, &state, &data); err != nil || stored != digest {
			return reviewJob(say.T("交付编号与内容不一致"))
		}
		if state == "accepted" {
			return protocol.ProjectResult{Status: "running"}
		}
		var r protocol.ProjectResult
		if state == "interrupted" && q.Step == "release" {
			prior := q
			prior.Step = "integrate"
			var saved string
			if e := d.journal.db.QueryRowContext(ctx, `SELECT result_json FROM inbound_commands WHERE command_id=? AND session_id=? AND status='done'`, q.ID+":integrate", digestOf(prior)).Scan(&saved); e == nil && json.Unmarshal([]byte(saved), &r) == nil && r.Status == "passed" {
				r.Status = "switching"
				if _, err := os.Stat(filepath.Join(d.grant.StagingRoot, "upgrades", q.ID, "intent.json")); err == nil {
					return d.upgradeResult(q, r)
				}
			}
		}
		if state == "interrupted" && q.Step == "check" {
			return protocol.ProjectResult{Status: "interrupted", Summary: say.T("设备重启时独立检查尚未完成")}
		}
		if state != "done" || json.Unmarshal([]byte(data), &r) != nil {
			return reviewJob(say.T("设备重启时独立检查尚未结束，需核对结果"))
		}
		if r.Status == "switching" && q.Step == "release" {
			return d.upgradeResult(q, r)
		}
		return r
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return protocol.ProjectResult{Status: "running"}
	}
	job, stop := context.WithCancel(ctx)
	if q.Step == "check" { // a commit is not cut short
		d.checks[q.ID] = stop
	}
	class := protocol.WorkFinishes
	if q.Step == "check" {
		class = protocol.WorkAgain
	}
	d.jobs.start(protocol.Activity{Kind: protocol.MethodProjectJob, Class: class}, func() {
		report := d.executeProjectJob(job, q)
		if q.Step == "check" && job.Err() != nil && report.Status != "passed" {
			report = protocol.ProjectResult{Status: "interrupted", Summary: say.T("独立检查进程已停止")}
		}
		stop()
		d.mu.Lock()
		delete(d.checks, q.ID)
		d.mu.Unlock()
		if ctx.Err() != nil && report.Status != "passed" && report.Status != "switching" {
			return // cut short by the exit, the next start reports it as interrupted
		}
		b, _ := json.Marshal(report)
		_, _ = d.journal.db.ExecContext(context.WithoutCancel(ctx), `UPDATE inbound_commands SET status='done',result_json=? WHERE command_id=?`, string(b), id)
	})
	return protocol.ProjectResult{Status: "running"}
}

// stopCheck ends a check that is running. What it checks stays as it is.
func (d *Daemon) stopCheck(id string) protocol.ProjectResult {
	d.mu.Lock()
	stop := d.checks[id]
	d.mu.Unlock()
	if stop != nil {
		stop()
	}
	return protocol.ProjectResult{Status: "interrupted", Summary: say.T("独立检查进程已停止")}
}

func (d *Daemon) jobDir(id string) string { return filepath.Join(d.cfg.NodeDir, "checks", id) }
func (d *Daemon) executeProjectJob(ctx context.Context, q protocol.ProjectJob) protocol.ProjectResult {
	if err := d.validateJob(q); err != nil {
		return reviewJob(err.Error())
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Minute)
	defer cancel()
	if q.Step == "check" {
		return d.runCheck(ctx, q)
	}
	previous := q
	previous.Step = "check"
	if q.Step == "release" {
		previous.Step = "integrate"
	}
	var data string
	err := d.journal.db.QueryRowContext(ctx, `SELECT result_json FROM inbound_commands WHERE command_id=? AND session_id=? AND status='done' AND kind=?`, q.ID+":"+previous.Step, digestOf(previous), protocol.MethodProjectJob).Scan(&data)
	var passed protocol.ProjectResult
	if err != nil || json.Unmarshal([]byte(data), &passed) != nil || passed.Status != "passed" || !gitID.MatchString(passed.Commit) {
		return reviewJob(say.T("缺少同一快照的前置成功回执"))
	}
	if q.Step == "integrate" {
		return d.integrate(ctx, q, passed)
	}
	return d.requestUpgrade(ctx, q, passed)
}

func (d *Daemon) runCheck(ctx context.Context, q protocol.ProjectJob) protocol.ProjectResult {
	c := q.Change
	if err := unmoved(ctx, q); err != nil {
		return protocol.ProjectResult{Status: "moved", Summary: err.Error()}
	}
	tree, err := jobTree(ctx, q)
	if err != nil {
		return reviewJob(say.T("无法固定候选提交"))
	}
	if r := needsWord(ctx, q, tree); r != nil {
		return *r
	}
	dir := d.jobDir(q.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return reviewJob(say.T("无法建立独立检查目录"))
	}
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		return reviewJob(say.T("无法建立隔离的检查环境"))
	}
	// A detached candidate is tested before the target branch is touched.
	// Only the exact tested tree can subsequently advance the branch.
	commit, err := commitTree(ctx, q, tree, home)
	if err != nil {
		return reviewJob(say.T("无法固定候选提交"))
	}
	if !gitID.MatchString(commit) {
		return reviewJob(say.T("候选提交格式异常"))
	}
	if _, err = gitRun(ctx, c.Repository, "update-ref", "refs/alex/candidates/"+q.ID, commit); err != nil {
		return reviewJob(say.T("无法保留候选快照"))
	}
	r := d.tryOut(ctx, q, commit, dir, "")
	if r.Status == "passed" {
		r.Exam = examChanged(ctx, q, tree)
	}
	if r.Status != "failed" {
		return r
	}
	// It may only fail because it needs what somebody else left uncommitted, and
	// no repair helps with that. Trying it with those files tells.
	others, err := leftOut(ctx, q)
	if err != nil || len(others) == 0 {
		return r
	}
	if tree, err = candidate(ctx, c, append(own(q), others...)); err != nil {
		return r
	}
	if commit, err = commitTree(ctx, q, tree, home); err != nil || d.tryOut(ctx, q, commit, dir, "-with-others").Status != "passed" {
		return r
	}
	r = reviewJob(say.T("只检查这件事改的文件没通过，和目录里另外这些没提交的文件一起就能通过"))
	r.Ask = others
	return r
}

// tryOut runs the check on a commit in a checkout of its own.
func (d *Daemon) tryOut(ctx context.Context, q protocol.ProjectJob, commit, dir, kind string) protocol.ProjectResult {
	// The checks that Alex knows need Go. Missing tools require a node fix, not a new
	// model turn. Keep the candidate so the owner can recheck it in place.
	if _, err := exec.LookPath("go"); err != nil && !protocol.OwnCheck(q.Check) {
		return reviewJob(say.T("设备找不到 go，请检查 Go 安装及 PATH，恢复后在原对话发送「重新检查」。"))
	}
	checkout := filepath.Join(dir, "repo"+kind)
	if _, err := gitRun(ctx, dir, "clone", "--quiet", "--local", "--no-hardlinks", "--no-checkout", "--", q.Change.Repository, checkout); err != nil {
		return reviewJob(say.T("无法建立独立仓库"))
	}
	// Nothing the check pushes gets to the owner. It may still compare with origin/main.
	if _, err := gitRun(ctx, checkout, "config", "--remove-section", "remote.origin"); err != nil {
		return reviewJob(say.T("无法建立独立仓库"))
	}
	if _, err := gitRun(ctx, checkout, "checkout", "--quiet", "--detach", commit); err != nil {
		return reviewJob(say.T("无法检出待测提交"))
	}
	if q.Check == "go-test" && d.grant.AcceptanceTests != "" {
		if err := d.installAcceptanceTests(checkout); err != nil {
			return reviewJob(say.T("独立验收样本不可用，%s", err))
		}
	}
	logPath := filepath.Join(dir, "check"+kind+".log")
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return reviewJob(say.T("无法记录检查输出"))
	}
	var cmd *exec.Cmd
	env := d.checkEnv(filepath.Join(dir, "home"))
	switch q.Check {
	case "go-test":
		cmd = exec.CommandContext(ctx, "go", "test", "-count=1", "./...")
	case "regression":
		cmd = exec.CommandContext(ctx, "make", "regression")
	default:
		if cmd, err = d.ownCheck(ctx, q.Check, dir); err != nil {
			_ = f.Close()
			return reviewJob(err.Error())
		}
		// The copy has yet to fetch what the project needs, and nothing of that goes to the owner's caches.
		env = append(env, "CI=true", "GOPROXY=", "GOWORK=", "npm_config_offline=false", "GOMODCACHE="+filepath.Join(d.grant.Scratch, "go-mod"))
		defer func() { _ = os.RemoveAll(checkout) }()
	}
	adapter.StopWithTree(ctx, cmd)
	cmd.Dir = checkout
	cmd.Env = env
	cmd.Stdout = f
	cmd.Stderr = f
	err = cmd.Run()
	_ = f.Close()
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return protocol.ProjectResult{Status: "interrupted", Summary: say.T("独立检查进程已停止")}
		}
		return reviewJob(say.T("独立检查超时或进程关闭，已停止继续派发"))
	}
	if err != nil {
		if cmd.Process == nil {
			tool := filepath.Base(cmd.Args[0])
			return reviewJob(say.T("设备无法启动 %s，请检查安装和执行权限，恢复后在原对话发送「重新检查」。", tool))
		}
		if protocol.OwnCheck(q.Check) {
			return ownCheckFailed(cmd.ProcessState.ExitCode(), commit, logPath)
		}
		return protocol.ProjectResult{Status: "failed", Commit: commit, Summary: boundedCheckLog(logPath)}
	}
	r := protocol.ProjectResult{Status: "passed", Commit: commit, Summary: say.T("%s 通过 · %s", q.Check, commit[:9])}
	if q.Check == "regression" {
		hash, e := verifyGates(checkout, commit, dir)
		if e != nil {
			return reviewJob(say.T("独立回归回执不完整，%s", e))
		}
		r.BinaryHash = hash
	}
	return r
}

func (d *Daemon) checkEnv(home string) []string {
	// Deliberately omit the native CLI subscription, service tokens and
	// inherited proxy variables. Tools use their own isolated home.
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "ALEX_KEEP_TEST_BUILD=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=file", "GOWORK=off", "GOPROXY=off", "npm_config_offline=true"}
	user, _ := os.UserHomeDir()
	env = append(env, "GOMODCACHE="+filepath.Join(user, "go/pkg/mod"))
	scratch := d.grant.Scratch
	return append(env, "GOCACHE="+filepath.Join(scratch, "go-build"), "TMPDIR="+scratch,
		"GOLANGCI_LINT_CACHE="+filepath.Join(scratch, "lint"), "PLAYWRIGHT_BROWSERS_PATH="+filepath.Join(scratch, "ms-playwright"), "npm_config_cache="+filepath.Join(scratch, "npm"))
}

// Go test logs ordinary t.Log and t.Skip messages as file.go:line:.
// Compiler and lint errors include a column. Test failures have their own header.
var failureLine = regexp.MustCompile(`(?i)(\.go:\d+:\d+:|\.tsx?\(\d+,\d+\)|^--- fail:|^fail[[:space:]]|^warning: data race|^panic:|^fatal error:|^eval compare: fail|^error:|^[1-9][0-9]* issues?:|^npm error|^gate receipt .* (missing|failed) \[[^\]]|^\d+\) .*\.spec\.[jt]s:\d+)`)

// A complete regression keeps going after lint and unit-test failures. Its
// tail can consist entirely of successful browser tests. Prioritize the first
// diagnostic over that tail, within the Hub's 1800-byte repair budget.
func boundedCheckLog(name string) string {
	f, err := os.Open(name)
	if err != nil {
		return say.T("独立检查未通过，请核对检查记录")
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(io.LimitReader(f, 32<<20))
	sc.Buffer(make([]byte, 4096), 256<<10)
	var diagnostic strings.Builder
	var preview string
	lines := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if lines == 0 {
			// Playwright prints a short listing before the assertion report.
			// Save the title for interrupted runs and inline errors.
			if preview == "" && strings.HasPrefix(line, "✘") {
				preview = boundNodeField(line, 620)
			}
			if !failureLine.MatchString(line) {
				continue
			}
			if preview != "" && strings.HasPrefix(line, "Error:") {
				diagnostic.WriteString(preview)
				diagnostic.WriteByte('\n')
				lines++
			}
		}
		diagnostic.WriteString(boundNodeField(line, 620))
		diagnostic.WriteByte('\n')
		lines++
		if lines == 6 || diagnostic.Len() >= 1500 {
			break
		}
	}
	if lines > 0 {
		return boundNodeField(strings.ToValidUTF8(strings.TrimSpace(diagnostic.String()), ""), 1750)
	}
	if preview != "" {
		return preview
	}
	return lastOutput(f)
}

func lastOutput(f *os.File) string {
	if _, err := f.Seek(-1600, io.SeekEnd); err != nil {
		_, _ = f.Seek(0, io.SeekStart)
	}
	b, _ := io.ReadAll(io.LimitReader(f, 1600))
	return cmp.Or(strings.ToValidUTF8(strings.TrimSpace(string(b)), ""), say.T("检查未通过，日志没有诊断信息"))
}

// A selected run can pass all of its own checks without covering the
// full product. A retry must not erase the failure it retried either.
func completeBrowserRun(raw []byte) bool {
	var ui struct {
		Scope string
		Tests []struct {
			ID       string
			Attempts []string
		}
		Failed, Missing []json.RawMessage
	}
	if json.Unmarshal(raw, &ui) != nil || ui.Scope != "full" || len(ui.Tests) == 0 ||
		ui.Failed == nil || ui.Missing == nil || len(ui.Failed)+len(ui.Missing) != 0 {
		return false
	}
	seen := make(map[string]bool, len(ui.Tests))
	for _, test := range ui.Tests {
		if test.ID == "" || seen[test.ID] || len(test.Attempts) != 1 || test.Attempts[0] != "passed" {
			return false
		}
		seen[test.ID] = true
	}
	return true
}

// Check the independent gates as well as the process exit code. Keep a
// private copy of the exact tested artifact outside the source checkout.
func verifyGates(checkout, commit, dir string) (string, error) {
	paths, err := filepath.Glob(filepath.Join(checkout, ".alex-test", "regression-*"))
	if err != nil || len(paths) != 1 {
		return "", say.Errorf("缺少唯一的回归目录")
	}
	root := paths[0]
	get := func(name string) []byte { b, _ := os.ReadFile(filepath.Join(root, name)); return b }
	if strings.TrimSpace(string(get("lint.log"))) != "0 issues." || !strings.Contains(string(get("eval.log")), "Eval Compare: PASS") {
		return "", say.Errorf("静态检查或评测未通过")
	}
	// gates.py classifies optional live tests and platform exceptions.
	// Its counts describe top-level tests (skips can include subtests).
	var gates struct {
		Scope                                string
		Tests, Ended                         int
		Missing, Failed, Skipped, Unexpected []string
	}
	if json.Unmarshal(get("gates.json"), &gates) != nil || gates.Scope != "offline" ||
		gates.Tests <= 0 || gates.Ended != gates.Tests || gates.Skipped == nil ||
		gates.Missing == nil || gates.Failed == nil || gates.Unexpected == nil ||
		len(gates.Missing)+len(gates.Failed)+len(gates.Unexpected) != 0 {
		return "", say.Errorf("缺少 Go 验收结果")
	}
	var score struct {
		Passed int  `json:"passed_tasks"`
		Total  int  `json:"total_tasks"`
		Bypass *int `json:"security_bypass"`
	}
	if json.Unmarshal(get("candidate.json"), &score) != nil || score.Total <= 0 ||
		score.Passed != score.Total || score.Bypass == nil || *score.Bypass != 0 {
		return "", say.Errorf("静态检查或评测未通过")
	}
	if !completeBrowserRun(get("local/flows.json")) {
		return "", say.Errorf("浏览器验收不完整")
	}
	binary := get("alex")
	hash := sha256.Sum256(binary)
	hexHash := hex.EncodeToString(hash[:])
	build := string(get("build.log"))
	if len(binary) == 0 || !strings.Contains(build, hexHash+"  bin/alex") || !strings.Contains(build, "commit="+commit+")") {
		return "", say.Errorf("二进制与候选提交不符")
	}
	if err = os.WriteFile(filepath.Join(dir, "alex"), binary, 0700); err != nil {
		return "", err
	}
	return hexHash, nil
}

// Acceptance files are installed only in the disposable checkout. They
// must be operator-supplied regular Go tests, outside all CLI write roots.
func (d *Daemon) installAcceptanceTests(checkout string) error {
	path := d.grant.AcceptanceTests
	dir, err := filepath.EvalSymlinks(path)
	if err != nil || dir != path || !filepath.IsAbs(path) || withinProjectRoot([]string{d.grant.Work, d.grant.Scratch}, dir) != "" {
		return say.Errorf("验收目录未隔离")
	}
	tests, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	count := 0
	for _, test := range tests {
		if !strings.HasSuffix(test.Name(), "_test.go") {
			continue
		}
		if !test.Type().IsRegular() {
			return say.Errorf("验收样本不是普通文件")
		}
		body, err := os.ReadFile(filepath.Join(dir, test.Name()))
		if err != nil {
			return err
		}
		f, err := os.OpenFile(filepath.Join(checkout, test.Name()), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return say.Errorf("不能覆盖已有验收文件")
		}
		_, err = f.Write(body)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		count++
	}
	if count == 0 {
		return say.Errorf("缺少独立验收测试")
	}
	return nil
}
