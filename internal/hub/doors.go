package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// Write routes say who may change a thing. Tools declare the same in
// protocol.Builtin. A GET is here only if it changes something.

type door struct {
	who   who
	about string // for a tool that changes somebody's thing: goal or task, and its arguments name which
	why   string // for anybody: what keeps it away from what is the owner's
	say   string // what to tell those it is closed to, if there is something better to say
}

type who int

const (
	theOwnersPage     who = iota + 1 // the owner on his page: it gives a model more rights. Others for what they began, with a token
	ownerSettingsPage                // device-wide choices only the owner can change on the page, never a delegated object
	onlyTheOwner                     // the owner, on his page or with the alex command on this machine
	theOwnersHand                    // the same, but no executor there that passes for him, see calledByExecutor
	ownerFromAfar                    // the owner, also with a registered owner's token
	whoseItIs                        // whoever the thing named in the path belongs to, see may
	whoeverSpeaks                    // anybody has a say. In the owner's work a turn of theirs only reads, see byOthers, and they choose no wider tier, see widens
	anybody                          // it touches nothing of the owner's
)

var (
	schedulesAreHis = say.Later("定时任务只有本人能管理。请用本人网页，或在装着 Alex 的那台设备上用 alex trigger")
	threadIsHis     = say.Later("这条对话不是你开的，只能看。本人请用自己的网页，或在装着 Alex 的那台设备上用 alex 命令")
	wordsAreHis     = say.Later("这句话只有本人能改发法或删掉")
	terminalIsHis   = say.Later("终端只有本人能在自己的网页里打开和关闭")
	browserIsHis    = say.Later("浏览器只有本人能在自己的网页里看和操作")
	desktopIsHis    = say.Later("远程桌面只有本人能在自己的网页里打开和操作")
	consentIsHis    = say.Later("系统授权只有本人能在自己的网页里办")
	approvalIsHis   = say.Later("只有本人能批准或拒绝，请在网页或飞书里批")
	choiceIsHis     = say.Later("这是问本人的，只有本人能选，请在网页或飞书里选")
	feishuIsHis     = say.Later("飞书渠道只有本人能管理")
	settingsAreHis  = say.Later("设置只有本人能改，请在网页的设置里改")
	profilesAreHis  = say.Later("请使用本人账号登录 Alex 正式站后管理 profile")
	groupsAreHis    = say.Later("群里的事只有本人能管。请用本人网页")
	topicsAreHis    = say.Later("哪几条对话是一件事，只有本人能改")
	filingIsHis     = say.Later("对话归在哪个项目，只有本人能改")
	pinsAreHis      = say.Later("哪几条对话置顶，只有本人能改")
	ownerOnly       = say.Later("这件事只有本人能做。请用本人网页，或在装着 Alex 的那台设备上用 alex 命令")
)

