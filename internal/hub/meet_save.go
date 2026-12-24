package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/history"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

type draftLine struct {
	Section  string `json:"section"`
	Text     string `json:"text"`
	Project  string `json:"project,omitempty"`
	Replaces string `json:"replaces,omitempty"`
	Times    int    `json:"times,omitempty"`
	Basis    []struct {
		Quote   string `json:"quote"`
		Date    string `json:"date,omitempty"`
		Device  string `json:"device,omitempty"`
		Project string `json:"project,omitempty"`
	} `json:"basis,omitempty"`
}

// line is how it stands in the profile.
func (l draftLine) line() string {
	if l.Section == "project" {
		return "【" + l.Project + "】" + l.Text
	}
	return l.Text
}

func (l draftLine) check() error {
	if l.Text == "" && l.Replaces != "" {
		return nil // that line goes, and nothing takes its place
	}
	most := 160
	switch l.Section {
	case "name", "alex":
		most = maxName
	case "project":
		if l.Project == "" || utf8.RuneCountInString(l.Project) > 60 {
			return say.Errorf("「%s」要写明是哪个项目的，项目名最多 60 个字", plainLabel(l.Text, 60))
		}
	case "doing", "working":
	default:
		return say.Errorf("没有「%s」这一类", plainLabel(l.Section, 20))
	}
	if n := utf8.RuneCountInString(l.Text); n == 0 || n > most || strings.ContainsAny(l.Text+l.Project, "\r\n") {
		return say.Errorf("「%s」要写成一行，最多 %d 个字", plainLabel(l.Text, 60), most)
	}
	return nil
}

const maxName = 24

// section is where in the profile a line of the draft belongs, and how much fits there.
func (p *personalSettings) section(name string) (*string, int) {
	switch name {
	case "name":
		return &p.Name, 64
	case "alex":
		return &p.Assistant, maxName
	case "doing":
		return &p.Focus, 1000
	case "project":
		return &p.Projects, 2000
	}
	return &p.Preferences, 2000
}

// fits holds the limits of a profile, whoever writes it.
func (p *personalSettings) fits() bool {
	for text, most := range map[*string]int{&p.Name: 64, &p.Assistant: maxName, &p.Preferences: 2000, &p.Style: 1000, &p.Focus: 1000, &p.Tools: 1000, &p.Projects: 2000} {
		if *text = strings.TrimSpace(*text); utf8.RuneCountInString(*text) > most {
			return false
		}
	}
	return !strings.ContainsAny(p.Name+p.Assistant, "\r\n")
}

func (p *personalSettings) has(line string) bool {
	return slices.ContainsFunc([]string{p.Preferences, p.Style, p.Focus, p.Tools, p.Projects}, func(text string) bool {
		return slices.Contains(strings.Split(text, "\n"), line)
	})
}

