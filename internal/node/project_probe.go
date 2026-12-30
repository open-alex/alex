package node

import (
	"context"
	"encoding/json"
	"errors"

	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/release"
	"github.com/open-alex/alex/internal/say"
)

var commitID = regexp.MustCompile(`^[a-fA-F0-9]{7,64}$`)

func (d *Daemon) projectProbe(ctx context.Context, q protocol.ProjectProbe) (protocol.ProbeResult, error) {
	var out protocol.ProbeResult
	if q.Kind == "git" || q.Kind == protocol.ProbeCI { // wherever the commit was made
		if err := d.mayLookIn(q.Repository); err != nil {
			return out, err
		}
	} else if d.grant == nil || d.grant.Checkout == "" || d.grant.Checkout != q.Repository {
		return out, say.Errorf("设备未授权这个项目")
	}
	root, err := filepath.EvalSymlinks(q.Repository)
	if err != nil || root != q.Repository {
		return out, say.Errorf("登记的项目位置已变化")
	}
	limit := 5 * time.Second
	if q.Kind == protocol.ProbeChanges {
		limit = changesTime
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	switch q.Kind {
	case protocol.ProbeChanges:
		if out.ProjectReport, err = d.lookAt(ctx, root, q.Session, q.Since); err != nil {
			err = errors.New(inGitsWords(err))
		}
		return out, err
	case protocol.ProbeStatus:
		out.Files, err = statusOf(ctx, root)
		return out, err
	case protocol.ProbeRecent:
		out.Recent, err = recentCommits(ctx, root)
		return out, err
	case "git":
		return d.commitIn(ctx, root, q)
	case protocol.ProbeCI:
		if !gitID.MatchString(q.Commit) {
			return out, say.Errorf("提交或分支无效")
		}
		look, err := d.lookAtCI(ctx, root, q.Commit)
		return look.ProbeResult, err
	case "check":
		if q.Name == "regression" {
			return d.regressionProbe(ctx, root)
		}
		// Specifying a probe requires node-local installation. It receives no
		// prompt, event payload, model credentials or user-supplied arguments.
		args := d.grant.Probes[q.Name]
		if len(args) == 0 || !filepath.IsAbs(args[0]) {
			return out, say.Errorf("设备尚未登记这项检查")
		}
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		adapter.StopWithTree(ctx, cmd)
		cmd.Dir = root
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + d.grant.Scratch, "TMPDIR=" + d.grant.Scratch}
		err = cmd.Run()
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			return out, say.Errorf("检查程序不可用")
		}
		return protocol.ProbeResult{Ready: err == nil}, nil
	default:
		return out, say.Errorf("不支持的条件类型")
	}
}

// Use a successful, persisted check for exactly HEAD, not the most recent
// green run from another revision. This probe never starts another build.
func (d *Daemon) regressionProbe(ctx context.Context, repo string) (protocol.ProbeResult, error) {
	if d.grant.Verification != "regression" || d.journal == nil {
		return protocol.ProbeResult{}, say.Errorf("设备未登记完整回归")
	}
	head, err := rev(ctx, repo, "HEAD")
	if err != nil || !gitID.MatchString(head) {
		return protocol.ProbeResult{}, say.Errorf("无法核对当前提交")
	}
	var id, digest string
	err = d.journal.db.QueryRowContext(ctx, `SELECT command_id,json_extract(result_json,'$.binary_hash')
		FROM inbound_commands WHERE kind=? AND status='done' AND command_id LIKE '%:check'
		AND json_extract(result_json,'$.commit')=? AND json_extract(result_json,'$.status')='passed'
		AND length(json_extract(result_json,'$.binary_hash'))=64 ORDER BY rowid DESC LIMIT 1`, protocol.MethodProjectJob, head).Scan(&id, &digest)
	id = strings.TrimSuffix(id, ":check")
	if err != nil || !jobID.MatchString(id) {
		return protocol.ProbeResult{Detail: say.T("尚未收到 %s 的本机完整回归回执", head[:9])}, nil
	}
	path := filepath.Join(d.jobDir(id), "alex")
	hash, err := release.FileHash(path)
	if err != nil || hash != digest {
		return protocol.ProbeResult{Detail: say.T("回执对应的构建缺失或内容已变化")}, nil
	}
	if current, err := rev(ctx, repo, "HEAD"); err != nil || current != head {
		return protocol.ProbeResult{Detail: say.T("当前提交已变化，等待重新核对")}, nil
	}
	return protocol.ProbeResult{Ready: true, Detail: say.T("本机完整回归通过 · %s", head[:9])}, nil
}

func (d *Daemon) serveProbe(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	var q protocol.ProjectProbe
	rep := protocol.WireMessage{ID: msg.ID}
	if json.Unmarshal(msg.Params, &q) != nil {
		rep.Error = wireError(-32602, say.Errorf("条件无效"))
	} else if result, err := d.projectProbe(ctx, q); err != nil {
		rep.Error = wireError(-32003, err)
	} else {
		rep.Result, _ = json.Marshal(result)
	}
	_ = d.writeWire(ctx, c, rep)
}
