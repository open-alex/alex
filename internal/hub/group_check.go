package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	// judgePatience is for one request about a group. The local 8B model needs
	// 1.3 s to look at 300 characters, more if it is busy with something else.
	judgePatience = 15 * time.Second

	// rewritePatience is what a rewriting may take. The device gives up after
	// askOnceLimit, 30 s, until AskOnceParams can ask for more.
	rewritePatience = 2 * time.Minute
	maxRewrites     = 2
)

// groupJudge asks the classifier on this machine about what is said in groups.
// It goes to no other candidate: colleagues' words stay here, and nobody
// reading along in a group should cost the subscription. patience is for one
// request, for which judgePatience is a good choice. A classifier that is late has
// failed at this one question and stays in use for everything else, so this
// does without choose and its resting.
func groupJudge(ctx context.Context, h *Hub, patience time.Duration) (decide.AskAll, error) {
	c := readClassifier(ctx, h)
	for _, one := range c.Candidates {
		if !c.On || one.Endpoint == "" || one.Reach != "here" {
			continue
		}
		e := decide.Endpoint{URL: one.Endpoint, Model: one.Model}
		if one.HasKey {
			key, _, err := h.vault.GetSecret(ctx, keyName(one.Endpoint))
			if err != nil {
				return nil, say.Errorf("key 读不出来，请重新填")
			}
			e.Key = key
		}
		return func(ctx context.Context, asked []decide.Question) (decide.Answer, error) {
			ctx, cancel := context.WithTimeout(ctx, patience)
			defer cancel()
			return e.AskAll(ctx, asked)
		}, nil
	}
	return nil, say.Errorf("本机的分类器没有开，群里的话没法检查")
}

// ownPlaces collects how the owner's devices and Alex itself are called and
// where they are. networks are those the owner registered.
func ownPlaces(ctx context.Context, h *Hub, networks []netip.Prefix) (decide.Known, error) {
	known := decide.Known{Scrub: scrub, Networks: networks}
	host := func(name string) {
		name = strings.TrimSpace(name)
		if ip, err := netip.ParseAddr(name); err == nil {
			if ip = ip.Unmap(); !ip.IsLoopback() && !ip.IsUnspecified() {
				known.Networks = append(known.Networks, netip.PrefixFrom(ip, ip.BitLen()))
			}
		} else if name != "" && !strings.EqualFold(name, "localhost") {
			known.Names = append(known.Names, name)
		}
	}
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return decide.Known{}, err
	}
	for _, n := range nodes {
		known.Names = append(append(known.Names, n.Name, string(n.ID)), aliases(n)...)
		host(n.Labels["host"])
	}
	if u, err := url.Parse(h.getPublicHubURL()); err == nil {
		host(u.Hostname())
	}
	if h.cfg.PrivateWeb != nil {
		host((&url.URL{Host: h.cfg.PrivateWeb.host}).Hostname())
	}
	for _, one := range h.cfg.AllowedHosts {
		host(one)
	}
	for _, ip := range LocalInterfaceIPs() {
		host(ip.String())
	}
	if home, err := os.UserHomeDir(); err == nil {
		known.Names = append(known.Names, home)
	}
	known.Names = append(known.Names, h.cfg.HomeDir)
	return known, nil
}

// egressCheck is one look at a draft, without a word of it.
type egressCheck struct {
	Hash    string             `json:"hash"`
	Sure    map[string]float64 `json:"sure"` // by kind, how surely the worst piece is free of it
	Found   []string           `json:"found"`
	Problem string             `json:"problem,omitempty"` // why it did not come to an end
	Took    time.Duration      `json:"took"`
}

// groupVerdict is what became of a draft. If Cleared is the zero value, the
// group gets decide.NotSure. Draft, Found and Err are for the owner then and
// must not get into the group.
type groupVerdict struct {
	Cleared decide.Cleared
	Draft   string // as it was looked at last
	Found   []decide.Finding
	Err     error // why nobody looked at all of it, or why it was not rewritten
	Checks  []egressCheck
}

// clearForGroup checks an answer to a question from a group, and has it
// rewritten and checked again if there is something in it.
func clearForGroup(ctx context.Context, h *Hub, d decide.Draft, question string, known decide.Known, rewrite func(context.Context, string) (string, error)) (v groupVerdict) {
	v.Draft = d.Text
	ask, err := groupJudge(ctx, h, judgePatience)
	if err != nil {
		v.Err = err
		return v
	}
	for again := 0; ; again++ {
		look := egressCheck{Hash: domain.ComputeHash(d.Text), Sure: map[string]float64{}, Found: []string{}}
		from := time.Now()
		v.Draft = d.Text
		v.Cleared, v.Found, v.Err = d.Check(ctx, known, func(ctx context.Context, asked []decide.Question) (decide.Answer, error) {
			a, err := ask(ctx, asked)
			for kind, one := range a.Also {
				if lowest, ok := look.Sure[kind]; !ok || one.Harmless() < lowest {
					look.Sure[kind] = one.Harmless()
				}
			}
			return a, err
		})
		look.Took = time.Since(from)
		for _, f := range v.Found {
			look.Found = append(look.Found, f.Kind)
		}
		if v.Err != nil {
			look.Problem = v.Err.Error()
		}
		v.Checks = append(v.Checks, look)
		if v.Err != nil || len(v.Found) == 0 || again == maxRewrites {
			return v
		}
		// A credential has gone far enough already.
		told := d
		told.Text = known.Scrub(d.Text)
		text, err := rewrite(ctx, told.Rewrite(question, v.Found))
		if err == nil && strings.TrimSpace(text) == "" {
			err = say.Errorf("没有回答")
		}
		if err != nil {
			v.Err = err
			return v
		}
		d.Text = strings.TrimSpace(text)
	}
}

// rewriteOnce has an executor answer once, without tools and in an empty folder.
func rewriteOnce(h *Hub, by ClassifierCandidate) func(context.Context, string) (string, error) {
	return func(ctx context.Context, prompt string) (string, error) {
		node, err := nodeForQuestion(ctx, h, by)
		if err != nil {
			return "", err
		}
		raw, err := h.nodes.callRPC(ctx, node, protocol.MethodAskOnce, protocol.AskOnceParams{Harness: by.Harness, Model: by.Model, Effort: by.Effort, Prompt: prompt}, rewritePatience)
		if err != nil {
			var said *protocol.WireError
			if errors.As(err, &said) {
				err = errors.New(said.Message)
			}
			return "", err
		}
		var got protocol.AskOnceResult
		if err = json.Unmarshal(raw, &got); err != nil {
			return "", err
		}
		_ = h.store.RecordUsage(ctx, domain.UsageEvent{SessionID: "group_rewrite", NodeID: node, Harness: by.Harness, Model: cmp.Or(got.Model, by.Model),
			InputTokens: got.Input, CachedInputTokens: got.Cached, OutputTokens: got.Output})
		return got.Text, nil
	}
}
