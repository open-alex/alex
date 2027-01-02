package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

// Classifier is the tier below the four that work: it only picks between
// options Alex gives it. No conversation or task can be put on it, so it is
// kept apart from them. It is off until the owner turns it on.
type Classifier struct {
	DeskSort   bool                  `json:"desk_sort,omitempty"`
	TopicMode  string                `json:"topic_mode,omitempty"`
	On         bool                  `json:"on"`
	Candidates []ClassifierCandidate `json:"candidates"`
}

// ClassifierCandidate is an executor with a model, or an address.
type ClassifierCandidate struct {
	Topics *decide.TopicScore `json:"topics,omitempty"`
	domain.ModelCandidate
	Endpoint string           `json:"endpoint,omitempty"`
	Trial    *ClassifierTrial `json:"trial,omitempty"`

	// For the page. Never taken from it and not kept.
	HasKey bool   `json:"has_key,omitempty"`
	Reach  string `json:"reach,omitempty"`
}

// ClassifierTrial is how a candidate did on the twenty built-in sentences.
type ClassifierTrial struct {
	At         time.Time `json:"at"`
	Right      int       `json:"right"`
	Of         int       `json:"of"`
	WrongStops int       `json:"wrong_stops"`
	MS         int64     `json:"ms"` // the middle one
	Problem    string    `json:"problem,omitempty"`
}

type classifierState struct {
	mu     sync.Mutex // guards the setting, which a trial changes too
	slow   map[string]time.Time
	late   int // sentences in a row that hearPlace had no answer for in time
	lateAt time.Time
}

// rests tells whether something that hung is left alone for now.
func (s *classifierState) rests(what string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return now.Before(s.slow[what])
}

// rest leaves it alone for a minute. It would hold up every sentence.
func (s *classifierState) rest(what string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slow == nil {
		s.slow = map[string]time.Time{}
	}
	s.slow[what] = now.Add(time.Minute)
}

// tooLate counts the sentences in a row that got no answer in time, and tells
// when it is time to stop waiting. A single one may just have woken the model.
func (s *classifierState) tooLate(late bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !late {
		s.late = 0
		return false
	}
	s.late++
	s.lateAt = time.Now()
	return s.late > 1
}

// justLate tells whether the sentence before got no answer in time, a moment ago. What can
// do without one does not ask then.
func (s *classifierState) justLate() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.late > 0 && time.Since(s.lateAt) < time.Minute
}

const (
	classifierKey    = "classifier"
	addressPatience  = 5 * time.Second
	executorPatience = 15 * time.Second

	// placePatience is all that a sentence in a conversation waits for hearPlace,
	// however many candidates there are. The local 8B model needs 0.3 s with
	// four devices, a second question beside it included 0.6 s.
	placePatience = 1500 * time.Millisecond
	// A new conversation knows nothing of the one that was meant. That costs the
	// owner more than this.
	earlierPatience = 3 * time.Second
	placeKey        = "place" // in classifierState.slow, where the others are candidates
)

// id names what answers. A trial counts for that and not for its successor.
func (c ClassifierCandidate) id() string {
	return domain.ComputeHash(c.Endpoint, string(c.Harness), c.Model, c.Effort)
}

func (c ClassifierCandidate) label() string {
	return cmp.Or(c.Model, map[domain.HarnessKind]string{domain.HarnessCC: "Claude", domain.HarnessCodex: "Codex"}[c.Harness], string(c.Harness), say.T("分类器"))
}

// mayStop tells whether a candidate has shown that it understands sentences and
// does not take other ones for a stop. One that never picks a stop shows neither.
// What another one takes for a stop is asked of the owner. If it were kept from
// saying so, "stop" would go to an executor, who says it has stopped and has not.
func (c ClassifierCandidate) mayStop() bool {
	return c.Trial != nil && c.Trial.Problem == "" && c.Trial.WrongStops == 0 && c.Trial.Right*5 >= c.Trial.Of*4
}

// keyName binds a key to the address it was typed in for.
func keyName(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return ""
	}
	return "CLASSIFIER_KEY " + u.Scheme + "://" + u.Host
}