// The {…} in a path names what the door is about, in the words of may.
var doors = map[string]door{
	"POST /api/v1/health/timing": {who: onlyTheOwner},
	// what the owner told Alex about himself, his projects and his work
	"POST /api/v1/projects":                      {who: onlyTheOwner},
	"DELETE /api/v1/projects":                    {who: ownerSettingsPage, say: say.Later("项目只有本人能删，请在网页的项目页里删")},
	"POST /api/v1/projects/merge":                {who: ownerSettingsPage, say: say.Later("项目只有本人能合并，请在网页的左栏或项目页里合并")},
	"POST /api/v1/projects/filing":               {who: onlyTheOwner, say: filingIsHis},
	"POST /api/v1/projects/map":                  {who: onlyTheOwner},
	"POST /api/v1/projects/map/change":           {who: ownerSettingsPage, say: say.Later("设备上的仓库只有本人能删改，请在网页的仓库页里操作")},
	"POST /api/v1/projects/map/remove":           {who: ownerSettingsPage, say: say.Later("设备上的仓库只有本人能删改，请在网页的仓库页里操作")},
	"POST /api/v1/projects/repositories":         {who: onlyTheOwner},
	"POST /api/v1/projects/browse":               {who: onlyTheOwner},
	"PUT /api/v1/projects/policy":                {who: onlyTheOwner},
	"PUT /api/v1/projects/hand-in":               {who: theOwnersHand},
	"PUT /api/v1/projects/spares":                {who: onlyTheOwner},
	"PUT /api/v1/settings/daily":                 {who: onlyTheOwner},
	"PUT /api/v1/desk":                           {who: ownerSettingsPage, say: settingsAreHis},
	"DELETE /api/v1/desk/events/{event}":         {who: onlyTheOwner},
	"PATCH /api/v1/settings/availability":        {who: ownerSettingsPage, say: settingsAreHis},
	"PUT /api/v1/settings/availability":          {who: ownerSettingsPage, say: settingsAreHis},
	"PUT /api/v1/settings":                       {who: onlyTheOwner},
	"PUT /api/v1/settings/instructions":          {who: onlyTheOwner},
	"POST /api/v1/settings/knowledge":            {who: onlyTheOwner},
	"POST /api/v1/settings/knowledge/learning":   {who: onlyTheOwner},
	"POST /api/v1/settings/knowledge/patrol":     {who: onlyTheOwner},
	"PATCH /api/v1/settings/knowledge/patrol":    {who: onlyTheOwner},
	"PUT /api/v1/settings/knowledge/patrol":      {who: onlyTheOwner},
	"POST /api/v1/settings/extensions":           {who: onlyTheOwner},
	"POST /api/v1/settings/discovery":            {who: onlyTheOwner},
	"POST /api/v1/settings/market":               {who: ownerSettingsPage, say: settingsAreHis},
	"POST /api/v1/settings/connectors":           {who: ownerSettingsPage, say: settingsAreHis},
	"POST /api/v1/settings/skills":               {who: onlyTheOwner},
	"POST /api/v1/settings/skills/preview":       {who: onlyTheOwner},
	"POST /api/v1/settings/meet":                 {who: onlyTheOwner}, // his click on a card, see decideMeeting
	"PUT /api/v1/settings/look":                  {who: onlyTheOwner},
	"PUT /api/v1/settings/layout":                {who: onlyTheOwner},
	"POST /api/v1/settings/versions":             {who: onlyTheOwner},
	"POST /api/v1/settings/memories":             {who: onlyTheOwner},
	"DELETE /api/v1/settings/memories":           {who: onlyTheOwner},
	"POST /api/v1/profiles":                      {who: onlyTheOwner, say: profilesAreHis},
	"PUT /api/v1/profiles/{profile}":             {who: onlyTheOwner, say: profilesAreHis},
	"DELETE /api/v1/profiles/{profile}":          {who: onlyTheOwner, say: profilesAreHis},
	"POST /api/v1/profiles/{profile}/return":     {who: onlyTheOwner, say: profilesAreHis},
	"PUT /api/v1/profiles/{profile}/enabled":     {who: onlyTheOwner, say: profilesAreHis},
	"POST /api/v1/profiles/{profile}/bot":        {who: onlyTheOwner, say: profilesAreHis},
	"POST /api/v1/profiles/{profile}/bot/{scan}": {who: onlyTheOwner, say: profilesAreHis},
	"POST /api/v1/groups/asks/{ask}/answer":      {who: onlyTheOwner, say: groupsAreHis},
	"POST /api/v1/groups/asks/{ask}/dismiss":     {who: onlyTheOwner, say: groupsAreHis},
	"POST /api/v1/groups/asks/{ask}/retry":       {who: onlyTheOwner, say: groupsAreHis},
	"PUT /api/v1/groups/networks":                {who: onlyTheOwner, say: groupsAreHis},
	"POST /api/v1/groups/voice":                  {who: onlyTheOwner, say: groupsAreHis},
	"POST /api/v1/groups/switch":                 {who: onlyTheOwner, say: groupsAreHis},
	"POST /api/v1/groups/unasked":                {who: onlyTheOwner, say: groupsAreHis},
	"POST /api/v1/groups/close-all":              {who: onlyTheOwner, say: groupsAreHis},
	"POST /api/v1/progress/seen":                 {who: onlyTheOwner},
	"POST /api/v1/timeline/seen":                 {who: onlyTheOwner},
	"POST /api/v1/sessions/{session}/files":      {who: onlyTheOwner, say: say.Later("请在本人网页取文件")}, // it changes nothing, and says which files of an answer are there
	"POST /api/v1/threads/{thread}/seen":         {who: onlyTheOwner, say: say.Later("只有本人看过才算看过")},
	"POST /api/v1/threads/{thread}/handover":     {who: theOwnersHand, say: say.Later("请在本人网页处理")},
	"POST /api/v1/threads/{thread}/use-copy":     {who: theOwnersHand, say: say.Later("请在本人网页处理")},
	"POST /api/v1/threads/{thread}/topic-notes":  {who: theOwnersHand},
	"PUT /api/v1/threads/{thread}/pin":           {who: onlyTheOwner, say: pinsAreHis},
	"DELETE /api/v1/threads/{thread}/pin":        {who: onlyTheOwner, say: pinsAreHis},
	"PUT /api/v1/threads/{thread}/project":       {who: onlyTheOwner, say: filingIsHis},
	"PUT /api/v1/threads/{thread}/topic":         {who: onlyTheOwner, say: topicsAreHis},
	"DELETE /api/v1/threads/{thread}/topic":      {who: onlyTheOwner, say: topicsAreHis},
	"POST /api/v1/topics/{topic}/merge":          {who: onlyTheOwner, say: topicsAreHis},
	"POST /api/v1/topics/changes/{change}/undo":  {who: onlyTheOwner, say: topicsAreHis},
	"POST /api/v1/routes/{route}/pick":           {who: onlyTheOwner, say: say.Later("只有本人能选")},
	"POST /api/v1/routes/{route}/move":           {who: onlyTheOwner, say: say.Later("只有本人能改")},
	"POST /api/v1/missions/{goal}/wait":          {who: onlyTheOwner},
	"POST /api/v1/missions/{goal}/answer":        {who: onlyTheOwner},
	"POST /api/v1/missions/{goal}/cancel-wait":   {who: onlyTheOwner},
	"POST /api/v1/missions/{goal}/workspace":     {who: onlyTheOwner},
	"POST /api/v1/missions/{goal}/pursuit":       {who: onlyTheOwner},
	"POST /api/v1/missions/{goal}/threads":       {who: onlyTheOwner},
	"POST /api/v1/missions/{goal}/review/{item}": {who: onlyTheOwner},
	"POST /api/v1/plans/{id}":                    {who: theOwnersHand},
	"POST /api/v1/plan-review":                   {who: anybody, why: "only through an active, writable capability, for that snapshot and discussion alone"},
	"POST /api/v1/results/{result}":              {who: onlyTheOwner},
	"POST /api/v1/triggers":                      {who: theOwnersHand, say: schedulesAreHis},
	"PATCH /api/v1/triggers/{schedule}":          {who: theOwnersHand, say: schedulesAreHis},
	"PUT /api/v1/triggers/{schedule}":            {who: theOwnersHand, say: schedulesAreHis},
	"PUT /api/v1/triggers/paused":                {who: theOwnersHand, say: schedulesAreHis},
	"DELETE /api/v1/triggers/{schedule}":         {who: theOwnersHand, say: schedulesAreHis},
	"POST /api/v1/triggers/{schedule}/fire":      {who: theOwnersHand, say: schedulesAreHis},
	"POST /api/v1/triggers/{schedule}/resume":    {who: theOwnersHand, say: schedulesAreHis},

	// how Alex itself is set up. For the default permission see configHandlers.
	"PATCH /api/v1/config":                          {who: ownerFromAfar, say: settingsAreHis},
	"PUT /api/v1/config":                            {who: ownerFromAfar, say: settingsAreHis},
	"POST /api/v1/nodes/pair":                       {who: ownerFromAfar},
	"POST /api/v1/nodes/pair/tokens":                {who: ownerFromAfar},
	"PATCH /api/v1/nodes/{device}":                  {who: ownerFromAfar},
	"PUT /api/v1/nodes/{device}":                    {who: ownerFromAfar},
	"DELETE /api/v1/nodes/{device}":                 {who: ownerFromAfar},
	"POST /api/v1/nodes/{device}/refresh-catalog":   {who: ownerFromAfar},
	"POST /api/v1/nodes/{device}/upgrade":           {who: ownerSettingsPage},
	"POST /api/v1/nodes/{device}/restart":           {who: ownerSettingsPage},
	"POST /api/v1/nodes/{device}/sessions":          {who: ownerSettingsPage},
	"POST /api/v1/nodes/{device}/sessions/filing":   {who: ownerSettingsPage},
	"PUT /api/v1/tiers/{tier}":                      {who: ownerFromAfar},
	"PATCH /api/v1/tiers/{tier}":                    {who: ownerFromAfar},
	"PATCH /api/v1/tiers/choices":                   {who: ownerFromAfar},
	"PUT /api/v1/classifier":                        {who: ownerFromAfar},
	"POST /api/v1/classifier/{candidate}/try":       {who: ownerFromAfar},
	"PATCH /api/v1/budget":                          {who: ownerFromAfar},
	"POST /api/v1/budget/resume":                    {who: ownerFromAfar},
	"POST /api/v1/rsi/review":                       {who: ownerSettingsPage},
	"POST /api/v1/rsi/patrol":                       {who: ownerFromAfar},
	"POST /api/v1/rsi/proposals/{proposal}/resolve": {who: ownerFromAfar},
	"POST /api/v1/backup/litestream/config":         {who: ownerFromAfar},
	"POST /api/v1/principals":                       {who: ownerFromAfar},
	"PUT /api/v1/channels/feishu/config":            {who: ownerFromAfar, say: feishuIsHis},
	"PATCH /api/v1/channels/feishu/config":          {who: ownerFromAfar, say: feishuIsHis},
	"DELETE /api/v1/channels/feishu/config":         {who: ownerFromAfar, say: feishuIsHis},
	"POST /api/v1/channels/feishu/register/start":   {who: ownerFromAfar, say: feishuIsHis},
	"POST /api/v1/channels/feishu/register/{scan}":  {who: ownerFromAfar, say: feishuIsHis}, // it stores the credentials once they are there
	"POST /api/v1/channels/feishu/personal":         {who: theOwnersHand, say: feishuIsHis},
	"POST /api/v1/channels/feishu/test":             {who: ownerFromAfar, say: feishuIsHis},
	"POST /api/v1/channels/feishu/test-message":     {who: ownerFromAfar, say: feishuIsHis},
	"POST /api/v1/channels/feishu/start":            {who: ownerFromAfar, say: feishuIsHis},
	"POST /api/v1/channels/feishu/stop":             {who: ownerFromAfar, say: feishuIsHis},
	"POST /api/v1/channels/feishu/webhook":          {who: ownerFromAfar, say: feishuIsHis}, // a made-up message, for trying things out. Feishu itself comes over its own connection
	"POST /api/v1/channels/feishu/recall":           {who: ownerFromAfar, say: feishuIsHis},

	// what belongs to whoever began it
	"POST /api/v1/approvals/{approval}/resolve":      {who: theOwnersPage, say: approvalIsHis},
	"POST /api/v1/choices/{choice}/pick":             {who: theOwnersPage, say: choiceIsHis},
	"POST /api/v1/choices/{choice}/dismiss":          {who: theOwnersPage, say: choiceIsHis},
	"POST /api/v1/missions/{goal}/revise":            {who: whoseItIs, say: notYourGoal},
	"PATCH /api/v1/threads/{thread}":                 {who: whoseItIs, say: threadIsHis},
	"POST /api/v1/threads/{thread}/interrupt":        {who: whoseItIs, say: threadIsHis},
	"POST /api/v1/threads/{thread}/detach":           {who: whoseItIs, say: threadIsHis},
	"POST /api/v1/sessions/{session}/detach":         {who: whoseItIs, say: threadIsHis}, // also the device it is on, see fromItsDevice
	"POST /api/v1/sessions/{session}/handback":       {who: whoseItIs, say: threadIsHis},
	"POST /api/v1/terminals":                         {who: ownerSettingsPage, say: terminalIsHis}, // a command line on a device
	"POST /api/v1/terminals/{terminal}/open":         {who: ownerSettingsPage, say: terminalIsHis},
	"PUT /api/v1/terminals/{terminal}":               {who: ownerSettingsPage, say: terminalIsHis},
	"POST /api/v1/threads/{thread}/takeover":         {who: ownerSettingsPage, say: terminalIsHis},
	"POST /api/v1/threads/{thread}/browser":          {who: ownerSettingsPage, say: browserIsHis}, // signed in as he is
	"POST /api/v1/threads/{thread}/browser/import":   {who: ownerSettingsPage, say: browserIsHis}, // bring his own sign-ins over
	"POST /api/v1/devices/{device}/browser":          {who: ownerSettingsPage, say: browserIsHis},
	"POST /api/v1/devices/{device}/browser/import":   {who: ownerSettingsPage, say: browserIsHis},
	"POST /api/v1/nodes/{node}/desktop":              {who: ownerSettingsPage, say: desktopIsHis}, // everything that he sees and can do there
	"POST /api/v1/nodes/{node}/desktop/setup":        {who: ownerSettingsPage, say: desktopIsHis},
	"POST /api/v1/nodes/{node}/consents":             {who: ownerSettingsPage, say: consentIsHis}, // it opens windows on that device
	"POST /api/v1/terminals/{terminal}/end":          {who: ownerSettingsPage, say: terminalIsHis},
	"POST /api/v1/sessions/{session}/undo":           {who: whoseItIs, say: threadIsHis},
	"POST /api/v1/sessions/{session}/worktree/merge": {who: whoseItIs, say: threadIsHis},
	"POST /api/v1/sessions/{session}/worktree/clean": {who: whoseItIs, say: threadIsHis},
	"POST /api/v1/followups/{words}/resend":          {who: whoseItIs, say: wordsAreHis},
	"POST /api/v1/followups/{words}/now":             {who: whoseItIs, say: wordsAreHis},
	"POST /api/v1/followups/{id}/stop-next/{turn}":   {who: ownerSettingsPage, say: wordsAreHis},
	"POST /api/v1/followups/{words}/apart":           {who: whoseItIs, say: wordsAreHis},
	"DELETE /api/v1/followups/{words}":               {who: whoseItIs, say: wordsAreHis},
	"DELETE /api/v1/threads/{thread}/wait/{turn}":    {who: whoseItIs, say: threadIsHis},

	// what anybody may say to Alex
	"POST /api/v1/chat/send":                {who: whoeverSpeaks},
	"POST /api/v1/intake/send":              {who: whoeverSpeaks},
	"POST /api/v1/missions/{goal}/instruct": {who: whoeverSpeaks}, // naming another goal in it, or starting the goal again, takes what revise takes

	"POST /api/v1/missions":            {who: anybody, why: "a new goal, signed with the name of whoever sets it; only the owner ties it to a project or conversation"},
	"POST /api/v1/assets":              {who: anybody, why: "a new file under a number of its own; it replaces nothing and starts nothing"},
	"POST /api/v1/nodes/pair/exchange": {who: anybody, why: "a device that is not known yet: the one-time pairing code in the body is its proof"},
	"/mcp":                             {who: anybody, why: "answers every request with a refusal; models come over their device's connection"},
	"/mcp/":                            {who: anybody, why: "as /mcp"},
}

