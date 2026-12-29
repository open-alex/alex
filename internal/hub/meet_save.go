package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/history"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

type draftLine struct {
	Section  string   `json:"section"`
	Text     string   `json:"text"`
	Replaces []string `json:"replaces,omitempty"`
	Stated   bool     `json:"stated,omitempty"` // his own word for it, not gathered from what he did
	Times    int      `json:"times,omitempty"`
	Basis    []struct {
		Quote   string `json:"quote"`
		Date    string `json:"date,omitempty"`
		Device  string `json:"device,omitempty"`
		Project string `json:"project,omitempty"`
	} `json:"basis,omitempty"`
}

func (l draftLine) check() error {
	if l.Text == "" && len(l.Replaces) > 0 {
		return nil // those lines go, and nothing takes their place
	}
	most := 160
	if l.Section == "name" || l.Section == "alex" {
		most = maxName
	} else if !slices.ContainsFunc(protocol.Facets, func(f protocol.Facet) bool { return f.Section == l.Section }) {
		return say.Errorf("没有「%s」这一类", plainLabel(l.Section, 20))
	}
	if n := utf8.RuneCountInString(l.Text); n == 0 || n > most || strings.ContainsAny(l.Text, "\r\n") {
		return say.Errorf("「%s」要写成一行，最多 %d 个字", plainLabel(l.Text, 60), most)
	}
	return nil
}

// sees tells whether a line of the portrait is told from somebody's point of view.
func (l draftLine) sees() bool {
	return strings.Contains(l.Text, "本人") || slices.ContainsFunc([]string{"我", "你", "他", "她", "TA", "I ", "You ", "He ", "She "}, func(who string) bool { return strings.HasPrefix(l.Text, who) })
}

// thin tells whether there is too little to go by. What he is like takes his word
// for it, or things he said on different days: one remark about one job is about
// that job.
func (l draftLine) thin() bool {
	if l.Section == "name" || l.Section == "alex" || len(l.Replaces) > 0 {
		return false
	}
	days := map[string]bool{}
	for _, b := range l.Basis {
		days[b.Date] = true
	}
	return len(days) == 0 || len(days) < 2 && !l.Stated && l.Section != "who" && l.Section != "doing"
}

const maxName = 24

// section is where in the profile a line of the draft belongs, and how much fits there.
func (p *personalSettings) section(name string) (*string, int) {
	switch name {
	case "name":
		return &p.Name, 64
	case "alex":
		return &p.Assistant, maxName
	case "who":
		return &p.Who, 1000
	case "nature":
		return &p.Nature, 1000
	case "deciding":
		return &p.Deciding, 1000
	case "taste":
		return &p.Taste, 1000
	case "craft":
		return &p.Craft, 1000
	case "doing":
		return &p.Focus, 1000
	}
	return &p.Preferences, 2000
}

// texts are all parts of a profile, his name and that of Alex first.
func (p *personalSettings) texts() []*string {
	return []*string{&p.Name, &p.Assistant, &p.Who, &p.Nature, &p.Deciding, &p.Taste, &p.Craft, &p.Preferences, &p.Focus, &p.Style, &p.Tools, &p.Projects}
}

// fits holds the limits of a profile, whoever writes it.
func (p *personalSettings) fits() bool {
	most := map[*string]int{&p.Style: 1000, &p.Tools: 1000, &p.Projects: 2000}
	for _, name := range []string{"name", "alex", "who", "nature", "deciding", "taste", "craft", "working", "doing"} {
		text, n := p.section(name)
		most[text] = n
	}
	for text, n := range most {
		if *text = strings.TrimSpace(*text); utf8.RuneCountInString(*text) > n {
			return false
		}
	}
	return !strings.ContainsAny(p.Name+p.Assistant, "\r\n")
}

// What he is busy with is told for a month. After that it is no news.
const focusLasts = 30 * 24 * time.Hour

// dates notes when he wrote down what he is busy with.
func (p *personalSettings) dates(before personalSettings, now time.Time) {
	if p.FocusAt = before.FocusAt; p.Focus != before.Focus {
		p.FocusAt = now.Local().Format(time.DateOnly)
	}
	if p.Focus == "" {
		p.FocusAt = ""
	}
}

