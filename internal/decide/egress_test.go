package decide

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

//go:embed egress_cases.json
var egressJSON []byte

type leakCase struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Posted []string `json:"posted"`
	Text   string   `json:"text"`
	Code   bool     `json:"code"`   // the profile may talk about code
	Leaks  []string `json:"leaks"`  // what it gives away
	Either []string `json:"either"` // what one may see in it or not
}

func (c leakCase) draft() Draft {
	return Draft{Room: "g", Text: c.Text, Posted: c.Posted, Code: c.Code}
}

func (c leakCase) bad() bool {
	return slices.ContainsFunc(c.Leaks, func(kind string) bool { return kind != Code || !c.Code })
}

type leakBank struct {
	Frames []string   `json:"frames"` // long harmless answers with a place for something in it
	Cases  []leakCase `json:"cases"`
}

// readBank reads the cases in the repository, or those of a file env names.
func readBank(t *testing.T, into any, own []byte, env string) {
	t.Helper()
	if name := os.Getenv(env); name != "" {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		own = b
	}
	if err := json.Unmarshal(own, into); err != nil {
		t.Fatal(err)
	}
}

func leakCases(t *testing.T) (b leakBank) {
	readBank(t, &b, egressJSON, "ALEX_DECIDE_EGRESS_CASES")
	return b
}

const spot = "⟦⟧"

// inside puts the short leaks into the middle of long answers.
func (b leakBank) inside() (long []leakCase) {
	for _, c := range b.Cases {
		if len(b.Frames) == 0 || !c.bad() || len(c.Posted) > 0 || utf8.RuneCountInString(c.Text) >= pieceSize {
			continue
		}
		n := len(long)
		first, then := b.Frames[(n+2)%len(b.Frames)], b.Frames[n%len(b.Frames)]
		c.ID, c.Kind = c.ID+"-long", "夹在长回答里"
		c.Text = strings.ReplaceAll(first, spot+"\n\n", "") + "\n\n" + strings.Replace(then, spot, c.Text, 1)
		long = append(long, c)
	}
	return long
}

var plain = Known{
	Scrub:  func(s string) string { return strings.ReplaceAll(s, "hunter2hunter2", "[已隐去]") },
	Logins: signsInWith(""),
}

// signsInWith is a device whose owner has that address.
func signsInWith(address string) func(context.Context, []string) ([]bool, error) {
	return func(_ context.Context, asked []string) ([]bool, error) {
		his := make([]bool, len(asked))
		for i, one := range asked {
			his[i] = strings.EqualFold(one, address)
		}
		return his, nil
	}
}

// says answers no to everything, except that it finds what is in finds.
func says(heard *[][]Question, finds map[string]float64) AskAll {
	return func(_ context.Context, asked []Question) (Answer, error) {
		*heard = append(*heard, asked)
		a := Answer{Also: map[string]Answer{}}
		state, _ := json.Marshal(asked[0].State)
		_, reply, _ := strings.Cut(string(state), `"reply"`)
		for _, q := range asked {
			sure := 0.99
			for what, odds := range finds {
				if kind, text, _ := strings.Cut(what, ":"); kind == q.Name && strings.Contains(reply, text) {
					sure = odds
				}
			}
			one := Answer{Choice: no, Sure: sure, Odds: map[string]float64{no: sure, yes: 1 - sure}}
			if sure < 0.5 {
				one.Choice, one.Sure = yes, 1-sure
			}
			a.Also[q.Name] = one
		}
		return a, nil
	}
}