// Reading is covered by the policy. For writes the handler checks owner-only
// actions, while letsTool checks the named goal or task before dispatch.
var toolDoors = func() map[string]door {
	out := make(map[string]door)
	for _, tool := range protocol.Builtins() {
		switch tool.Who {
		case protocol.ToolOwner:
			out[tool.Name] = door{who: onlyTheOwner}
		case protocol.GoalOwner:
			out[tool.Name] = door{who: whoseItIs, about: "goal", say: notYourGoal}
		case protocol.TaskOwner:
			out[tool.Name] = door{who: whoseItIs, about: "task", say: notYourGoal}
		case protocol.ToolSpeaker:
			out[tool.Name] = door{who: whoeverSpeaks}
		case protocol.ToolAnyone:
			out[tool.Name] = door{who: anybody, why: tool.Why}
		}
	}
	return out
}()

// thing is something of somebody's, by what a path calls it.
type thing struct{ kind, id string }

type reach int

const (
	nothing reach = iota
	looks
	changes
)

// may is how far somebody can go with something. What the owner or Alex began is
// the owner's, and so is what earlier versions did not write down whose it is.
// Others can change what they began themselves and look at the rest.
func may(ctx context.Context, h *Hub, by speaker, it thing) reach {
	if by.Name == theOwner {
		return changes
	}
	var whose string
	var err error
	switch it.kind {
	case "goal": // whoever set it last
		_, revs, e := h.store.GetMission(ctx, domain.MissionID(it.id))
		if err = e; len(revs) > 0 {
			whose = revs[len(revs)-1].AuthorID
		}
	case "task": // Alex keeps the list of steps itself
		if by.Name == itself {
			return changes
		}
		mid, e := h.store.TaskMission(ctx, domain.TaskID(it.id))
		if err = e; err == nil {
			return may(ctx, h, by, thing{"goal", string(mid)})
		}
	case "thread":
		whose, err = h.store.ThreadBegunBy(ctx, domain.ThreadID(it.id), theOwner, itself)
	case "session":
		sess, e := h.store.GetSession(ctx, domain.SessionID(it.id))
		if err = e; err == nil {
			return may(ctx, h, by, thing{"thread", string(sess.ThreadID)})
		}
	case "words":
		f, e := h.store.FollowupBy(ctx, it.id, "")
		if err = e; err == nil {
			whose = unpack(f).by.Name
		}
	case "message":
		whose, err = h.store.SaidBy(ctx, domain.MessageID(it.id))
	case "choice": // only he is asked, and whoever else answers could be the very model that asks
		return looks
	case "approval":
		// Alex's own tools ask for what is the owner's. And whoever shows no token
		// could be the very model that asks.
		tid, e := h.store.ApprovalThread(ctx, domain.ApprovalID(it.id))
		if err = e; isToolAsk(domain.ApprovalID(it.id)) || !by.Token {
			return looks
		} else if err == nil {
			return may(ctx, h, by, thing{"thread", string(tid)})
		}
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return changes // there is no such thing, which the handler has words for
	case err != nil:
		return nothing
	case whose != "" && whose == by.Name:
		return changes
	}
	return looks
}

