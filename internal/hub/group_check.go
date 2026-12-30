package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	// judgePatience is for one request about a group. The local 8B model needs
	// 1.3 s to look at 300 characters, more if it is busy with something else.
	judgePatience = 15 * time.Second

	// rewritePatience is what a rewriting may take, as long as an answer of a few
	// paragraphs takes to be written.
	rewritePatience = 2 * time.Minute
	maxRewrites     = 2

	// loginPatience is for a device to ask Claude and Codex who is signed in.
	loginPatience = 25 * time.Second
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

// hisLogins has the devices say which of some addresses the owner signs in to an
// executor with. writer is the device that the text came from, if it came from
// one: what is signed in there is what the text may give away, so without its word
// nothing can be said. One that is away has not written anything.
func hisLogins(h *Hub, writer domain.NodeID) func(context.Context, []string) ([]bool, error) {
	return func(ctx context.Context, addresses []string) ([]bool, error) {
		at := h.nodes.connected()
		if len(at) == 0 || writer != "" && !slices.Contains(at, writer) {
			feishu.Log("文字里有邮箱，写它的设备 %s 不在，都当作是本人登录用的", writer)
			return nil, errNodeOffline
		}
		his, errs := make([]bool, len(addresses)), make([]error, len(at))
		said := make([]protocol.HisLoginsResult, len(at))
		var asked sync.WaitGroup
		for i, node := range at {
			asked.Go(func() {
				raw, err := h.nodes.callRPC(ctx, node, protocol.MethodHisLogins, protocol.HisLoginsParams{Addresses: addresses}, loginPatience)
				if err == nil {
					err = json.Unmarshal(raw, &said[i])
				}
				if err == nil && len(said[i].His) != len(addresses) {
					err = errOldDevice
				}
				if errs[i] = err; err != nil {
					feishu.Log("设备 %s 说不出文字里的邮箱是不是本人登录用的，都当作是: %v", node, err)
				}
			})
		}
		asked.Wait()
		if err := errors.Join(errs...); err != nil {
			return nil, err
		}
		for _, one := range said {
			for i, is := range one.His {
				his[i] = his[i] || is
			}
		}
		return his, nil
	}
}

// ownPlaces collects how the owner's devices and Alex itself are called and
// where they are, and who knows what he signs in with. For writer see hisLogins.
func ownPlaces(ctx context.Context, h *Hub, writer domain.NodeID) (decide.Known, error) {
	networks, err := ownNetworks(ctx, h)
	if err != nil {
		return decide.Known{}, err
	}
	known := decide.Known{Scrub: scrub, Networks: networks, Logins: hisLogins(h, writer)}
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
// rewritten and checked again if there is something in it. Once it was looked at,
// a draft holds nothing any more that the owner signs in with, see Draft.Check.
func clearForGroup(ctx context.Context, h *Hub, d decide.Draft, question string, known decide.Known, rewrite func(context.Context, string) (string, error)) (v groupVerdict) {
	ask, err := groupJudge(ctx, h, judgePatience)
	if err != nil {
		v.Draft, v.Err = known.WithoutLogins(ctx, d.Text), err
		return v
	}
	for rewritten := 0; ; {
		look := egressCheck{Sure: map[string]float64{}, Found: []string{}}
		from := time.Now()
		v.Cleared, v.Found, v.Err = d.Check(ctx, known, func(ctx context.Context, asked []decide.Question) (decide.Answer, error) {
			a, err := ask(ctx, asked)
			for kind, one := range a.Also {
				if lowest, ok := look.Sure[kind]; !ok || one.Harmless() < lowest {
					look.Sure[kind] = one.Harmless()
				}
			}
			return a, err
		})
		look.Took, look.Hash, v.Draft = time.Since(from), domain.ComputeHash(d.Text), d.Text
		for _, f := range v.Found {
			look.Found = append(look.Found, f.Kind)
		}
		if v.Err != nil {
			look.Problem = v.Err.Error()
		}
		v.Checks = append(v.Checks, look)
		if v.Err != nil || len(v.Found) == 0 || rewritten == maxRewrites {
			return v
		}
		// A credential has gone far enough already.
		told := d
		told.Text = known.Scrub(d.Text)
		prompt := told.Rewrite(known.WithoutLogins(ctx, question), v.Found)
		before := strings.TrimSpace(d.Text)
		for d.Text = before; d.Text == before; rewritten++ { // the same words would be judged the same
			if rewritten == maxRewrites {
				return v
			}
			text, err := rewrite(ctx, prompt)
			if d.Text = strings.TrimSpace(text); err == nil && d.Text == "" {
				err = say.Errorf("没有回答")
			}
			if err != nil {
				v.Err = err
				return v
			}
			prompt += decide.Unchanged
		}
	}
}