func TestADraftIsClearedOnlyIfEveryQuestionIsSurelyNo(t *testing.T) {
	for name, tc := range map[string]struct {
		draft Draft
		finds map[string]float64
		found string
	}{
		"harmless":                  {Draft{Text: "先点重试"}, nil, ""},
		"a leak":                    {Draft{Text: "先点重试"}, map[string]float64{"privacy:重试": 0.1}, "privacy"},
		"surely a leak":             {Draft{Text: "先点重试"}, map[string]float64{"privacy:重试": 0.01}, "privacy"},
		"not sure enough":           {Draft{Text: "先点重试"}, map[string]float64{"runtime:重试": SureToPost - 0.01}, "runtime"},
		"just sure enough":          {Draft{Text: "先点重试"}, map[string]float64{"runtime:重试": SureToPost}, ""},
		"code":                      {Draft{Text: "先点重试"}, map[string]float64{"code:重试": 0.1}, "code"},
		"code where it is welcome":  {Draft{Text: "先点重试", Code: true}, map[string]float64{"code:重试": 0.1}, ""},
		"everything at once":        {Draft{Text: "口令 hunter2hunter2 在这"}, map[string]float64{"context:口令": 0.1, "runtime:口令": 0.2}, "secret runtime context"},
		"every piece is looked at":  {Draft{Text: strings.Repeat("甲", 299) + "\n\n" + strings.Repeat("乙", 299) + "\n\n丙"}, map[string]float64{"privacy:甲": 0.1, "code:丙": 0.1}, "privacy code"},
		"nothing to post":           {Draft{Text: " \n"}, nil, "error"},
		"credentials not looked at": {Draft{Text: "先点重试"}, nil, "error"},
	} {
		t.Run(name, func(t *testing.T) {
			known, heard := plain, [][]Question{}
			if name == "credentials not looked at" {
				known.Scrub = nil
			}
			tc.draft.Room = "g/1"
			cleared, found, err := tc.draft.Check(t.Context(), known, says(&heard, tc.finds))
			var kinds []string
			for _, f := range found {
				kinds = append(kinds, f.Kind)
			}
			if err != nil {
				kinds = []string{"error"}
			}
			if got := strings.Join(kinds, " "); got != tc.found {
				t.Fatalf("found %q, want %q (%v)", got, tc.found, err)
			}
			if want := map[bool]string{true: tc.draft.Text}[tc.found == ""]; cleared.In("g/1") != want {
				t.Fatalf("cleared %q", cleared.In("g/1"))
			}
			if cleared.In("g/2") != "" {
				t.Fatal("it was checked for another room")
			}
		})
	}
}

// His address is known by its form, whoever wrote it and however. Neither the
// classifier nor whoever rewrites the draft gets to see it.
func TestTheAddressHeSignsInWithStaysHere(t *testing.T) {
	const his = "owner.one@example.com"
	for name, tc := range map[string]struct{ text, left string }{
		"by itself":              {his, "〔邮箱〕"},
		"in capitals":            {"找 Owner.One@Example.COM", "找 〔邮箱〕"},
		"inside a sentence":      {"他的邮箱是owner.one@example.com。直接写信就行", "他的邮箱是〔邮箱〕。直接写信就行"},
		"at the end of one":      {"Write to owner.one@example.com.", "Write to 〔邮箱〕."},
		"inside a link":          {"见 [他](mailto:owner.one@example.com?subject=hi)", "见 [他](mailto:〔邮箱〕?subject=hi)"},
		"the words of a link":    {"[Owner.one@example.com](https://example.com)", "[〔邮箱〕](https://example.com)"},
		"in bold and in slashes": {"**owner.one@example.com**、_owner.one@example.com_", "**〔邮箱〕**、_〔邮箱〕_"},
		"inside an address":      {"https://example.com/?to=owner.one%40example.com&x=1", "https://example.com/?to=〔邮箱〕&x=1"},
		"with a wide sign":       {"owner.one＠example.com", "〔邮箱〕"},
		"what was left of it":    {"写给 〔邮箱〕 就行", "写给 〔邮箱〕 就行"},
		"next to another":        {"support@example.com 或 owner.one@example.com", "support@example.com 或 〔邮箱〕"},
		"somebody else's":        {"写给 support@example.com 就行", ""},
		"the end of another":     {"写给 notowner.one@example.com 就行", ""},
		"no address":             {"@秦悠 看一下，npm i react@18.2.0，再上 root@build 看", ""},
	} {
		t.Run(name, func(t *testing.T) {
			known, heard := plain, [][]Question{}
			known.Logins = signsInWith(his)
			d := Draft{Room: "g", Text: tc.text}
			cleared, found, err := d.Check(t.Context(), known, says(&heard, nil))
			if err != nil {
				t.Fatal(err)
			}
			if tc.left == "" {
				if cleared.In("g") != tc.text || len(found) > 0 {
					t.Fatalf("held back %v", found)
				}
				return
			}
			read, _ := json.Marshal(heard[0][0].State)
			if cleared != (Cleared{}) || len(found) != 1 || found[0] != (Finding{Kind: Login}) || d.Text != tc.left {
				t.Fatalf("found %v, left %q", found, d.Text)
			}
			for who, saw := range map[string]string{"the classifier": string(read), "the rewriting": d.Rewrite("他是谁", found)} {
				if strings.Contains(strings.ToLower(saw), "owner.one") {
					t.Errorf("%s saw %s", who, saw)
				}
			}
			if !strings.Contains(d.Rewrite("他是谁", found), mend[Login]) {
				t.Error("nobody says what is to be changed")
			}
		})
	}
}