var doorways = sync.OnceValue(func() *http.ServeMux {
	mux := http.NewServeMux()
	for pattern := range doors {
		mux.HandleFunc(pattern, http.NotFound)
	}
	return mux
})

func doorFor(method, path string) (pattern string, d door, listed bool) {
	_, pattern = doorways().Handler(&http.Request{Method: method, URL: &url.URL{Path: path}})
	d, listed = doors[pattern]
	return pattern, d, listed
}

// thingIn is the thing a request is about, by the first {…} of its door.
func thingIn(pattern, path string) thing {
	_, pattern, _ = strings.Cut(pattern, " ")
	at := strings.Split(path, "/")
	for i, part := range strings.Split(pattern, "/") {
		if strings.HasPrefix(part, "{") && i < len(at) {
			return thing{strings.Trim(part, "{}"), at[i]}
		}
	}
	return thing{}
}

// Handler takes every request to the Hub.
func (h *Hub) Handler() http.Handler {
	return squeezed(securityMiddleware(h, h.bus.stamped(routes(h))))
}

// atTheDoor refuses a request that whoever sends it may not make.
func atTheDoor(h *Hub, w http.ResponseWriter, r *http.Request) bool {
	if isRemoteReadRequest(r) {
		return true
	}
	// Handlers take their paths apart after decoding, and some skip a slash too
	// many. So this decodes first as well, and takes no such paths.
	pattern, d, listed := doorFor(r.Method, r.URL.Path)
	if !listed || strings.TrimSuffix(r.URL.Path, "/") != path.Clean(r.URL.Path) {
		deviceLog.Printf("refused %s %q: nobody has said who may do that, see doors.go", r.Method, r.URL.Path)
		http.Error(w, say.T("%s %s 没有执行：Alex 没有这个接口，或者还没有登记谁能用它（internal/hub/doors.go）", r.Method, r.URL.Path), http.StatusMethodNotAllowed)
		return false
	}
	// An agent uses the browser in which the owner has signed in, here as well perhaps.
	if r.Method != http.MethodGet && r.Method != http.MethodHead && strings.Contains(r.UserAgent(), protocol.BrowserMark) {
		http.Error(w, say.T("在 Alex 的浏览器里打开 Alex 只能看。要改什么，请用你自己的浏览器"), http.StatusForbidden)
		return false
	}
	if d.lets(r.Context(), h, r, thingIn(pattern, r.URL.Path)) {
		return true
	}
	why := say.T(cmp.Or(d.say, ownerOnly))
	if d.who == theOwnersHand && calledByExecutor(r) {
		why = say.T("定时只能由本人定，这个命令没有生效。本人刚说了要定的话，请用 %s 的 schedule；要停用，用它的 cancel_schedule", ownerRequestTool)
	}
	http.Error(w, why, http.StatusForbidden)
	return false
}

