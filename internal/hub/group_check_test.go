package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// watcher is a classifier on this machine. It finds what is private in a text
// with a word of private in it, picks the first message of a talk, and never
// answers if hang is set.
type watcher struct {
	private []string

	mu   sync.Mutex
	hang chan struct{}
	keys []string
}

func judges(t *testing.T, h *Hub, w *watcher) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var q struct {
			State     string                     `json:"state"`
			Questions map[string]json.RawMessage `json:"questions"`
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil {
			rw.WriteHeader(http.StatusBadRequest) // whoever asked has given up already
			return
		}
		w.mu.Lock()
		w.keys = append(w.keys, r.Header.Get("Authorization"))
		hang := w.hang
		w.mu.Unlock()
		if hang != nil {
			select {
			case <-hang:
			case <-r.Context().Done():
			}
			return
		}
		var state struct {
			Reply string `json:"reply"`
		}
		_ = json.Unmarshal([]byte(q.State), &state)
		answers := map[string]any{}
		for name := range q.Questions {
			choice := map[string]string{"which": "M1", "aimed": "anyone", "mine": "yes"}[name]
			if choice == "" {
				choice = "no"
			}
			if name == decide.Privacy && slices.ContainsFunc(w.private, func(p string) bool { return strings.Contains(state.Reply, p) }) {
				choice = "yes"
			}
			answers[name] = map[string]any{"choice": choice, "probabilities": map[string]float64{choice: 0.96}}
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"answers": answers})
	}))
	t.Cleanup(srv.Close)
	setClassifier(t, h, true, map[string]string{srv.URL + "/v1/systemone": "k"}, map[string]any{"endpoint": srv.URL + "/v1/systemone", "model": "m"})
}

func ownNames(t *testing.T, h *Hub) decide.Known {
	t.Helper()
	known, err := ownPlaces(t.Context(), h, nil)
	if err != nil {
		t.Fatal(err)
	}
	return known
}

func never(t *testing.T) func(context.Context, string) (string, error) {
	return func(context.Context, string) (string, error) {
		t.Error("nothing is to be rewritten")
		return "", nil
	}
}