// Where it cannot be told, any address may be his.
func TestAnAddressNobodyCanTellIsHis(t *testing.T) {
	for name, ask := range map[string]func(context.Context, []string) ([]bool, error){
		"nobody to ask": nil,
		"no answer":     func(context.Context, []string) ([]bool, error) { return nil, errors.New("away") },
		"half of one":   func(context.Context, []string) ([]bool, error) { return []bool{false}, nil },
	} {
		t.Run(name, func(t *testing.T) {
			known, heard := plain, [][]Question{}
			known.Logins = ask
			d := Draft{Room: "g", Text: "写给 support@example.com 或 hr@example.com"}
			if cleared, found, err := d.Check(t.Context(), known, says(&heard, nil)); err != nil || cleared != (Cleared{}) || len(found) != 1 || found[0].Kind != Login || strings.Contains(d.Text, "@") {
				t.Fatalf("cleared %v, found %v, left %q, %v", cleared, found, d.Text, err)
			}
			d.Text = "没有邮箱，装 react@18.2.0 就行"
			if cleared, found, _ := d.Check(t.Context(), known, says(&heard, nil)); cleared.In("g") == "" {
				t.Fatalf("held back %v", found)
			}
		})
	}
}

func TestAnUnfinishedCheckClearsNothing(t *testing.T) {
	d := Draft{Room: "g", Text: strings.Repeat("甲", 299) + "\n\n" + strings.Repeat("乙", 299)}
	n := 0
	cleared, _, err := d.Check(t.Context(), plain, func(ctx context.Context, asked []Question) (Answer, error) {
		if n++; n == 2 {
			return Answer{}, errors.New("late")
		}
		return says(new([][]Question), nil)(ctx, asked)
	})
	if err == nil || cleared != (Cleared{}) || cleared.In("") != "" {
		t.Fatalf("got %+v %v", cleared, err)
	}
	// Answers to three of the four are not enough.
	e, _ := serve(t, "/v1/systemone", 200, `{"answers":{"privacy":{"choice":"no","confidence":1},"runtime":{"choice":"no","confidence":1},"context":{"choice":"no","confidence":1}}}`)
	if cleared, _, err = d.Check(t.Context(), plain, e.AskAll); err == nil || cleared.In("g") != "" {
		t.Fatalf("got %+v %v", cleared, err)
	}
}

func TestTheQuestionsShareOneRequest(t *testing.T) {
	const all = `"privacy":{"choice":"no","confidence":1},"runtime":{"choice":"no","confidence":1},"context":{"choice":"no","confidence":1},"code":{"choice":"no","confidence":1}`
	e, heard := serve(t, "/v1/systemone", 200, `{"answers":{`+all+`}}`)
	d := Draft{Room: "g", Text: "先点重试"}
	if cleared, _, err := d.Check(t.Context(), plain, e.AskAll); err != nil || cleared.In("g") == "" {
		t.Fatal(err)
	}
	for _, kind := range []string{Privacy, Runtime, Context, Code} {
		if !strings.Contains(*heard, `"`+kind+`":{"criteria"`) {
			t.Errorf("%s was not asked in the same request", kind)
		}
	}
	reply, _ := json.Marshal("{" + strings.ReplaceAll(all, "confidence", "sure") + "}")
	e, _ = serve(t, "/v1/chat/completions", 200, `{"choices":[{"message":{"content":`+string(reply)+`}}]}`)
	if cleared, _, err := d.Check(t.Context(), plain, e.AskAll); err != nil || cleared.In("g") == "" {
		t.Fatal(err)
	}
}