func (d door) lets(ctx context.Context, h *Hub, r *http.Request, it thing) bool {
	switch d.who {
	case ownerSettingsPage:
		return byHisHand(h, r)
	case theOwnersPage:
		// The local browser and a tool run under the same OS account.
		// Use the same device provenance check as for delegated work.
		if onHisPage(h, r) {
			return byHisHand(h, r)
		}
		by := whoSends(h, r)
		return by.Name != theOwner && may(ctx, h, by, it) == changes
	case onlyTheOwner:
		return h.ownerWorkspace(r)
	case theOwnersHand:
		return h.ownerWorkspace(r) && !calledByExecutor(r)
	case ownerFromAfar:
		return h.ownerWorkspace(r) || ownersToken(h, r)
	case whoseItIs:
		return may(ctx, h, whoSends(h, r), it) == changes || ownersToken(h, r)
	case whoeverSpeaks, anybody:
		return true
	}
	return false
}

// ownersToken tells whether a request carries the token of a registered owner. No
// model can have that. Without one, being on this machine proves nothing: every
// executor is. Where one is registered, only the request that shows it gets here.
func ownersToken(h *Hub, r *http.Request) bool {
	p, err := h.ResolveRequestPrincipal(r.Context(), r)
	return err == nil && p.Role == RoleOwner && p.TokenHash != ""
}