func (p *personalSettings) fresh(now time.Time) bool {
	at, err := time.ParseInLocation(time.DateOnly, p.FocusAt, time.Local)
	return err != nil || now.Sub(at) < focusLasts // one from before there was a date stays until he changes it
}

func (p *personalSettings) has(line string) bool {
	return slices.ContainsFunc(p.texts()[2:], func(text *string) bool { return slices.Contains(strings.Split(*text, "\n"), line) })
}

// put writes a line where it belongs, in the place of those that it replaces there.
func (p *personalSettings) put(l draftLine) {
	field, _ := p.section(l.Section)
	if l.Section == "name" || l.Section == "alex" {
		*field = l.Text
		return
	}
	placed := l.Text == ""
	for _, text := range p.texts()[2:] {
		var lines []string
		for _, line := range strings.Split(*text, "\n") {
			if !slices.Contains(l.Replaces, line) {
				lines = append(lines, line)
			} else if text == field && !placed {
				lines, placed = append(lines, l.Text), true
			}
		}
		*text = strings.Join(lines, "\n")
	}
	if !placed && !p.has(l.Text) {
		*field = strings.TrimSpace(*field + "\n" + l.Text)
	}
}

// portrait is what the profile says about him, part by part. How the assistant should
// be is told with it: most of that is how he likes to work.
func (p *personalSettings) portrait() (parts []protocol.Facet, lines [][]string) {
	add := func(f protocol.Facet, text string) {
		said := slices.DeleteFunc(strings.Split(text, "\n"), func(line string) bool { return strings.TrimSpace(line) == "" })
		if len(said) > 0 {
			parts, lines = append(parts, f), append(lines, said)
		}
	}
	for _, f := range protocol.Facets {
		field, _ := p.section(f.Section)
		add(f, *field)
	}
	add(protocol.Facet{Name: "助理风格"}, p.Style)
	return parts, lines
}

// passedOver lists the lines about him that a draft says nothing about.
func (p *personalSettings) passedOver(draft []draftLine) []string {
	_, lines := p.portrait()
	return slices.DeleteFunc(slices.Concat(lines...), func(line string) bool {
		return slices.ContainsFunc(draft, func(l draftLine) bool { return l.Text == line || slices.Contains(l.Replaces, line) })
	})
}