func (p *personalSettings) put(l draftLine) {
	field, _ := p.section(l.Section)
	if l.Section == "name" || l.Section == "alex" {
		*field = l.Text
		return
	}
	known := p.has(l.line())
	for _, text := range []*string{field, &p.Preferences, &p.Style, &p.Focus, &p.Tools, &p.Projects} {
		lines := strings.Split(*text, "\n")
		i := slices.Index(lines, l.Replaces)
		if l.Replaces == "" || i < 0 {
			continue
		}
		if text == field && l.Text != "" && !known {
			lines[i] = l.line()
			*text = strings.Join(lines, "\n")
			return
		}
		*text = strings.Join(slices.Delete(lines, i, i+1), "\n")
		break
	}
	if l.Text != "" && !known {
		*field = strings.TrimSpace(*field + "\n" + l.line())
	}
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
	for _, msg := range msgs {
		if msg.SenderType == "user" && !others[msg.ID] {
			words.WriteString(msg.Content + "\n")
		}
	}
	heard := bare(words.String())
	draft := []draftLine{}
	for _, l := range q.Lines {
		l.Text, l.Project, l.Replaces = strings.TrimSpace(l.Text), strings.TrimSpace(l.Project), strings.TrimSpace(l.Replaces)
		if len(l.Basis) > 0 && l.Section == "project" { // the models put it there, or write the directory
			l.Project = cmp.Or(l.Project, strings.TrimSpace(l.Basis[0].Project))
		}
		if l.Project != "" {
			l.Project = path.Base(l.Project)
		}
		if err := l.check(); err != nil {
			return nil, err
		}
		if !p.has(l.Replaces) {
			l.Replaces = ""
		}
		if history.Mask(l.line()) != l.line() || strings.Contains(l.line(), "[REDACTED]") {
			return nil, say.Errorf("「%s」里面像是有密码、密钥或联系方式，不能写进草稿", plainLabel(l.Text, 60))
		}
		basis := l.Basis
		l.Basis = nil
		for _, b := range basis {
			parts := strings.Split(strings.ReplaceAll(b.Quote, "...", "…"), "…")
			if bare(b.Quote) == "" || slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(heard, bare(part)) }) {
				continue // the model's own words, passed off as his
			}
			b.Quote = cutRunes(history.Mask(strings.TrimSpace(b.Quote)), 200)
			if l.Basis = append(l.Basis, b); len(l.Basis) == 5 {
				break
			}
		}
		if known := p.has(l.line()) || l.Text == p.Name || l.Text == p.Assistant; l.Text == "" && l.Replaces != "" || l.Text != "" && !known {
			draft = append(draft, l)
		}
	}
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
		case q.Action == "draft" && m.Again && slices.ContainsFunc(draft, func(l draftLine) bool { return len(l.Basis) == 0 }):
			return say.Errorf("和档案不一样的每一条，都要在 basis 里写上本人的原话")
		case q.Action == "draft":
			draft = slices.DeleteFunc(draft, func(l draftLine) bool { return l.Text != "" && slices.Contains(m.Out, l.Text) })
			m.State, m.Draft, m.Note = meetDraft, draft, ""
		default:
			return say.Errorf("没有「%s」这个动作", plainLabel(q.Action, 40))
		}
		return nil
	})
	return map[string]string{"note": "卡片已经放在这条对话里，等本人点。你不用再复述一遍。"}, err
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

// saveDraft writes what the owner saw when he clicked, his own changes included.
func saveDraft(ctx context.Context, h *Hub, q meetRequest) (meeting, error) {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	m, err := meetingNow(ctx, h)
	if err != nil || m.State != meetDraft {
		return m, cmp.Or(err, errMeetMoved)
	}
	before, err := h.syncProfileLocked(ctx)
	if err != nil {
		return m, err
	}
	p := before
	for _, l := range q.Lines {
		l.Text, l.Project = strings.TrimSpace(l.Text), strings.TrimSpace(l.Project)
		if err := l.check(); err != nil {
			return m, err
		}
		p.put(l)
	}
	if !p.fits() {
		return m, say.Errorf("加上这些，档案就放不下了。请去掉几条，或者先到「设置 → 个人档案」里删掉不用的")
	}
	if before.Revision == "new" {
		p.Web, p.binding = true, feishuOwnerBinding(h.GetFeishuConfig(ctx))
	}
	p.retainManualEdits(before)
	if profileLoses(before, p) {
		err = noteForgotten(ctx, h)
	}
	if err = errors.Join(err, h.writeSettings(p)); err != nil {
		return m, say.Errorf("保存失败，请检查档案目录")
	}
	m, err = changeMeeting(ctx, h, func(m *meeting) error {
		m.refuse(q.Out)
		*m = meeting{State: meetDone, Thread: m.Thread, Again: m.Again, Saved: h.now(), Out: m.Out}
		return nil
	})
	if err != nil {
		return m, err
	}
	told := say.T("已存进个人档案，共 %d 条。随时可以在[个人档案](/settings)里改，也能退回上一版。", len(q.Lines))
	if !p.Web {
		told += say.T("网页现在没有共用档案，要在网页的对话里生效，请在[使用范围](/settings?section=scope)打开「在本人网页共用档案」。")
	}
	return m, noteIn(ctx, h, m.Thread, told)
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
