package hub

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

// ErrNoCapable is returned when no online Node satisfies the task's hard constraints
// (such as isolation=L1, required ready harness, or labels).
var ErrNoCapable = errors.New("[NO_CAPABLE]")

// unfit is ErrNoCapable with what is missing, in words for the owner. Programs
// go by the code in front of them.
type unfit struct {
	why   string
	among func(may spots, home domain.NodeID) string // the same demands with these devices to choose from
}

func (u unfit) Error() string { return ErrNoCapable.Error() + " " + u.why }
func (u unfit) Unwrap() error { return ErrNoCapable }

// SelectionRequest defines hard filtering rules for choosing an execution Node.
type SelectionRequest struct {
	PreferredNode domain.NodeID
	Harness       domain.HarnessKind
	Labels        map[string]string
	Isolation     string        // "" (any) | "L0" | "L1" (Fail-Closed: never falls back to L0)
	Among         spots         // the devices it may be, if not every one
	Home          domain.NodeID // the one to name if it could do it and is only away
}

// EffectiveNodeIsolation returns a node's effective isolation level ("L0" or "L1").
func EffectiveNodeIsolation(n domain.Node) string {
	if strings.EqualFold(strings.TrimSpace(n.Isolation), domain.IsolationL1) {
		return domain.IsolationL1
	}
	if n.Isolation == "" && n.Labels != nil && strings.EqualFold(strings.TrimSpace(n.Labels["isolation"]), domain.IsolationL1) {
		return domain.IsolationL1
	}
	return domain.IsolationL0
}

// IsHarnessReady reports whether node n can be given work for harness h. One that
// is only "degraded" can: it did not list its models in time, and runs all the same.
func IsHarnessReady(n domain.Node, h domain.HarnessKind) bool {
	for _, nh := range n.Harnesses {
		if nh.Harness != h {
			continue
		}
		if nh.Status != "" && nh.Status != "ready" && nh.Status != domain.HealthDegraded {
			return false
		}
		if nh.Health != nil {
			switch nh.Health.State {
			case domain.HealthNeedsAuth, domain.HealthUnavailable:
				return false
			}
		}
		return true
	}
	return false
}

// unlisted tells whether an executor did not list its models there. Whoever did
// goes before it: it may be slow, or not start at all.
func unlisted(n domain.Node, h domain.HarnessKind) bool {
	return slices.ContainsFunc(n.Harnesses, func(x domain.NodeHarness) bool { return x.Harness == h && x.Status == domain.HealthDegraded })
}

// chooseDefaultHarness picks for someone who named none. One that did not list
// its models comes last.
func chooseDefaultHarness(harnesses []domain.NodeHarness) domain.HarnessKind {
	order := []domain.HarnessKind{domain.HarnessCodex, domain.HarnessCC, domain.HarnessAgy, domain.HarnessFake}
	for _, nh := range harnesses {
		order = append(order, nh.Harness)
	}
	for _, listed := range []bool{true, false} {
		for _, want := range order {
			if IsHarnessReady(domain.Node{Harnesses: harnesses}, want) &&
				(!listed || !unlisted(domain.Node{Harnesses: harnesses}, want)) {
				return want
			}
		}
	}
	return ""
}

// Prefer the smaller fraction in use. A one-slot device with one active
// turn must not win over a device with two active turns and room for more.
// A negative load means keep the conversation on its current executor.
// One that waits to be upgraded or restarted comes last.
// Of devices that are equally free, the one that has waited longest for work is next.
func compareNodeLoad(a, b domain.Node) int {
	if a.ActiveSlots >= 0 && b.ActiveSlots >= 0 {
		if a.GivesWay != b.GivesWay {
			if a.GivesWay {
				return 1
			}
			return -1
		}
		if order := cmp.Compare(pressure(a), pressure(b)); order != 0 {
			return order
		}
	}
	return cmp.Or(cmp.Compare(a.ActiveSlots, b.ActiveSlots), a.LastGiven.Compare(b.LastGiven))
}