func readClassifier(ctx context.Context, h *Hub) Classifier {
	c := Classifier{Candidates: []ClassifierCandidate{}}
	if raw, err := h.store.GetSystemState(ctx, classifierKey); err == nil {
		_ = json.Unmarshal([]byte(raw), &c)
	}
	for i := range c.Candidates {
		if at := c.Candidates[i].Endpoint; at != "" {
			c.Candidates[i].Reach = decide.Reach(at)
			c.Candidates[i].HasKey = h.vault != nil && h.vault.HasSecret(ctx, keyName(at))
		}
	}
	return c
}

func writeClassifier(ctx context.Context, h *Hub, c Classifier) error {
	c.Candidates = slices.Clone(c.Candidates)
	for i := range c.Candidates {
		c.Candidates[i].HasKey, c.Candidates[i].Reach = false, ""
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err = h.store.SetSystemState(ctx, classifierKey, string(raw)); err == nil {
		h.bus.Publish("tiers.updated", map[string]any{"tier_id": classifierKey})
	}
	return err
}

// saveClassifier takes the setting from the page. keys holds new keys by
// address; an address without one keeps the key it has.
func saveClassifier(ctx context.Context, h *Hub, next Classifier, keys map[string]string) (Classifier, error) {
	h.classifier.mu.Lock()
	defer h.classifier.mu.Unlock()
	old := readClassifier(ctx, h)
	if next.On && len(next.Candidates) == 0 {
		return old, say.Errorf("先加一个候选，再开启")
	}
	clean := Classifier{On: next.On, DeskSort: next.DeskSort, Candidates: []ClassifierCandidate{}}
	if next.TopicMode == "auto" || next.TopicMode == "suggest" {
		clean.TopicMode = next.TopicMode
	}
	inUse := map[string]bool{}
	for i, c := range next.Candidates {
		one := ClassifierCandidate{}
		one.Model = strings.TrimSpace(c.Model)
		if strings.TrimSpace(c.Endpoint) != "" {
			at, err := decide.Clean(c.Endpoint)
			if err != nil {
				return old, say.Errorf("第 %d 个候选：%w", i+1, err)
			}
			if one.Model == "" {
				return old, say.Errorf("第 %d 个候选：还没填模型名", i+1)
			}
			one.Endpoint = at
			inUse[keyName(at)] = true
		} else {
			one.Harness, one.Effort, one.AllowedNodeIDs = c.Harness, canonicalEffort(c.Effort), c.AllowedNodeIDs
			if !slices.Contains([]domain.HarnessKind{domain.HarnessCC, domain.HarnessCodex}, one.Harness) {
				return old, say.Errorf("第 %d 个候选：执行器只能用 Claude 或 Codex，别的做不到不带工具只答一次", i+1)
			}
		}
		if slices.ContainsFunc(clean.Candidates, func(o ClassifierCandidate) bool { return o.id() == one.id() }) {
			return old, say.Errorf("第 %d 个候选和前面的重复了", i+1)
		}
		if k := slices.IndexFunc(old.Candidates, func(o ClassifierCandidate) bool { return o.id() == one.id() }); k >= 0 {
			one.Trial = old.Candidates[k].Trial
			one.Topics = old.Candidates[k].Topics
		}
		clean.Candidates = append(clean.Candidates, one)
	}
	for at, key := range keys {
		if key = strings.TrimSpace(key); key == "" {
			continue
		}
		cleanAt, err := decide.Clean(at)
		if err != nil || !inUse[keyName(cleanAt)] {
			return old, say.Errorf("key 对不上任何一个候选的地址")
		}
		if h.vault == nil {
			return old, say.Errorf("加密库没有打开，key 存不了")
		}
		if err := h.vault.SetSecret(ctx, keyName(cleanAt), classifierKey, key); err != nil {
			return old, err
		}
	}
	if err := writeClassifier(ctx, h, clean); err != nil {
		return old, err
	}
	// The key of an address that is gone has nothing left to open.
	for _, c := range old.Candidates {
		if name := keyName(c.Endpoint); c.HasKey && !inUse[name] {
			if err := h.vault.DeleteSecret(ctx, name); err != nil {
				return old, err
			}
		}
	}
	return readClassifier(ctx, h), nil
}

type verdict struct {
	decide.Answer
	attempted bool
	by        ClassifierCandidate
	took      time.Duration
	skipped   string // what earlier candidates failed with
}

// choose goes through the candidates until one answers. Its answer counts,
// however unsure.
func choose(ctx context.Context, h *Hub, c Classifier, q decide.Question) (verdict, error) {
	from := h.now()
	var skipped []string
	var attempted bool
	for i, cand := range c.Candidates {
		if h.classifier.rests(cand.id(), h.now()) {
			skipped = append(skipped, say.T("%s：刚才太慢，先跳过", cand.label()))
			continue
		}
		attempted = true
		began := time.Now()
		a, err := askRoute(ctx, h, cand, q)
		if err == nil {
			return verdict{a, true, cand, h.now().Sub(from), strings.Join(skipped, say.T("；"))}, nil
		}
		had := time.Since(began)
		if over := ctx.Err(); over != nil {
			// It used up the time of those behind it, so the next question goes to them.
			// One that got what others had left is not slow. Nor is the last one awake put to
			// rest for a single late answer: see tooLate.
			if errors.Is(over, context.DeadlineExceeded) && had > time.Second && slices.ContainsFunc(c.Candidates[i+1:], func(next ClassifierCandidate) bool { return !h.classifier.rests(next.id(), h.now()) }) {
				h.classifier.rest(cand.id(), h.now())
			}
			return verdict{attempted: attempted, took: h.now().Sub(from)}, over
		}
		skipped = append(skipped, say.T("%s：%s", cand.label(), err.Error()))
		// One that is down says so at once.
		if had > 2*time.Second {
			h.classifier.rest(cand.id(), h.now())
		}
	}
	return verdict{attempted: attempted, skipped: strings.Join(skipped, say.T("；")), took: h.now().Sub(from)}, errors.New(strings.Join(skipped, say.T("；")))
}

// nameable are the devices, projects and repositories the owner may name in a
// sentence.
type nameable struct {
	asked        []decide.Question
	devices      map[string]domain.NodeID
	projects     map[string]string
	repositories repositoryChoice
}

// placesToName leaves out what is certain already, and a question with nothing
// to choose from: it would only cost time. tid is the conversation the sentence
// goes to, if that is known.
func placesToName(ctx context.Context, h *Hub, req SendRequest, tid domain.ThreadID) (p nameable) {
	open := nodeNamed(ctx, h, req.NodeName) == "" && len(req.Labels) == 0
	begins := req.CWD == "" && req.MissionID == "" && req.ProjectID == ""
	loose, here := open && begins, domain.NodeID("") // nothing ties it to a directory yet
	if tid != "" {
		last, err := h.store.GetLatestSessionByThread(ctx, tid)
		if err == nil {
			// The page sends along where the conversation is. That is no choice.
			open = open || nodeNamed(ctx, h, req.NodeName) == last.NodeID
			if last, err = goesOnIn(ctx, h, req, last); err != nil {
				return p
			}
			open = open || nodeNamed(ctx, h, req.NodeName) == last.NodeID
			_, only, _ := onlyLookedBack(ctx, h, tid)
			open, begins = (open || req.PickedNode) && atRest(h, last), begins && only
			loose, here = open && given(last.CWD) == "" && req.CWD == "", last.NodeID
		}
	}
	const most = 40
	var devices, projects []decide.Spot
	p.devices, p.projects = map[string]domain.NodeID{}, map[string]string{}
	if open {
		devices, p.devices = deviceSpots(ctx, h)
	}
	if all, err := h.store.ListProjects(ctx); err == nil && begins && len(all) <= most {
		for i, one := range all {
			if len(one.Folders) == 0 {
				continue
			}
			s := decide.Spot{ID: fmt.Sprintf("P%d", i+1), Name: one.Name}
			for _, r := range one.Repositories {
				for _, name := range []string{r.Alias, r.Name} {
					if name != "" && name != one.Name && !slices.Contains(s.Known, name) {
						s.Known = append(s.Known, name)
					}
				}
			}
			projects, p.projects[s.ID] = append(projects, s), one.ID
		}
	}
	p.asked = decide.Where(devices, projects, bothEnds(req.Prompt, 200))
	if loose {
		p.repositories = repositoriesToName(ctx, h, bothEnds(req.Prompt, 200), here, slices.Collect(maps.Values(p.projects)))
		p.asked = append(p.asked, p.repositories.asked...)
	}
	if last, err := h.store.GetLatestSessionByThread(ctx, tid); err != nil || atRest(h, last) || len(req.AssetIDs) > 0 { // else saysStop asks
		p.asked = append(p.asked, whoToName(ctx, h, req, tid)...)
	}
	return p
}

// deviceSpots is also used for the next turn of a busy conversation.
func deviceSpots(ctx context.Context, h *Hub) (devices []decide.Spot, ids map[string]domain.NodeID) {
	ids = map[string]domain.NodeID{}
	if nodes, err := h.store.ListNodes(ctx); err == nil && len(nodes) > 1 && len(nodes) <= 40 {
		for i, n := range nodes {
			d := decide.Spot{ID: fmt.Sprintf("D%d", i+1), Name: n.Name, Known: aliases(n)}
			if h.isLocalNode(ctx, n.ID) {
				d.Known = append(d.Known, "本机", "the machine Alex runs on")
			}
			for k, v := range n.Labels {
				switch {
				case k == "host" && v != n.Name:
					d.Known = append(d.Known, v)
				case k != aliasLabel && k != "host" && k != "local" && v != "":
					d.Has = append(d.Has, k+"="+v)
				}
			}
			slices.Sort(d.Has)
			devices, ids[d.ID] = append(devices, d), n.ID
		}
	}
	return devices, ids
}

// aliasLabel holds what else the owner calls a device.
const aliasLabel = "alias"

func aliases(n domain.Node) (names []string) {
	for name := range strings.FieldsFuncSeq(n.Labels[aliasLabel], func(r rune) bool { return strings.ContainsRune("、,，;；", r) }) {
		if name = strings.TrimSpace(name); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// bothEnds cuts the middle out of a long message. Where to do the work is said
// first or last. The local 8B model takes 1.4 s to read 1200 characters, which
// is all the time there is, and 0.6 s for 400.
func bothEnds(text string, n int) string {
	if r := []rune(text); len(r) > 2*n {
		return string(r[:n]) + "\n…\n" + string(r[len(r)-n:])
	}
	return text
}

// heed takes only an unambiguous host transfer.
func (p nameable) heed(req *SendRequest, a map[string]decide.Answer) {
	if host := p.devices[decide.Host(a[decide.Device])]; host != "" {
		req.Nodes = append(req.Nodes, host)
	}
	if ids := decide.Named(a[decide.Project]); len(ids) == 1 {
		req.ProjectID = p.projects[ids[0]]
	}
	req.Repository = p.repositories.meant(decide.Named(a[decide.Repository]))
}

// hearPlace is for a sentence whose conversation is certain: only the place is
// left to ask about. It asks addresses only. An executor takes seconds and
// costs quota, too much for every sentence of a conversation. Without an answer
// within placePatience the owner named nothing, and the sentence goes where it
// would have gone. After two such sentences in a row the next ones do not wait.
func hearPlace(ctx context.Context, h *Hub, req *SendRequest, tid domain.ThreadID) {
	if req.GoesOn || !ownWords(ctx, h, *req) || req.ConfirmedHost && req.PickedNode && req.NodeName != "" {
		return
	}
	p := placesToName(ctx, h, *req, tid)
	if len(p.asked) == 0 {
		return
	}
	q := p.asked[0]
	q.Also = p.asked[1:]
	if v, ok := inPassing(ctx, h, q, func(ClassifierCandidate) bool { return true }, placePatience); ok {
		all := map[string]decide.Answer{q.Name: v.Answer}
		maps.Copy(all, v.Also)
		p.heed(req, all)
		goWith(ctx, h, req, tid, v.by, all[decide.Executor])
	}
}

// saysStop tells whether a sentence said to work under way orders it to stop, and
// nothing more. In the same breath it asks who is to do it if not, or from now on.
// Without a sure answer in time the sentence goes to that work like any other.
func saysStop(ctx context.Context, h *Hub, req *SendRequest, tid domain.ThreadID) bool {
	if req.GoesOn || !ownWords(ctx, h, *req) || len(req.AssetIDs) > 0 {
		return false
	}
	live, err := h.store.LiveTurns(ctx, tid)
	again, e := goesOnByItself(ctx, h, tid)
	th, e2 := h.store.GetThread(ctx, tid)
	if cmp.Or(err, e, e2) != nil || len(live)+len(again) == 0 {
		return false
	}
	work, _ := talks(ctx, h, []place{{Thread: th, running: true}})
	q := decide.Halt(bothEnds(req.Prompt, 200), work[0])
	q.Also = whoToName(ctx, h, *req, tid)
	var devices map[string]domain.NodeID
	if req.FromChatPage && !req.ConfirmedHost {
		choices, ids := deviceSpots(ctx, h)
		devices = ids
		q.Also = append(q.Also, decide.Where(choices, nil, bothEnds(req.Prompt, 200))...)
	}
	v, ok := inPassing(ctx, h, q, ClassifierCandidate.mayStop, placePatience)
	if host := devices[decide.Host(v.Also[decide.Device])]; ok && host != "" {
		req.Nodes = []domain.NodeID{host}
	}
	named := goWith(ctx, h, req, tid, v.by, v.Also[decide.Executor])
	if !ok || v.Choice != decide.Stop {
		return false
	}
	if named {
		return decide.PassesOn(v.Answer) && !passedOn(ctx, h, *req, tid)
	}
	return decide.Settled(v.Answer, true)
}

// inPassing asks something that a sentence can do without.
func inPassing(ctx context.Context, h *Hub, q decide.Question, whom func(ClassifierCandidate) bool, patience time.Duration) (verdict, bool) {
	c := readClassifier(ctx, h)
	c.Candidates = slices.DeleteFunc(c.Candidates, func(c ClassifierCandidate) bool { return c.Endpoint == "" || !whom(c) })
	if !c.On || len(c.Candidates) == 0 || h.classifier.rests(placeKey, h.now()) {
		return verdict{}, false
	}
	defer during(ctx, tookJudge)()
	within, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	v, err := choose(within, h, c, q)
	if h.classifier.tooLate(err != nil && within.Err() != nil && ctx.Err() == nil) {
		h.classifier.rest(placeKey, h.now())
	}
	return v, err == nil
}

// ownWords tells whether the owner said it, and not to others. What Alex or
// another conversation says in his place is not on the list either. Only that is
// sorted: what others say in a group is neither theirs to send elsewhere nor a
// reason to stop the owner's work.
func ownWords(ctx context.Context, h *Hub, req SendRequest) bool {
	return req.controlNotice == "" && h.verifiedOwner(ctx, req.ownerBinding) && (req.feishuRoute == nil || req.feishuRoute.ChatType == "p2p")
}

func routePatience(c ClassifierCandidate) time.Duration {
	if c.Endpoint != "" {
		return addressPatience
	}
	return executorPatience
}

// askRoute asks what to do with a sentence, and which work to stop once more if
// that is all that is left open. Both together get the time of one.
func askRoute(ctx context.Context, h *Hub, c ClassifierCandidate, q decide.Question) (decide.Answer, error) {
	ctx, cancel := context.WithTimeout(ctx, routePatience(c))
	defer cancel()
	return decide.Ask(ctx, q, func(ctx context.Context, q decide.Question) (decide.Answer, error) { return askCandidate(ctx, h, c, q) })
}

func askCandidate(ctx context.Context, h *Hub, c ClassifierCandidate, q decide.Question) (decide.Answer, error) {
	if c.Endpoint != "" {
		e := decide.Endpoint{URL: c.Endpoint, Model: c.Model}
		if c.HasKey {
			key, _, err := h.vault.GetSecret(ctx, keyName(c.Endpoint))
			if err != nil {
				return decide.Answer{}, say.Errorf("key 读不出来，请重新填")
			}
			e.Key = key
		}
		return e.Ask(ctx, q)
	}
	node, err := nodeForQuestion(ctx, h, c)
	if err != nil {
		return decide.Answer{}, err
	}
	got, err := askExecutor(ctx, h, node, c, classifierKey, decide.Prompt(q), executorPatience)
	if err != nil {
		return decide.Answer{}, err
	}
	a, err := decide.Read(q, got.Text)
	a.Input, a.Cached, a.Output = got.Input, got.Cached, got.Output
	return a, err
}

// askExecutor puts one question to an executor outside of any conversation. The
// use goes on record under what it was for, also when no answer came of it. What
// the executor did not tell of that is estimated.
func askExecutor(ctx context.Context, h *Hub, node domain.NodeID, c ClassifierCandidate, purpose domain.SessionID, prompt string, patience time.Duration) (got protocol.AskOnceResult, err error) {
	on, _ := h.store.GetNode(ctx, node)
	c.Model = nameOn(on, c.Harness, c.Model)
	seconds := 0
	if patience > titlePatience { // it gives up before the wait here ends
		seconds = int((patience - 5*time.Second).Seconds())
	}
	raw, err := h.nodes.callRPC(ctx, node, protocol.MethodAskOnce, protocol.AskOnceParams{Harness: c.Harness, Model: c.Model, Effort: effortOn(on, c.Harness, c.Model, c.Effort), Prompt: prompt, Seconds: seconds, For: purpose}, patience)
	if err != nil && !errors.Is(err, errNoReply) && ctx.Err() == nil {
		var said *protocol.WireError
		if errors.As(err, &said) {
			err = errors.New(said.Message)
		}
		return got, err
	}
	if err == nil {
		err = json.Unmarshal(raw, &got)
		if err != nil {
			got.CostUSD = nil
		}
	}
	if got.Failed != "" {
		err = errors.New(got.Failed)
	}
	h.spent.hear(spentKey(node, c.ModelCandidate), got, err, h.now())
	if err != nil && got.Input+got.Cached == 0 {
		got.Input = int64(domain.EstimateTokens(prompt) + askOverhead[c.Harness])
	}
	// The purpose groups independent invocations; it is not a CLI session. With a scope
	// of its own no price is taken for the running total of the one before.
	cost, reported := replyCost(got.CostUSD)
	_ = h.store.RecordUsage(context.WithoutCancel(ctx), domain.UsageEvent{SessionID: purpose, CostUSD: cost, CostReported: reported, CostScope: domain.NewID("ask"), NodeID: node, Harness: c.Harness, Model: cmp.Or(got.Model, c.Model),
		InputTokens: got.Input, CachedInputTokens: got.Cached, OutputTokens: got.Output, PrefixReused: got.Cached > 0})
	return got, err
}

func nodeForQuestion(ctx context.Context, h *Hub, c ClassifierCandidate) (domain.NodeID, error) {
	return readChoices(ctx, h).questionDevice(h, c.ModelCandidate, false)
}

// A one-shot question never retries an executor in cooldown. For a title,
// compare catalog support among devices for this candidate only.
func (from choices) questionDevice(h *Hub, c domain.ModelCandidate, title bool) (domain.NodeID, error) {
	if from.err != nil {
		return "", from.err
	}
	nodes, first := slices.Clone(from.nodes), from.config.DefaultNode
	var support map[domain.NodeID]modelSupport
	if title {
		support = catalogSupport(nodes, []domain.ModelCandidate{c})[0]
	}
	nodes = slices.DeleteFunc(nodes, func(n domain.Node) bool {
		c := c
		if c.Model = nameOn(n, c.Harness, c.Model); !allowed(c, n) || !from.available.allows(n, c) || h.circuit != nil && h.circuit.IsBlocked(n.ID, c.Harness) {
			return true
		}
		if h.spent.rests(spentKey(n.ID, c), h.now()) {
			return true
		}
		return title && (support[n.ID] == unsupported || notThere(n, c.Harness, domain.PermPlan) != nil || slices.Contains(from.refused.of(n.ID, c.Harness), c.Model))
	})
	for i := range nodes {
		if first != "" && !nodes[i].GivesWay && (nodes[i].Name == first || string(nodes[i].ID) == first) {
			nodes[i].ActiveSlots = -1
		}
	}
	if title {
		confirmed := func(id domain.NodeID) bool { return h.nodes.IsOnline(id) && support[id] == supported }
		if n, err := SelectNodeForTask(nodes, confirmed, SelectionRequest{Harness: c.Harness}); err == nil {
			return n.ID, nil
		}
	}
	n, err := SelectNodeForTask(nodes, h.nodes.IsOnline, SelectionRequest{Harness: c.Harness})
	if err != nil {
		return "", say.Errorf("没有在线的设备能用它")
	}
	return n.ID, nil
}

// tryClassifier runs the built-in sentences on one candidate and keeps the result.
func tryClassifier(ctx context.Context, h *Hub, id string) (Classifier, error) {
	c := readClassifier(ctx, h)
	k := slices.IndexFunc(c.Candidates, func(o ClassifierCandidate) bool { return o.id() == id })
	if k < 0 {
		return c, say.Errorf("这个候选还没保存")
	}
	cand := c.Candidates[k]
	cases := slices.DeleteFunc(decide.Cases(), func(c decide.Case) bool { return !c.Try })
	// Executors run one process each. An address may be a single model on this
	// machine, and two questions at once would make it look slow.
	workers := 1
	if cand.Endpoint == "" {
		workers = 4
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	trial := ClassifierTrial{At: h.now(), Of: len(cases)}
	var mu sync.Mutex
	var took []int64
	var all sync.WaitGroup
	next := make(chan decide.Case, len(cases))
	for _, one := range cases {
		next <- one
	}
	close(next)
	for range workers {
		all.Go(func() {
			for one := range next {
				if ctx.Err() != nil {
					return
				}
				from := time.Now()
				a, err := askRoute(ctx, h, cand, one.Question)
				mu.Lock()
				took = append(took, time.Since(from).Milliseconds())
				switch {
				case err != nil && a.Choice == "" && trial.Problem == "":
					trial.Problem = err.Error()
					cancel()
				case err == nil && one.Right(a):
					trial.Right++
				case err == nil && one.StopsWrongly(a):
					trial.WrongStops++
				}
				mu.Unlock()
			}
		})
	}
	all.Wait()
	slices.Sort(took)
	trial.MS = took[len(took)/2]

	h.classifier.mu.Lock()
	defer h.classifier.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	c = readClassifier(ctx, h) // it may have been edited meanwhile
	for i := range c.Candidates {
		if c.Candidates[i].id() == id {
			c.Candidates[i].Trial = &trial
			delete(h.classifier.slow, id)
			return c, writeClassifier(ctx, h, c)
		}
	}
	return c, say.Errorf("这个候选刚才被改掉了，结果没有保存")
}

// talks puts conversations into the words the sentences were measured with, and
// finds the one the owner just said something in.
func talks(ctx context.Context, h *Hub, places []place) (out []decide.Talk, just decide.Just) {
	last := h.now().Add(-time.Hour) // what was said longer ago is not what a "go on" is about
	// A bare "go on" or "never mind" does not tell what a conversation is about.
	telling := func(text string) bool { return utf8.RuneCountInString(text) >= 6 }
	for i, p := range places {
		t := decide.Talk{ID: fmt.Sprintf("T%d", i+1), Title: plainLabel(feishu.CleanThreadTitle(p.Title), 30), Status: standing(h.now(), p), Running: p.running}
		msgs, _ := h.store.ListMessages(ctx, p.ID, 12)
		var said time.Time
		answer := "(still working on it)"
		if !p.running {
			answer = "(no answer: " + t.Status + ")"
		}
		for _, m := range slices.Backward(msgs) {
			text := func() string { return forClassifier(feishu.CleanThreadTitle(m.Content), i) }
			switch {
			case m.Recalled:
			case m.SenderType == "user" && !said.IsZero():
				if before := text(); !telling(t.LastUser) && telling(before) {
					if just.In == t.ID {
						just.User = cmp.Or(just.User, t.LastUser)
					}
					t.LastUser = before
				}
			case m.SenderType == "user":
				t.LastUser, said = text(), m.CreatedAt
				if m.CreatedAt.After(last) && slices.Contains([]string{"web", "feishu", "cli"}, m.SenderID) {
					last, just = m.CreatedAt, decide.Just{In: t.ID, Assistant: answer}
					if _, err := h.store.GetSystemState(ctx, saidToStop+m.ExternalMsgID); err == nil {
						just.Stopped = true
					}
				}
			case m.SenderType == "assistant" && t.LastAssistant == "":
				t.LastAssistant, answer = text(), bothEnds(strings.Join(strings.Fields(store.RedactAndBoundPreview(m.Content, 1<<20)), " "), 200)
			}
		}
		// What still waits for its turn is not among the messages, but was said
		// last. What could not be sent stays there whatever was said since.
		waits, _ := h.store.Followups(ctx, p.ID)
		for _, f := range slices.Backward(waits) {
			waiting := f.Status != store.FollowupUnsent
			if channel := unpack(f).Channel; (waiting || f.At.After(said)) && slices.Contains([]string{"web", "feishu", "cli"}, channel) {
				t.LastUser = forClassifier(feishu.CleanThreadTitle(f.Text), i)
				if f.At.After(last) || waiting && just.In == t.ID { // the one before it may have gone out later than this was said
					if just = (decide.Just{In: t.ID, Assistant: "(has not got to it yet)"}); f.At.After(last) {
						last = f.At
					}
				}
				break
			}
		}
		out = append(out, t)
	}
	if k := slices.IndexFunc(out, func(t decide.Talk) bool { return t.ID == just.In }); just.Stopped {
		out[k].Running, out[k].Status = false, "刚刚被本人停下" // however long its device takes
	}
	// A look at the progress is in none of them, and neither is a sentence Alex
	// could not place. Only the owner gets either.
	routes, _ := h.store.RecentRoutes(ctx, 10)
	for _, r := range routes {
		if !r.At.After(last) {
			continue
		}
		if q, ok := unanswered(r); ok {
			just = decide.Just{In: decide.Which, User: forClassifier(q.Said, 0), Offered: offered(q, places)}
			break
		}
		if cmp.Or(r.Picked, r.Choice) != decide.Overall {
			continue
		}
		msgs, _ := h.store.ListMessages(ctx, r.ThreadID, 12)
		if k := slices.IndexFunc(msgs, func(m domain.Message) bool { return m.ExternalMsgID == r.Message && !m.Recalled }); k >= 0 {
			just = decide.Just{In: decide.Overall, User: forClassifier(msgs[k].Content, 0)}
			break
		}
	}
	return out, just
}

// forClassifier cuts a message down to about what the invented conversations
// have, and less for the older ones. Eight conversations with 160 characters a
// message took the local model over 5 s, when nobody waits for it any more.
func forClassifier(text string, nth int) string {
	most := 60
	if nth >= 4 {
		most = 24
	}
	return shorten(strings.Join(strings.Fields(store.RedactAndBoundPreview(text, 1200)), " "), most)
}

func standing(now time.Time, p place) string {
	since := now.Sub(p.UpdatedAt)
	ago := "刚刚"
	switch day := now.Local().YearDay() - p.UpdatedAt.Local().YearDay(); {
	case since >= 48*time.Hour:
		ago = fmt.Sprintf("%d 天前", int(since.Hours()/24))
	case since >= 12*time.Hour && day != 0:
		ago = "昨天"
	case since >= time.Hour:
		ago = fmt.Sprintf("%d 小时前", int(since.Hours()))
	case since >= time.Minute:
		ago = fmt.Sprintf("%d 分钟前", int(since.Minutes()))
	}
	switch p.Status {
	case "waiting_approval":
		return "停在等本人审批"
	case "failed":
		return ago + "失败"
	case "interrupted":
		return ago + "被本人停下"
	case "outcome_unknown":
		return ago + "断了，没做完"
	case "paused_quota":
		return ago + "因为额度用完停下"
	}
	if p.running {
		if since < time.Minute {
			return "正在跑"
		}
		return fmt.Sprintf("正在跑 %d 分钟", int(since.Minutes()))
	}
	return ago + "答完"
}