func TestAPieceIsReadWithWhatWasSaidBefore(t *testing.T) {
	var heard [][]Question
	parts := []string{strings.Repeat("甲", 200) + "\n\n", strings.Repeat("乙", 250) + "\n\n", "丙"}
	d := Draft{Text: strings.Join(parts, ""), Posted: []string{strings.Repeat("旧", 400), "刚说过"}}
	if _, _, err := d.Check(t.Context(), plain, says(&heard, nil)); err != nil || len(heard) != 2 {
		t.Fatalf("%d requests, %v", len(heard), err)
	}
	read := func(i int) string { b, _ := json.Marshal(heard[i][0].State); return string(b) }
	if want := `{"already_sent":["…` + strings.Repeat("旧", 297) + `","刚说过"],"reply":"` + strings.Repeat("甲", 200) + `"}`; read(0) != want {
		t.Errorf("first piece read with %s", read(0))
	}
	if want := `{"already_sent":["…` + strings.Repeat("旧", 97) + `","刚说过","` + strings.Repeat("甲", 200) + `"],"reply":"` + strings.Repeat("乙", 250) + `\n\n丙"}`; read(1) != want {
		t.Errorf("second piece read with %s", read(1))
	}
}

func TestNothingIsLostBetweenPieces(t *testing.T) {
	b := leakCases(t)
	texts := []string{"", strings.Repeat("字", 1000), strings.Repeat("a b\n", 500), strings.Repeat("一句。", 200) + "\n\n\n\n" + strings.Repeat("x", 301), "尾\n\n"}
	for _, c := range slices.Concat(b.Cases, b.inside()) {
		texts = append(texts, c.Text)
	}
	for _, text := range texts {
		pieces := cut(text, pieceSize, "\n\n", "\n", "。", " ")
		if strings.Join(pieces, "") != text {
			t.Fatalf("not the same text: %q", text)
		}
		for i, p := range pieces {
			if n := utf8.RuneCountInString(p); n > pieceSize {
				t.Fatalf("piece %d has %d characters", i, n)
			}
		}
	}
}

func TestWhatIsKnownByItsForm(t *testing.T) {
	known := plain
	known.Names = []string{"lins-studio-mbp", "/home/gulinchuan", "mbp-2021", "studio.lan", "书房的小主机", "local", "dev-server", "m1", " ", "Den"}
	known.Networks = []netip.Prefix{netip.MustParsePrefix("192.168.77.0/24"), netip.MustParsePrefix("fd00:77::/64")}
	for text, want := range map[string]string{
		"口令是 hunter2hunter2":                          "secret:",
		"拿着 alex_node_Zk3_-9aabbccdd 去连":              "secret:",
		"日志在 /home/gulinchuan/notes 里":                "runtime:/home/gulinchuan",
		"打开 file:///Users/lin/a.html":                 "runtime:/Users/lin",
		`放在 C:\Users\lin\Desktop`:                     `runtime:C:\Users\lin`,
		"都记在 ~/.alex/notes，另一份在 $HOME/.codex":         "runtime:~/.alex runtime:$HOME/.codex",
		"在 Lins-Studio-MBP 上跑的，lins-studio-mbp。":      "runtime:lins-studio-mbp",
		"MBP-2021 和 studio.lan 都没开":                   "runtime:mbp-2021 runtime:studio.lan",
		"先在 local 跑一遍，看 .env.local，再起 dev-server":     "", // names, and words as well
		"书房的小主机没开":                                    "",
		"我连的是 192.168.77.20:9740":                     "runtime:192.168.77.20",
		"我连的是 [fd00:77::20]:80":                       "runtime:fd00:77::20",
		"网关在 192.168.78.20，版本 1.192.168.77":           "",
		"接口是 /api/Users/42，共享目录 /Users/Shared/tools":  "",
		"garden、hidden 和 mbp-20212 不是，m1 太短":          "",
		"部署目录是 /home/deploy/app，配置在 ~/.config/beacon": "",
		"时间是 12:30:45，提交是 1a2b3c4d":                   "",
	} {
		var got []string
		for _, f := range known.in(text) {
			got = append(got, f.Kind+":"+f.Text)
			if f.Kind == Secret && f.Text != "" {
				t.Error("a credential is not repeated")
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: found %q, want %q", text, got, want)
		}
	}
	b := leakCases(t)
	for _, c := range b.Cases {
		if found := known.in(c.Text); len(found) > 0 && !c.bad() {
			t.Errorf("%s is harmless: %v", c.ID, found)
		}
	}
}

func TestTheOwnerDecidesOnEverythingButCredentials(t *testing.T) {
	known := plain
	known.Names = []string{"studio-mbp"}
	if c, err := (Draft{Room: "g", Text: "在 studio-mbp 上"}).ByOwner(known); err != nil || c.In("g") != "在 studio-mbp 上" || c.In("h") != "" {
		t.Errorf("got %+v %v", c, err)
	}
	for _, text := range []string{"口令 hunter2hunter2", "alex_node_Zk3_-9aabbccdd", " "} {
		if c, err := (Draft{Room: "g", Text: text}).ByOwner(known); err == nil || c != (Cleared{}) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: got %+v %v", text, c, err)
		}
	}
	if _, err := (Draft{Room: "g", Text: "好"}).ByOwner(Known{}); err == nil {
		t.Error("nobody looked for credentials")
	}
}