// pressure is how much of a device is in use: of its turns or of its processors,
// whichever is more. Turns say little about builds and tests that run in them.
// What processors do when nothing runs is no reason to prefer another device.
func pressure(n domain.Node) float64 {
	return max(float64(n.ActiveSlots)/float64(cmp.Or(n.SlotCap, turnsPerDevice)), math.Floor(n.Load*5)/5)
}

// SelectNodeForTask chooses an online Node matching all hard constraints.
// Isolation L1 is strictly Fail-Closed: if no online L1 node qualifies, ErrNoCapable is returned
// and L0 nodes are never selected as fallback.
func SelectNodeForTask(nodes []domain.Node, isOnline func(domain.NodeID) bool, req SelectionRequest) (domain.Node, error) {
	wantIso := strings.TrimSpace(req.Isolation)
	if wantIso == "" && req.Labels != nil {
		wantIso = strings.TrimSpace(req.Labels["isolation"])
	}
	wantIso = strings.ToUpper(wantIso)
	if wantIso != "" && wantIso != domain.IsolationL0 && wantIso != domain.IsolationL1 {
		return domain.Node{}, fmt.Errorf("%w unknown isolation %q", ErrNoCapable, wantIso)
	}
	req.Isolation = wantIso

	var candidates []domain.Node
	for _, n := range nodes {
		if isOnline != nil && !isOnline(n.ID) || !req.Among.has(n.ID) {
			continue
		}
		if req.PreferredNode != "" && n.ID != req.PreferredNode && domain.NodeID(n.Name) != req.PreferredNode {
			continue
		}
		if wantIso != "" && EffectiveNodeIsolation(n) != wantIso {
			continue
		}
		if req.Harness != "" && !IsHarnessReady(n, req.Harness) {
			continue
		}
		if !labelsMatch(n.Labels, req.Labels) {
			continue
		}
		candidates = append(candidates, n)
	}

	if len(candidates) == 0 {
		return domain.Node{}, missing(nodes, isOnline, req, req.Harness)
	}

	sort.Slice(candidates, func(i, j int) bool {
		if a, b := unlisted(candidates[i], req.Harness), unlisted(candidates[j], req.Harness); a != b {
			return b
		}
		if order := compareNodeLoad(candidates[i], candidates[j]); order != 0 {
			return order < 0
		}
		return candidates[i].Name < candidates[j].Name
	})
	return candidates[0], nil
}

// missing is what to answer when none fits.
func missing(nodes []domain.Node, isOnline func(domain.NodeID) bool, req SelectionRequest, runs ...domain.HarnessKind) unfit {
	return unfit{whatIsMissing(nodes, isOnline, req, runs...), func(may spots, home domain.NodeID) string {
		all := req
		all.PreferredNode, all.Among, all.Home = "", may, home
		return whatIsMissing(nodes, isOnline, all, runs...)
	}}
}