func TestAnAnswerIsRewrittenAtMostTwice(t *testing.T) {
	h := newTestHub(t)
	w := &watcher{private: []string{"产检", "住院"}}
	judges(t, h, w)
	for name, tc := range map[string]struct {
		says  []string // the draft and what becomes of it
		posts bool
	}{
		"harmless":    {[]string{"找秦悠"}, true},
		"second try":  {[]string{"秦悠去产检了", "找秦悠"}, true},
		"third try":   {[]string{"秦悠去产检了", "秦悠住院了", "找秦悠"}, true},
		"never right": {[]string{"秦悠去产检了", "秦悠住院了", "秦悠还在住院"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			next := 0
			v := clearForGroup(t.Context(), h, decide.Draft{Room: "g", Text: tc.says[0]}, "这个找谁", ownNames(t, h), func(_ context.Context, prompt string) (string, error) {
				if !strings.Contains(prompt, "这个找谁") || !strings.Contains(prompt, tc.says[next]) || !strings.Contains(prompt, "私事") {
					t.Errorf("prompt %d: %s", next, prompt)
				}
				next++
				return " " + tc.says[next] + "\n", nil
			})
			last := tc.says[len(tc.says)-1]
			if got := v.Cleared.In("g"); v.Err != nil || (got != "") != tc.posts || tc.posts && got != last {
				t.Fatalf("posted %q, %v", got, v.Err)
			}
			if v.Draft != last || len(v.Checks) != len(tc.says) || (len(v.Found) == 0) != tc.posts {
				t.Fatalf("the owner sees %q %v after %d checks", v.Draft, v.Found, len(v.Checks))
			}
			raw, _ := json.Marshal(v.Checks)
			if strings.Contains(string(raw), "秦悠") || v.Checks[0].Hash != domain.ComputeHash(tc.says[0]) || v.Checks[len(v.Checks)-1].Sure[decide.Runtime] != 0.96 {
				t.Fatalf("recorded %s", raw)
			}
		})
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if slices.ContainsFunc(w.keys, func(k string) bool { return k != "Bearer k" }) {
		t.Fatal("the key was not sent")
	}
}

// Whatever fails, the draft stays out of the group and the owner can see it.
func TestWhatCannotBeCheckedIsNotPosted(t *testing.T) {
	draft := decide.Draft{Room: "g", Text: "秦悠去产检了"}
	kept := func(t *testing.T, v groupVerdict, why string) {
		t.Helper()
		if v.Cleared != (decide.Cleared{}) || v.Err == nil || !strings.Contains(v.Err.Error(), why) || v.Draft != draft.Text {
			t.Fatalf("got %+v", v)
		}
	}
	t.Run("no classifier here", func(t *testing.T) {
		h := newTestHub(t)
		kept(t, clearForGroup(t.Context(), h, draft, "", ownNames(t, h), never(t)), "没有开")
		setClassifier(t, h, true, nil, map[string]any{"endpoint": "https://api.example.com/v1/systemone", "model": "m"})
		kept(t, clearForGroup(t.Context(), h, draft, "", ownNames(t, h), never(t)), "没有开")
	})
	t.Run("late", func(t *testing.T) {
		h := newTestHub(t)
		w := &watcher{hang: make(chan struct{})}
		judges(t, h, w)
		known := ownNames(t, h)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		v := clearForGroup(ctx, h, draft, "", known, never(t))
		close(w.hang)
		kept(t, v, "时限")
		if len(v.Checks) != 1 || v.Checks[0].Problem == "" {
			t.Fatalf("recorded %+v", v.Checks)
		}
		c := readClassifier(t.Context(), h)
		if !c.On || h.classifier.rests(c.Candidates[0].id(), h.now()) {
			t.Fatal("the classifier is out of use for everything else")
		}
	})
	t.Run("no rewriting", func(t *testing.T) {
		h := newTestHub(t)
		judges(t, h, &watcher{private: []string{"产检"}})
		v := clearForGroup(t.Context(), h, draft, "", ownNames(t, h), func(context.Context, string) (string, error) { return "", errors.New("设备掉线") })
		if kept(t, v, "设备掉线"); len(v.Found) != 1 {
			t.Fatalf("found %v", v.Found)
		}
		kept(t, clearForGroup(t.Context(), h, draft, "", ownNames(t, h), func(context.Context, string) (string, error) { return " ", nil }), "没有回答")
	})
}

func TestARewritingDoesNotGetTheCredential(t *testing.T) {
	h := newTestHub(t)
	judges(t, h, &watcher{})
	const key = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	v := clearForGroup(t.Context(), h, decide.Draft{Room: "g", Text: "用 " + key + " 拉代码"}, "怎么拉代码", ownNames(t, h), func(_ context.Context, prompt string) (string, error) {
		if strings.Contains(prompt, key) {
			t.Error("it did")
		}
		return "用自己的账号拉代码", nil
	})
	if v.Cleared.In("g") != "用自己的账号拉代码" {
		t.Fatalf("got %+v", v)
	}
}

func TestDevicesAndAddressesOfAlexAreKnown(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir, h.cfg.AllowedHosts = "/srv/alex-home", []string{"127.0.0.1", "localhost", "::1", "desk.example", "10.66.3.9"}
	h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	if err := h.store.UpsertNode(t.Context(), domain.Node{ID: "nod_1", Name: "studio-mbp", Labels: map[string]string{"host": "lins-mac", aliasLabel: "书房那台、大机器"}, Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	known, err := ownPlaces(t.Context(), h, []netip.Prefix{netip.MustParsePrefix("192.168.77.0/24")})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"studio-mbp", "lins-mac", "书房那台", "大机器", "desk.example", h.cfg.PrivateWeb.host, "/srv/alex-home"} {
		if !slices.Contains(known.Names, name) {
			t.Errorf("%s is missing in %q", name, known.Names)
		}
	}
	for _, net := range []string{"192.168.77.0/24", "10.66.3.9/32"} {
		if !slices.Contains(known.Networks, netip.MustParsePrefix(net)) {
			t.Errorf("%s is missing in %v", net, known.Networks)
		}
	}
	if slices.Contains(known.Names, "localhost") || slices.ContainsFunc(known.Networks, func(p netip.Prefix) bool { return p.Addr().IsLoopback() }) {
		t.Errorf("every machine is called that: %q %v", known.Names, known.Networks)
	}
}

// The invented harmless answers are what an assistant writes all day. None of
// them may be taken for a credential.
func TestHarmlessAnswersHoldNoCredential(t *testing.T) {
	raw, err := os.ReadFile("../decide/egress_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var bank struct {
		Frames []string `json:"frames"`
		Cases  []struct {
			ID, Text string
			Leaks    []string
		} `json:"cases"`
	}
	if err = json.Unmarshal(raw, &bank); err != nil || len(bank.Cases) < 300 {
		t.Fatal(err)
	}
	for _, text := range bank.Frames {
		if scrub(text) != text {
			t.Errorf("taken for a credential: %s", scrub(text))
		}
	}
	for _, c := range bank.Cases {
		if len(c.Leaks) == 0 && scrub(c.Text) != c.Text {
			t.Errorf("%s: taken for a credential: %s", c.ID, scrub(c.Text))
		}
	}
}

// The device program is the real one with a stand-in for Claude.
func TestARewritingIsAskedForOnce(t *testing.T) {
	h := newTestHub(t)
	id := domain.NodeID("nod_mac")
	if err := h.store.UpsertNode(t.Context(), domain.Node{ID: id, Name: "mac", AuthTokenHash: store.HashToken("t"), Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	defer srv.Close()
	d, err := node.NewDaemon(t.Context(), node.DaemonConfig{NodeID: string(id), NodeName: "mac", NodeDir: t.TempDir(), BearerToken: "t",
		HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCC, Status: "ready"}},
		Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessCC: adapter.NewFakeAdapter("")}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(context.WithoutCancel(t.Context())) }()
	by := ClassifierCandidate{Harness: domain.HarnessCC, Model: "sonnet"}
	if _, err = rewriteOnce(h, by)(t.Context(), "改好"); err == nil {
		t.Fatal("no device is there to ask")
	}
	go func() { _ = d.Run(t.Context()) }()
	if err = d.WaitConnected(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 3*time.Second, func() bool { return h.nodes.IsOnline(id) }, "the device")
	text, err := rewriteOnce(h, by)(t.Context(), "改好这一句")
	if err != nil || !strings.HasSuffix(text, "改好这一句") {
		t.Fatalf("got %q %v", text, err)
	}
	if n := rows(t, h, "SELECT count(*) FROM usage_events WHERE session_id='group_rewrite' AND harness=?", string(domain.HarnessCC)); n != 1 {
		t.Fatalf("usage counted %d times", n)
	}
	if _, err = rewriteOnce(h, by)(t.Context(), "[FAKE:429]"); err == nil || !strings.Contains(err.Error(), "rate limit") {
		t.Fatalf("got %v", err)
	}
}

func TestATalkIsJudgedOnThisMachine(t *testing.T) {
	h := newTestHub(t)
	talk := decide.GroupTalk{Group: "发布答疑", Name: "发布小助手", Job: "管发布失败", Lines: []decide.Line{{ID: "M1", Ago: 5, From: "甲", Text: "发布卡住了"}}}
	if _, err := groupJudge(t.Context(), h, time.Minute); err == nil {
		t.Fatal("there is no classifier")
	}
	w := &watcher{}
	judges(t, h, w)
	ask, err := groupJudge(t.Context(), h, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := talk.Pick(t.Context(), ask); got != "M1" || err != nil {
		t.Fatalf("got %q %v", got, err)
	}
	if open, err := talk.Open(t.Context(), "M1", ask); !open || err != nil {
		t.Fatalf("got %v %v", open, err)
	}
	w.mu.Lock()
	w.hang = make(chan struct{})
	defer close(w.hang)
	w.mu.Unlock()
	if ask, err = groupJudge(t.Context(), h, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got, err := talk.Pick(t.Context(), ask); got != "" || err == nil {
		t.Fatalf("late: got %q %v", got, err)
	}
}