// fromTheCommandLine is what the alex command says about itself.
const fromTheCommandLine = "X-Alex-Cli"

// onHisPage is asked where a model could give itself more rights: approvals and
// the default permission. It can call the alex command, so that is not enough.
func onHisPage(h *Hub, r *http.Request) bool {
	if r.Header.Get(fromTheCommandLine) != "" {
		return false
	}
	if h.ownerBrowserRequest(r) {
		return true
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && origin.Host != "" && strings.EqualFold(origin.Host, r.Host) && r.Header.Get("X-Alex-Web") == "1" && ownersToken(h, r)
}

// byHisHand is the most that can be said of a request: it comes from his page, and surely
// no executor on this machine passes for that.
func byHisHand(h *Hub, r *http.Request) bool {
	if !onHisPage(h, r) {
		return false
	}
	executor, known := madeByExecutor(r)
	return known && !executor
}

var errPermissionIsHis = say.Errorf("默认权限只有本人能改，请在网页的设置里改")

// errWider is what widens says: a sentence brings no more room with it than the
// owner has given, unless he says it on his page.
var errWider = feishu.RefusalError(say.Later("放宽权限只能在网页上选：新对话看设置，已有的对话看它的输入框旁边"))

// errHisWords is for a sentence that never went out and comes again under its
// number from somebody else.
var errHisWords = feishu.RefusalError(wordsAreHis)

// notTaken is the status of a sentence that Alex did not take in.
func notTaken(err error) int {
	if errors.Is(err, errWider) || errors.Is(err, errHisWords) {
		return http.StatusForbidden
	}
	return http.StatusBadRequest
}

// letsTool refuses a tool in a turn that works for somebody who may not do that.
func letsTool(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, tool string, args json.RawMessage) error {
	if b, ok := protocol.LookupBuiltin(tool); ok && b.Tier == protocol.TierRead {
		return nil
	}
	d, listed := toolDoors[tool]
	if !listed {
		deviceLog.Printf("refused the tool %q: nobody has said who may use it, see doors.go", tool)
		return say.Errorf("工具 %s 没有执行：还没有登记谁能用它（internal/hub/doors.go）", tool)
	}
	if d.who != whoseItIs || h == nil {
		return nil
	}
	var in struct {
		Mission string `json:"mission_id"`
		Task    string `json:"task_id"`
	}
	_ = json.Unmarshal(args, &in)
	it := thing{"goal", cmp.Or(in.Mission, string(th.MissionID))}
	if d.about == "task" {
		it = thing{"task", in.Task}
	}
	if by := worksFor(ctx, h, sess); may(ctx, h, by, it) != changes {
		return say.Errorf(cmp.Or(by.unsure, d.say))
	}
	return nil
}

// signs is the name a model writes under.
func signs(ctx context.Context, h *Hub, sess domain.Session) string {
	if h == nil {
		return string(sess.ID)
	}
	return cmp.Or(worksFor(ctx, h, sess).Name, string(sess.ID))
}

// trustOf is what a model writes down counts as later on. Only a turn of the
// owner's, or a step of Alex's for him, adds to what Alex knows from him.
func trustOf(ctx context.Context, h *Hub, sess domain.Session) string {
	if h != nil {
		if by := worksFor(ctx, h, sess); by.Name != theOwner && by.Name != itself {
			return "external"
		}
	}
	return domain.TrustDomainOwner
}
