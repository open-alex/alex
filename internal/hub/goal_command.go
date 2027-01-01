package hub

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// goalWords is an order and nothing to make sense of, like "/stop". It works the same on
// every page and in Feishu, whichever program the conversation uses.
var goalWords = regexp.MustCompile(`(?is)^\s*/goal(?:\s+(.*?))?\s*$`)

const longestGoal = 6000

// goalActs are what "/goal" can be followed by instead of a goal.
var goalActs = map[string]string{"": "show", "pause": "pause", "stop": "pause", "暂停": "pause", "停下": "pause", "停": "pause",
	"resume": "resume", "继续": "resume", "clear": "clear", "取消": "clear"}

func goalCalled(prompt string) (rest, act string, called bool) {
	m := goalWords.FindStringSubmatch(prompt)
	if m == nil {
		return "", "", false
	}
	return m[1], goalActs[strings.ToLower(m[1])], true
}

// goalSet is what he wants done, if that is what the sentence says.
func goalSet(prompt string) (goal string, sets bool) {
	rest, act, called := goalCalled(prompt)
	return rest, called && act == ""
}

// goalCommand carries out what needs no model: how the goal stands, pause, go on, and no
// longer go on by itself. In a conversation it means that one, elsewhere the only one.
func goalCommand(ctx context.Context, h *Hub, req SendRequest) (res SendResult, handled bool, err error) {
	rest, act, called := goalCalled(req.Prompt)
	if !called || !ownWords(ctx, h, req) {
		return res, false, nil
	}
	tell := func(text string) (SendResult, bool, error) {
		if req.ThreadID == "" {
			res, err = answerAside(ctx, h, req, text)
		} else if res, err = h.receipt(ctx, req, "", text); err == nil {
			res.RouteAction = "status_reply"
		}
		return res, true, err
	}
	if act == "" {
		if len(rest) > longestGoal {
			return tell(say.T("目标太长了，写到 %d 个字以内，细节可以放在文件里。", longestGoal/3))
		}
		return res, false, nil
	}
	req.ThreadID = cmp.Or(req.ThreadID, req.quoted.ThreadID())
	if isDesk(ctx, h, req.ThreadID) {
		req.ThreadID = ""
	}
	at := req.ThreadID
	if at == "" {
		list := slices.DeleteFunc(pursuits(ctx, h), func(r *pursuit) bool {
			m, _, err := h.store.GetMission(ctx, r.Mission)
			return err != nil || m.Status != domain.MissionActive && m.Status != MissionPausedStatus || act == "pause" && !r.active() || act == "resume" && r.active()
		})
		if len(list) != 1 {
			if len(list) == 0 {
				return tell(say.T("现在没有这样的目标。要立一个，发「/goal 要做到什么」。"))
			}
			lines := []string{say.T("有 %d 个目标，在它的对话里说，或者回复那条对话里的消息：", len(list))}
			for _, r := range list {
				lines = append(lines, "- "+lineOfGoal(ctx, h, r))
			}
			return tell(strings.Join(lines, "\n"))
		}
		at = list[0].Thread
	}
	r := pursuitIn(ctx, h, at)
	if r == nil {
		return tell(say.T("这条对话还没有目标。要立一个，发「/goal 要做到什么」，Alex 会一直推到做完。"))
	}
	switch act {
	case "pause":
		if !pausePursuit(ctx, h, r.Mission, say.T("你暂停了。")) {
			return tell(say.T("这个目标没有在推进：%s", lineOfGoal(ctx, h, r)))
		}
		return tell(say.T("目标已暂停，正在做的这一轮做完就停。要接着推，发「/goal 继续」。"))
	case "resume":
		if r.active() {
			return tell(say.T("已经在推进了：%s", lineOfGoal(ctx, h, r)))
		}
		if err := resumePursuit(ctx, h, r.Mission, at, ownerWordOf(req)); err != nil {
			return tell(err.Error())
		}
		return tell(say.T("接着推。做完、要你定或者停下来时告诉你。"))
	case "clear":
		pausePursuit(ctx, h, r.Mission, say.T("你取消了自动推进。"))
		return tell(say.T("不再自动推进了，做过的都留着。这件事本身还在%s，可以在那里归档。", missionLink(r.Mission)))
	}
	return tell(lineOfGoal(ctx, h, r))
}

// ownerWordOf tells whether he surely did it himself, and not a program in his name.
func ownerWordOf(req SendRequest) bool { return !req.program }

func lineOfGoal(ctx context.Context, h *Hub, r *pursuit) string {
	m, revs, err := h.store.GetMission(ctx, r.Mission)
	if err != nil || len(revs) == 0 {
		return ""
	}
	items := criteriaOf(ctx, h, r.Mission)
	state := map[string]string{goalUnderWay: say.T("正在推进"), goalHeld: say.T("先等着，好了自动接上"), goalAsks: say.T("等你说一声"), goalPaused: say.T("已暂停"), goalMet: say.T("等你确认")}[r.State]
	line := say.T("[%s](/c/%s)：%s，%s", plainLabel(m.Title, 48), string(r.Thread), state, r.words(items))
	for _, name := range itemNames(items) {
		line += "\n  - " + say.T("还差 %s", name)
	}
	return line
}

