// Package extension defines pure, bounded text expressions. Workers have no
// host bindings, module loader, shell, network, tool handles or approval API.
package extension

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
	"io"
	"os"
	"os/exec"
	"regexp"
	"time"
)

const Method = protocol.MethodExtension

type Spec struct{ Name, Event, Script string }
type Job struct {
	Spec  Spec
	Input string
}
type Reply struct{ Output, Digest string }

func (s Spec) Digest() string { return domain.ComputeHash(s.Name, s.Event, s.Script) }

var ident = regexp.MustCompile("^[a-z][a-z0-9-]{0,47}$")
var errInvalid = say.Errorf("仅支持受限 Starlark 文本表达式和已映射事件")

func (s Spec) parse() (syntax.Expr, error) {
	switch s.Event {
	case "SessionStart", "PreToolUse", "PostToolUse", "Stop", "Plugin":
	default:
		return nil, errInvalid
	}
	if !ident.MatchString(s.Name) || len(s.Script) > 4096 {
		return nil, errInvalid
	}
	tree, e := (&syntax.FileOptions{}).ParseExpr("main.star", s.Script, 0)
	if e != nil {
		return nil, errInvalid
	}
	count := 0
	syntax.Walk(tree, func(n syntax.Node) bool {
		count++
		if count > 256 {
			e = errInvalid
			return false
		}
		switch x := n.(type) {
		case nil, *syntax.ParenExpr, *syntax.CondExpr:
		case *syntax.Ident:
			switch x.Name {
			case "text", "startswith", "endswith", "upper", "lower", "strip":
			default:
				e = errInvalid
			}
		case *syntax.Literal:
			if x.Token != syntax.STRING {
				e = errInvalid
			}
		case *syntax.BinaryExpr:
			switch x.Op {
			case syntax.EQL, syntax.NEQ, syntax.IN, syntax.AND, syntax.OR, syntax.PLUS:
			default:
				e = errInvalid
			}
		case *syntax.CallExpr:
			if _, ok := x.Fn.(*syntax.DotExpr); !ok {
				e = errInvalid
			}
		case *syntax.DotExpr:
			switch x.Name.Name {
			case "startswith", "endswith", "upper", "lower", "strip":
			default:
				e = errInvalid
			}
		default:
			e = errInvalid
		}
		return e == nil
	})
	return tree, e
}
func (s Spec) Valid() bool { _, e := s.parse(); return e == nil }
func Worker(in io.Reader, out io.Writer) error {
	var job Job
	if json.NewDecoder(io.LimitReader(in, 96<<10)).Decode(&job) != nil || len(job.Input) > 8192 {
		return errInvalid
	}
	tree, e := job.Spec.parse()
	if e != nil {
		return errInvalid
	}
	thread := &starlark.Thread{Name: "extension"}
	thread.SetMaxExecutionSteps(2048)
	value, e := starlark.EvalExprOptions(&syntax.FileOptions{}, thread, tree, starlark.StringDict{"text": starlark.String(job.Input)})
	if e != nil {
		return errInvalid
	}
	result, ok := starlark.AsString(value)
	if !ok || len(result) > 8192 {
		return errInvalid
	}
	if job.Spec.Event != "Plugin" && result != "deny" && result != "pass" {
		return errInvalid
	}
	return json.NewEncoder(out).Encode(Reply{result, job.Spec.Digest()})
}
func Run(parent context.Context, job Job) (Reply, error) {
	exe, err := os.Executable()
	if err != nil {
		return Reply{}, err
	}
	return invoke(parent, job, exe, "extension-worker")
}
func invoke(parent context.Context, job Job, exe string, args ...string) (Reply, error) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "alex-worker-")
	if err != nil {
		return Reply{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir}
	raw, _ := json.Marshal(job)
	cmd.Stdin = bytes.NewReader(raw)
	result, err := cmd.Output()
	var reply Reply
	if err != nil || json.Unmarshal(result, &reply) != nil || reply.Digest != job.Spec.Digest() {
		return Reply{}, say.Errorf("扩展运行超时、退出或回执无效")
	}
	return reply, nil
}
