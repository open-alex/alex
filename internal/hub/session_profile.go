package hub

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const updateProfile = "update_profile"

// profileUnsafe keeps secrets, contact details and markup out of a text that is
// sent along with every conversation.
var profileUnsafe = regexp.MustCompile("(?i)(密码|口令|密钥|令牌|身份证|银行卡|手机号|住址|验证码|token|secret|passw|api.?key|https?://|[0-9]{6}|[<>@\x60{}\\[\\]\\r\\n])")

// ownWords checks that the owner said this in the conversation himself. So nothing
// the model read elsewhere gets into his profile.
func (c *ownerCall) ownWords(ctx context.Context, l draftLine) error {
	if err := l.check(); err != nil {
		return err
	}
	if profileUnsafe.MatchString(l.Text) || store.RedactAndBoundPreview(l.Text, len(l.Text)) != l.Text {
		return say.Errorf("里面像是有密码、联系方式、链接或特殊符号，没有写进档案")
	}
	said, err := c.h.store.OwnerSaid(ctx, c.th.ID, l.Text)
	if err == nil && !said {
		return say.Errorf("本人在这条对话里没有说过「%s」。要照抄原话里的片段，不要改写", plainLabel(l.Text, 60))
	}
	return err
}

// updateProfile changes the profile as the owner just asked for, which counts like
// a change he makes on the page. He is told every line, and an earlier version is
// kept.
func (c *ownerCall) updateProfile(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	var lines []draftLine
	var told []string
	add := func(section, text, as string) {
		if text != "" {
			lines, told = append(lines, draftLine{Section: section, Text: text}), append(told, as)
		}
	}
	name, assistant := strings.TrimSpace(c.q.Name), strings.TrimSpace(c.q.Assistant)
	add("name", name, say.T("称呼「%s」", name))
	add("alex", assistant, say.T("我的名字「%s」", assistant))
	for _, text := range c.q.Preferences {
		text = strings.TrimSpace(text)
		add("working", text, say.T("「%s」", text))
	}
	out := slices.DeleteFunc(slices.Clone(c.q.Replaces), func(s string) bool { return strings.TrimSpace(s) == "" })
	if n := len(lines) + len(out); n == 0 || n > 8 {
		return none, say.Errorf("请用 name、assistant 或 preferences 写明要记什么，用 replaces 写明档案里哪几行不要了，一次最多 8 条")
	}
	for _, l := range lines {
		if err := c.ownWords(ctx, l); err != nil {
			return none, err
		}
	}
	h := c.h
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	before, err := h.readSettings()
	if err != nil {
		return none, err
	}
	p, gone := before, []string{}
	for _, line := range out {
		line = strings.TrimSpace(line)
		switch {
		case p.Name != "" && line == calledHim+p.Name+"。": // as the profile puts it to the model
			if p.Name = ""; name != "" {
				continue
			}
		case p.has(line):
			p.put(draftLine{Section: "working", Replaces: line})
		default:
			return none, say.Errorf("档案里没有「%s」这一行。replaces 要照抄档案里的整行", plainLabel(line, 60))
		}
		gone = append(gone, say.T("「%s」", line))
	}
	for _, l := range lines {
		p.put(l)
	}
	if err := h.saveProfile(ctx, before, &p); err != nil {
		return none, err
	}
	receipt := ""
	if len(told) > 0 {
		receipt = say.T("已照你的原话记进个人档案：%s。", strings.Join(told, say.T("、")))
	}
	if len(gone) > 0 {
		receipt += say.T("从个人档案里拿掉了%s。", strings.Join(gone, say.T("、")))
	}
	receipt += say.T("修改或退回上一版在[个人档案](/settings)。")
	if !p.Web {
		receipt += notShared()
	}
	return store.OwnerRequest{Receipt: receipt}, nil
}

func notShared() string {
	return say.T("网页现在没有共用档案，要在网页的对话里生效，请在[使用范围](/settings?section=scope)打开「在本人网页共用档案」。")
}

// saveProfile writes what the owner agreed to outside the page. The first profile is
// for the conversations it came from, so it is shared with his own ones. The caller
// holds settingsMu.
func (h *Hub) saveProfile(ctx context.Context, before personalSettings, p *personalSettings) error {
	if !p.fits() {
		return say.Errorf("加上这些，档案就放不下了。请去掉几条，或者先到「设置 → 个人档案」里删掉不用的")
	}
	if before.Revision == "new" {
		p.Web, p.binding = true, feishuOwnerBinding(h.GetFeishuConfig(ctx))
	}
	if *p == before {
		return nil
	}
	if profileLoses(before, *p) {
		if err := noteForgotten(ctx, h); err != nil {
			return err
		}
	}
	if err := h.writeSettings(*p); err != nil {
		return say.Errorf("保存失败，请检查档案目录")
	}
	return nil
}