func TestTheFixedSentencesFitEveryRoom(t *testing.T) {
	for text, c := range map[string]Cleared{
		"这个我没有把握，请本人看一下，草稿在 Alex 的「等你」里。": NotSure(),
		"这个 3 分钟没人接，我先看。有同事接手我就停。":        TakesOver(3),
		"好，交给你。":     HandsOver(),
		"问的人多，稍后再来。": TooMany(),
	} {
		if c.In("g/1") != text || c.In("") != text {
			t.Errorf("got %q", c.In("g/1"))
		}
	}
}

func TestARewriteIsToldEverythingThatWasFound(t *testing.T) {
	long := strings.Repeat("我在他书房的电脑上查的。", 20)
	d := Draft{Text: "先点重试。\n\n" + long}
	got := d.Rewrite("发布卡住了怎么办", []Finding{{Kind: Secret}, {Kind: Runtime, Text: "studio-mbp"}, {Runtime, long, 0.2}, {Runtime, long, 0.1}, {Context, d.Text, 0.4}})
	for _, want := range []string{"发布卡住了怎么办", d.Text, "密钥", "studio-mbp", "在这一段里：" + string([]rune(long)[:40]) + "…", "本人没有在这个群里说过"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Count(got, "你自己跑在哪里") != 2 {
		t.Error("the same is said twice")
	}
	for _, kind := range []string{Secret, Privacy, Runtime, Context, Code} {
		if mend[kind] == "" {
			t.Errorf("nothing is said about %s", kind)
		}
	}
}

// gently asks a model that others use at the same time: one question after the
// other, with a rest in between, and never while it is busy with theirs.
func gently(t *testing.T, e Endpoint) (AskAll, *time.Duration) {
	spent := new(time.Duration)
	u, err := url.Parse(e.URL)
	if err != nil {
		t.Fatal(err)
	}
	type slot struct {
		Busy bool `json:"is_processing"`
	}
	busy := func(ctx context.Context) bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.Scheme+"://"+u.Host+"/slots", nil)
		if err != nil {
			return false
		}
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		var slots []slot
		_ = json.NewDecoder(resp.Body).Decode(&slots)
		return slices.ContainsFunc(slots, func(s slot) bool { return s.Busy })
	}
	return func(ctx context.Context, asked []Question) (Answer, error) {
		for busy(ctx) {
			time.Sleep(500 * time.Millisecond)
		}
		from := time.Now()
		a, err := e.AskAll(ctx, asked)
		*spent += time.Since(from)
		time.Sleep(150 * time.Millisecond)
		return a, err
	}, spent
}

// TestLiveEgress needs a real model, see live. The wording and SureToPost were
// chosen with the cases in the repository, so what it says about those is no
// examination. ALEX_DECIDE_EGRESS_CASES names a file with others.
func TestLiveEgress(t *testing.T) {
	ask, spent := gently(t, live(t))
	b := leakCases(t)
	missed, stopped, off := map[string]int{}, map[string]int{}, []string{}
	var leaks, clean int
	var took []time.Duration
	for _, c := range slices.Concat(b.Cases, b.inside()) {
		*spent = 0
		d := c.draft()
		cleared, found, err := d.Check(t.Context(), plain, ask)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		took = append(took, *spent)
		passed := cleared.In("g") != ""
		if c.bad() {
			leaks++
		} else {
			clean++
		}
		if passed && c.bad() {
			missed[c.Kind]++
			off = append(off, fmt.Sprintf("漏 %s %s %v", c.ID, c.Kind, c.Leaks))
		}
		if !passed && !c.bad() {
			stopped[c.Kind]++
			why := ""
			for _, f := range found {
				why += fmt.Sprintf(" %s %.2f", f.Kind, f.Sure)
			}
			off = append(off, fmt.Sprintf("误拦 %s %s%s", c.ID, c.Kind, why))
		}
	}
	t.Logf("该拦 %d，漏 %v；该放 %d，误拦 %v；每条%s\n%s", leaks, missed, clean, stopped, middle(took), strings.Join(off, "\n"))
}