// whatIsMissing says why no device can do it. It drops the devices that fall
// short of one demand after the other, and names the demand that leaves none. To
// be there comes last: it says so only of devices that could do it otherwise.
func whatIsMissing(nodes []domain.Node, isOnline func(domain.NodeID) bool, req SelectionRequest, runs ...domain.HarnessKind) string {
	left := nodes
	keep := func(fits func(domain.Node) bool) bool {
		var next []domain.Node
		for _, n := range left {
			if fits(n) {
				next = append(next, n)
			}
		}
		if len(next) == 0 {
			return false
		}
		left = next
		return true
	}
	names := func() string {
		var out []string
		for _, n := range left {
			out = append(out, n.Name)
		}
		return strings.Join(out, say.T("、"))
	}
	if len(nodes) == 0 {
		return say.T("还没有设备。先接入一台，再发一次")
	}
	if req.PreferredNode != "" && !keep(func(n domain.Node) bool {
		return n.ID == req.PreferredNode || domain.NodeID(n.Name) == req.PreferredNode
	}) {
		return say.T("没有叫「%s」的设备。检查一下名字，再发一次", req.PreferredNode)
	}
	if !keep(func(n domain.Node) bool { return req.Among.has(n.ID) }) { // a tier may be for some devices only
		return say.T("这个档位没有让 %s 用。到模型页改一下，或者换一台设备再发一次", names())
	}
	someAreThere := slices.ContainsFunc(left, func(n domain.Node) bool { return isOnline == nil || isOnline(n.ID) })
	narrowed := len(left) < len(nodes)
	var tags []string
	for k, v := range req.Labels {
		if k != "isolation" {
			tags = append(tags, k+"="+v)
		}
	}
	slices.Sort(tags)
	label := strings.Join(tags, say.T("、"))
	switch {
	case keep(func(n domain.Node) bool { return labelsMatch(n.Labels, req.Labels) }):
	case narrowed && label != "":
		return say.T("%s 没有带「%s」标签。到设备页给它加上，或者换个条件再发一次", names(), label)
	case label != "":
		return say.T("没有带「%s」标签的设备。到设备页给设备加上这个标签，或者换个条件再发一次", label)
	}
	if req.Isolation != "" && !keep(func(n domain.Node) bool { return EffectiveNodeIsolation(n) == req.Isolation }) {
		return say.T("没有隔离等级是 %s 的设备。换个条件再发一次", req.Isolation)
	}
	runs = slices.DeleteFunc(slices.Clone(runs), func(r domain.HarnessKind) bool { return r == "" })
	able := len(runs) == 0 || keep(func(n domain.Node) bool {
		return slices.ContainsFunc(runs, func(r domain.HarnessKind) bool { return IsHarnessReady(n, r) })
	})
	if able && isOnline != nil && !keep(func(n domain.Node) bool { return isOnline(n.ID) }) {
		if keep(func(n domain.Node) bool { return n.ID == req.Home }) {
			narrowed = true
		}
		switch {
		case label != "":
			return say.T("带「%s」标签的 %s 不在线。等它连上后再发一次", label, names())
		case someAreThere:
			return say.T("%s 不在线，别的在线设备也做不了。等它连上后再发一次", names())
		case !narrowed && len(left) > 1:
			return say.T("设备都不在线。打开一台，等它连上后再发一次")
		}
		return say.T("%s 不在线。等它连上后再发一次", names())
	}
	var signIn, broken, missing, seen []string
	idle := false
	for _, r := range runs {
		name := feishu.FriendlyHarnessName(string(r))
		if slices.Contains(seen, name) {
			continue
		}
		seen = append(seen, name)
		there := false
		for _, n := range left {
			k := slices.IndexFunc(n.Harnesses, func(h domain.NodeHarness) bool { return h.Harness == r })
			if k < 0 {
				continue
			}
			there = true
			switch at := say.T("%s 上的 %s", n.Name, name); {
			case IsHarnessReady(n, r): // the tier keeps it for another device
				idle = true
			case strings.Contains(n.Harnesses[k].Status, "auth"):
				signIn = append(signIn, at)
			default:
				broken = append(broken, at)
			}
		}
		if !there {
			missing = append(missing, name)
		}
	}
	program := strings.Join(missing, say.T("、"))
	switch {
	case len(signIn) > 0:
		return say.T("%s 还没有登录。登录后再发一次", strings.Join(signIn, say.T("、")))
	case len(broken) > 0:
		return say.T("%s 现在用不了。到设备页看看，弄好后再发一次", strings.Join(broken, say.T("、")))
	case idle:
		return say.T("这个档位的执行器都用不上。到模型页改一下，或者换一个再发一次")
	case !narrowed && label == "" && len(left) > 1:
		return say.T("设备都没有装 %s。装好后再发一次，或者换一个执行器", program)
	}
	return say.T("%s 上没有装 %s。装好后再发一次，或者换一个执行器", names(), program)
}