// resumePursuit begins the next round now. What broke off before is not asked about again.
func resumePursuit(ctx context.Context, h *Hub, mid domain.MissionID, tid domain.ThreadID, proved bool) error {
	gone := say.Errorf("这个目标已经结束或有变化，请刷新后再看。")
	th, err := h.store.GetThread(ctx, tid)
	if err != nil || th.MissionID != mid || !h.localProfileAllowed(ctx, th) {
		return gone
	}
	if err = unpause(ctx, h, mid); err != nil {
		return err
	}
	tier := tierOf(ctx, h, SendRequest{ThreadID: tid, ownerBinding: webOwner})
	if tier == domain.PermPlan {
		return say.Errorf("这条对话是只读的，推不动目标。先换一个档位。")
	}
	if !beginPursuit(ctx, h, aim{Mission: mid, Thread: tid, Tier: tier, Proved: proved}) {
		return gone
	}
	wakePursuits(ctx, h)
	return nil
}

// aimThread makes "/goal ..." the goal of its conversation before the turn begins that is to
// work on it. What is under way there for another goal of his is that goal reworded.
func aimThread(ctx context.Context, h *Hub, th *domain.Thread, word domain.Message, goal, project string, tier domain.PermissionMode, proved bool) error {
	title, why := shorten(inOneLine(goal), 48), say.T("本人用 /goal 定下目标")
	m, revs, err := domain.Mission{}, []domain.MissionRevision(nil), error(nil)
	if th.MissionID != "" {
		if m, revs, err = h.store.GetMission(ctx, th.MissionID); err != nil {
			return err
		}
	}
	switch {
	case m.ID == "" || m.Status == domain.MissionCompleted || m.Status == domain.MissionArchived || len(revs) == 0:
		m, err = h.store.CreateRunningMission(ctx, domain.Mission{AgentID: th.AgentID, Title: title}, goal, nil, theOwner, project, false, th.ID)
	case revs[len(revs)-1].AuthorID == alexAuthor: // what it has changed so far counts for it
		if err = unpause(ctx, h, m.ID); err == nil {
			_, err = h.store.ClaimMission(ctx, m.ID, title, goal, nil, why)
		}
	default:
		if err = unpause(ctx, h, m.ID); err == nil {
			err = h.store.SetGoal(ctx, m.ID, title, goal, nil, why, false)
		}
	}
	if err != nil {
		return err
	}
	th.MissionID = m.ID
	h.bus.Publish("mission.updated", map[string]any{"mission_id": m.ID, "thread_id": th.ID})
	beginPursuit(ctx, h, aim{Mission: m.ID, Thread: th.ID, Word: word.ID, Tier: tier, Proved: proved, New: true, Comes: word.ID})
	return nil
}

// goalRules go along with every turn that works on a goal by itself.
const goalRules = `做成一条，就用 alex_product 登记，并写明它证明第几条。只写「已完成」不算证据。
要等发布、CI、别的对话或者时间，用 ` + ownerRequestTool + ` 的 wait 登记好再结束这一轮，到时会叫你。
只有本人能定的，用 alex_ask_owner 问，然后结束。
删除数据、付费、改密钥或权限、对外发布和对外发送，他在这条对话里没有明确同意过的，先问。
一轮做不完不要紧，把做到哪了写清楚，Alex 会接着开下一轮。`

// goalPrompt is what the model gets in the place of "/goal ...".
func goalPrompt(goal string) string {
	return "本人用 /goal 定下了这条对话的目标。Alex 会一轮一轮接着推，直到做完、要他定，或者他叫停。\n\n目标：" + goal + `

目标已经登记好了。先用 ` + ownerRequestTool + ` 的 goal 填 milestones，把「怎样算做完」列成能逐条核对的几条，他说过的照他说的写，goal 不用填。不用等他确认，列完直接开工。
` + goalRules
}

// wakePursuits has the goals looked at without waiting for the next tick.
func wakePursuits(ctx context.Context, h *Hub) {
	ctx = context.WithoutCancel(ctx)
	go func() {
		within, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		carryOn(within, h)
	}()
}

// forGoal lets Alex's own turn for a goal put down what has to come first. It goes by the
// sentence that set the goal, and is asked for once in each turn.
func forGoal(ctx context.Context, h *Hub, tid domain.ThreadID, turn store.SpokenTurn) (store.SpokenTurn, bool) {
	r := pursuitIn(ctx, h, tid)
	if !r.active() || r.Word == "" {
		return turn, false
	}
	last, _, err := h.store.LastTurn(ctx, tid)
	if err != nil || last.Item.ID != turn.Command || last.Item.AuthorID != goalAuthor && last.Item.AuthorID != "condition" {
		return turn, false
	}
	entry, account, err := h.store.OwnerWordSource(ctx, r.Word)
	if err != nil || entry == "" {
		return turn, false
	}
	turn.Message, turn.Entry, turn.Proved = r.Word, entry, r.Proved
	turn.Accounts = append(turn.Accounts, account)
	return turn, true
}

// duringGoal are the actions of such a turn. What changes what he wants is still his to say.
var duringGoal = []string{"goal", "wait", "extend_wait", "cancel_wait", "parallel", "check", "recheck"}