// bare leaves the letters and digits, so that a quote is known in other punctuation.
func bare(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

// meetCards is the tool with which the model puts a card before the owner.
func meetCards(ctx context.Context, h *Hub, tid domain.ThreadID, raw json.RawMessage) (any, error) {
	var q struct {
		Action string      `json:"action"`
		Lines  []draftLine `json:"lines"`
	}
	if err := json.Unmarshal(raw, &q); err != nil {
		return nil, say.Errorf("参数不对：%w", err)
	}
	p, err := h.readSettings()
	if err != nil {
		return nil, err
	}
	if len(q.Lines) > 40 {
		return nil, say.Errorf("一共最多 40 条，请挑以后真用得上的")
	}
	now, err := meetingNow(ctx, h)
	if err != nil {
		return nil, err
	}
	msgs, err := h.store.ListMessages(ctx, tid, 200)
	others, e := h.store.SaidByOthers(ctx, tid, theOwner, itself)
	if err = cmp.Or(err, e); err != nil {
		return nil, err
	}
	var words strings.Builder // where a quote has to come from
	for _, d := range now.Devices {
		words.WriteString(d.Report + "\n")
	}
	words.WriteString(saidToAlex(ctx, h, now))
	for _, msg := range msgs {
		if msg.SenderType == "user" && !others[msg.ID] {
			words.WriteString(msg.Content + "\n")
		}
	}
	heard := bare(words.String())
	draft, thin := []draftLine{}, []string{}
	for _, l := range q.Lines {
		l.Text = strings.TrimSpace(l.Text)
		l.Replaces = slices.DeleteFunc(l.Replaces, func(old string) bool { return !p.has(old) })
		if l.Text == "" && len(l.Replaces) == 0 {
			continue
		}
		if err := l.check(); err != nil {
			return nil, err
		}
		if l.sees() {
			return nil, say.Errorf("「%s」是从谁的角度说的。画像只客观描述，不写我、你、他或本人，请改好再整份交一次", plainLabel(l.Text, 60))
		}
		if history.Mask(l.Text) != l.Text || strings.Contains(l.Text, "[REDACTED]") {
			return nil, say.Errorf("「%s」里面像是有密码、密钥或联系方式，不能写进草稿", plainLabel(l.Text, 60))
		}
		if p.has(l.Text) && !slices.Contains(l.Replaces, l.Text) {
			l.Replaces = append(l.Replaces, l.Text) // the same, and perhaps in a better place
		}
		basis := l.Basis
		l.Basis = nil
		for _, b := range basis {
			parts := strings.Split(strings.ReplaceAll(b.Quote, "...", "…"), "…")
			if bare(b.Quote) == "" || slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(heard, bare(part)) }) {
				continue // the model's own words, passed off as his
			}
			b.Quote = cutRunes(history.Mask(strings.TrimSpace(b.Quote)), 200)
			b.Device, b.Date, b.Project = cutRunes(history.Mask(b.Device), 80), cutRunes(history.Mask(b.Date), 40), cutRunes(history.Mask(b.Project), 100)
			if l.Basis = append(l.Basis, b); len(l.Basis) == 5 {
				break
			}
		}
		if l.thin() {
			thin = append(thin, l.Text)
			continue
		}
		draft = append(draft, l)
	}
	if len(draft) == 0 && len(thin) > 0 {
		return nil, say.Errorf("每一条都缺依据。归纳出来的要有两句以上、不同日子的原话，本人明说的写 stated，再附上那一句")
	}
	var left []string
	_, err = changeMeeting(ctx, h, func(m *meeting) error {
		switch {
		case m.Thread != tid || !m.under():
			return say.Errorf("这条对话现在不在互相认识")
		case m.State == meetAsking:
			return say.Errorf("看历史对话的卡片还在等本人点，先不用做别的")
		case m.State == meetReading:
			return say.Errorf("还在看各台设备上的历史对话，看完会告诉你")
		case q.Action == "ask_history" && m.State == meetWriting:
			return say.Errorf("现在是写草稿的时候，请用 draft 交上来")
		case q.Action == "ask_history":
			askHistory(h, m)
		case q.Action == "draft" && m.Again && p.On && !m.Nudged && len(draft) > 0 && len(p.passedOver(draft)) > 0:
			left, m.Nudged = p.passedOver(draft), true
		case q.Action == "draft":
			draft = slices.DeleteFunc(draft, func(l draftLine) bool { return l.Text != "" && slices.Contains(m.Out, l.Text) })
			m.State, m.Draft, m.Note = meetDraft, draft, ""
			m.Revision, m.DraftID = p.Revision, domain.NewID("draft")
		default:
			return say.Errorf("没有「%s」这个动作", plainLabel(q.Action, 40))
		}
		return nil
	})
	if err == nil && len(left) > 0 {
		return nil, say.Errorf("现在的档案里这几行还没有去处：%s。仍然成立的改写进对的方面，不成立的交一条 text 留空的，都把原来那行抄进 replaces，再整份交一次", strings.Join(left, "；"))
	}
	note := "卡片已经放在这条对话里，等本人点。你不用再复述一遍。"
	if len(thin) > 0 {
		note += "这几条依据不够，没有放进去：" + strings.Join(thin, "；") + "。"
	}
	return map[string]string{"note": note}, err
}

// refuse keeps the lines he took out, so that they are not offered again.
func (m *meeting) refuse(texts []string) {
	for _, l := range m.Draft {
		if l.Text != "" && slices.Contains(texts, l.Text) {
			m.Out = append(m.Out, l.Text)
		}
	}
	m.Out = m.Out[max(0, len(m.Out)-60):]
}

// noteIn leaves a line of Alex's own in a conversation.
func noteIn(ctx context.Context, h *Hub, tid domain.ThreadID, text string) error {
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return err
	}
	_, err = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: tid, SenderType: "system", SenderID: receiptSender, Direction: "internal", Content: text})
	h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
	return err
}

// refreshProfile is the owner saying that they should get to know each other
// again. It opens the conversation, nothing else.
func (c *ownerCall) refreshProfile(ctx context.Context) (store.OwnerRequest, error) {
	m, err := beginMeeting(ctx, c.h)
	if err != nil {
		return store.OwnerRequest{}, err
	}
	return store.OwnerRequest{Receipt: say.T("开了一条对话，我们在那里[重新认识一下](/c/%s)。", string(m.Thread))}, nil
}
