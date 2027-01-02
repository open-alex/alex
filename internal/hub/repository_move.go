package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// goToRepositoryTool is how an executor goes on where the repository is that the
// owner talks about, once it finds that this device does not have it. Which one
// he means is for the executor to tell, which device has it is on record.
const goToRepositoryTool = protocol.GoToRepositoryTool

// going is where a turn goes on after it has ended here.
type going struct {
	Command   string                // the turn that asked for it
	Copy      *protocol.WorkdirInfo // probed before the turn ends: its device cannot answer another RPC on its event loop
	Check     string                // what to check first when the work it waited for was done already
	Node, Dir string
	Closed    string // where the repository is, if the owner has not opened that folder to Alex
	domain.ModelCandidate
	Why string
}

func goingKey(id domain.SessionID) string { return "going:" + string(id) }

// Until the executor ends its turn successfully, the copy it asked for
// does not exist yet. Neither the session's CWD nor its checkpoint is a
// safe place to resume that command. A later request has its own command.
func pendingCopy(ctx context.Context, h *Hub, id domain.SessionID, command string) bool {
	raw, err := h.store.GetSystemState(ctx, goingKey(id))
	if errors.Is(err, sql.ErrNoRows) || err == nil && raw == "" {
		return false
	}
	var to going
	return err != nil || json.Unmarshal([]byte(raw), &to) != nil || to.Command == command && to.Copy != nil
}

// A request to switch devices and one to start in a copy must not displace
// one another. The next turn can still ask for the other switch.
func (to going) keep(ctx context.Context, h *Hub, id domain.SessionID) error {
	key := goingKey(id)
	ctx, release := once(ctx, h, key)
	defer release()
	raw, err := h.store.GetSystemState(ctx, key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var prior going
	if json.Unmarshal([]byte(raw), &prior) == nil && prior.Command == to.Command {
		return say.Errorf("这一轮已经安排了切换工作目录。不要改文件，先结束这一轮。")
	}
	kept, _ := json.Marshal(to)
	return h.store.SetSystemState(ctx, key, string(kept))
}

func goToRepository(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, raw json.RawMessage) (any, error) {
	var in struct {
		Name   string `json:"name"`
		Device string `json:"device"`
	}
	_ = json.Unmarshal(raw, &in)
	name, device := strings.TrimSpace(in.Name), strings.TrimSpace(in.Device)
	if name == "" && device == "" {
		return nil, say.Errorf("请用 name 写明是哪个仓库")
	}
	turn, err := h.store.SpokenTurn(ctx, sess.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if turn.Entry == "" || !h.localProfileAllowed(ctx, th) {
		return nil, errNotOwner
	}
	if out, err := spareHere(ctx, h, sess, th, name, device); out != nil || err != nil {
		return out, err
	}
	at, name, why, err := whereTo(ctx, h, sess, name, device)
	if err != nil {
		return nil, err
	}
	if err := goalLetsGo(ctx, h, sess, th, name, deviceNames(at)); err != nil {
		return nil, err
	}
	brought, err := bringAlong(ctx, h, sess)
	if err != nil {
		return nil, err
	}
	to, err := whoGoesOn(ctx, h, sess, at, device == "")
	if err != nil {
		return nil, say.Errorf("「%s」在 %s 上，但是换不过去：%s 如实告诉本人", name, deviceNames(at), failureReason(ctx, h, err))
	}
	switch _, err = h.store.ClaimOwnerRequest(ctx, turn.Message, goToRepositoryTool); {
	case errors.Is(err, store.ErrOwnerRequestDone), errors.Is(err, store.ErrOwnerRequestOpen):
		return nil, say.Errorf("这句话已经换过一次设备，不能再换。能在这里做就做，做不了就如实告诉本人")
	case err != nil:
		return nil, err
	}
	to.Command, to.Why, to.Check = turn.Command, why(to.Node), brought
	if err = to.keep(ctx, h, sess.ID); err == nil {
		err = h.store.FinishOwnerRequest(ctx, turn.Message, goToRepositoryTool, store.OwnerRequest{Receipt: to.Why})
	}
	if err != nil {
		return nil, errors.Join(err, h.store.ReleaseOwnerRequest(ctx, turn.Message, goToRepositoryTool))
	}
	return map[string]string{"device": to.Node, "note": "你这一轮一结束，Alex 就在 " + to.Node + " 上接着做本人这句话，说过的都带过去。现在只用一句话告诉本人换到了哪台，然后结束，不要在这里回答，也不要让他授权。"}, nil
}

// goalLetsGo tells why a conversation cannot leave its device. What a goal has
// made is checked and committed where it lies, so it stays there. A mission that
// only came about because something was put off holds nothing back by itself.
func goalLetsGo(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, name, at string) error {
	if th.MissionID == "" {
		return nil
	}
	_, revs, err := h.store.GetMission(ctx, th.MissionID)
	if err != nil {
		return err
	}
	c, err := h.store.Control(ctx, th.MissionID)
	if err != nil {
		return err
	}
	h.mu.Lock()
	_, step := h.missionInFlight[sess.ID]
	h.mu.Unlock()
	if step || len(revs) == 0 || !onlyPutOff(ctx, h, c, th.MissionID, revs[len(revs)-1].Goal) {
		return say.Errorf("「%s」在 %s 上，不过这个对话在做一件事项，不能换设备。告诉本人到那台设备上另开一个对话", name, at)
	}
	if left := c.Leftover(); left != "" {
		there := sess.NodeID
		if c.Uncommitted.Open() {
			there = c.Uncommitted.Node
		}
		return say.Errorf("「%s」在 %s 上，不过这个对话在 %s 上%s。先收好尾，再换设备", name, at, nameOfDevice(ctx, h, there), left)
	}
	if c.Job != nil && !allDone(c) {
		return say.Errorf("「%s」在 %s 上，不过这个对话的改动还在检查。等它查完，再换设备", name, at)
	}
	// What it waits for goes on wherever the conversation is by then, except in a
	// project that is bound to its folder.
	switch wait, err := toCome(ctx, h, th.MissionID, c); {
	case err != nil:
		return err
	case wait != "" && c.Node != "":
		return say.Errorf("「%s」在 %s 上，不过这个对话还在等一件事，等到了要在 %s 上接着做。等到了，或者本人取消了等待，再换设备", name, at, nameOfDevice(ctx, h, c.Node))
	}
	return nil
}

// whereTo finds the places a turn may go on at, what the owner calls them, and
// why it goes there. A device by itself is one the conversation was on before.
func whereTo(ctx context.Context, h *Hub, sess domain.Session, name, device string) (at []repoLocation, called string, why func(to string) string, err error) {
	why = func(to string) string {
		return say.T("「%s」不在 %s 上，改到有它的 %s 接着做", called, nameOfDevice(ctx, h, sess.NodeID), to)
	}
	var only domain.Node
	if device != "" {
		if only, err = h.store.GetNode(ctx, deviceCalled(ctx, h, device)); err != nil {
			return nil, "", why, say.Errorf("没有叫「%s」的设备", device)
		}
		if only.ID == sess.NodeID {
			return nil, "", why, say.Errorf("你就在 %s 上，直接做，不用换", only.Name)
		}
		why = func(to string) string { return say.T("要用的文件在 %s 上，换过去接着做", to) }
		// A named, approved spare does not need an entry in the device's
		// repository inventory. Prepare it only after the current turn syncs.
		fits := func(s spareRepo) bool { return s.Remote != "" && slices.Contains(s.Nodes, only.ID) }
		var s spareRepo
		ok := false
		if name != "" {
			if s, ok, err = spareNamed(ctx, h, name, fits); err != nil {
				return nil, "", why, err
			}
		} else if w, found := spareWorkAt(ctx, h, sess.NodeID, sess.CWD); found {
			s, ok = spareCalled(ctx, h, func(s spareRepo) bool { return fits(s) && w.matches(s) })
		}
		if ok {
			return []repoLocation{{Node: only.ID, Name: only.Name, RepositoryIdentity: protocol.RepositoryIdentity{Remote: s.Remote}}}, s.Name, why, nil
		}
		if name == "" {
			was, err := whereItWas(ctx, h, sess, only)
			return []repoLocation{was}, cmp.Or(given(was.Path), only.Name), why, err
		}
	}
	repos, err := findRepository(ctx, h, name)
	if err != nil {
		return nil, "", why, err
	}
	if called = name; len(repos) > 0 && (name == repos[0].ID || strings.Contains(name, "/")) {
		called = repos[0].Name // the owner reads it
	}
	if only.ID != "" {
		for i := range repos {
			repos[i].Locations = slices.DeleteFunc(slices.Clone(repos[i].Locations), func(c repoLocation) bool { return c.Node != only.ID })
		}
		if repos = slices.DeleteFunc(repos, func(r repoCalled) bool { return len(r.Locations) == 0 }); len(repos) == 0 {
			return nil, "", why, say.Errorf("%s 上没有叫「%s」的仓库", only.Name, called)
		}
	}
	at, err = theOneElsewhere(h, sess, called, repos)
	return at, called, why, err
}

// findRepository looks in the owner's list. Where that names no device that is
// online, it asks those that are: the list may be older than the repository.
func findRepository(ctx context.Context, h *Hub, name string) ([]repoCalled, error) {
	is := func(other string) bool {
		return strings.EqualFold(other, name) || strings.HasSuffix(strings.ToLower(other), "/"+strings.ToLower(name))
	}
	s, err := onPresentDevices(ctx, h)
	if err != nil {
		return nil, err
	}
	known := reposCalled(ctx, h, s, is)
	if online, _ := whoHasIt(h, known); len(online) > 0 {
		return known, nil
	}
	if s, err = scanOnline(ctx, h, s); err != nil {
		return nil, err
	}
	found := reposCalled(ctx, h, s, is)
	if len(found) == 0 {
		found = known
	}
	if len(found) == 0 {
		for _, row := range s.Nodes {
			if row.Data.Problem != "" {
				return nil, say.Errorf("没有找到叫「%s」的仓库，不过 %s 没能查：%s。如实告诉本人", name, row.Name, row.Data.Problem)
			}
		}
	}
	return found, nil
}

// scanOnline asks every device that is online for its repositories. Only a first
// list is kept: the owner decides what goes into the one he has.
func scanOnline(ctx context.Context, h *Hub, s repositoryState) (repositoryState, error) {
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return s, err
	}
	var ids []domain.NodeID
	for _, n := range nodes {
		if h.nodes.IsOnline(n.ID) {
			ids = append(ids, n.ID)
		}
	}
	if len(ids) == 0 {
		return s, say.Errorf("没有可用的在线设备")
	}
	if len(s.Nodes) > 0 {
		return h.discover(ctx, repositoryState{}, ids, false)
	}
	if s, err = h.discover(ctx, s, ids, false); err == nil {
		err = h.saveRepoState(ctx, &s)
	}
	return s, err
}

// theOneElsewhere are the copies of the repository on other devices, or what the
// executor has to know if it cannot go there.
func theOneElsewhere(h *Hub, sess domain.Session, name string, repos []repoCalled) ([]repoLocation, error) {
	online, away := whoHasIt(h, repos)
	var choices, ids []string
	for _, r := range repos {
		at, _ := whoHasIt(h, []repoCalled{r})
		if len(at) == 0 || at[0].DiscoveryOnly != online[0].DiscoveryOnly || slices.Contains(ids, r.ID) {
			continue
		}
		ids = append(ids, r.ID)
		remote := r.Remote
		if remote == "" {
			remote = "没有远端"
		}
		choices = append(choices, "id "+r.ID+"（"+remote+"，在 "+deviceNames(at)+"）")
	}
	here := slices.IndexFunc(online, func(c repoLocation) bool { return c.Node == sess.NodeID })
	switch {
	case len(repos) == 0:
		return nil, say.Errorf("在线的设备上都没有叫「%s」的仓库。告诉本人没有找到，问清楚在哪台设备的哪个目录", name)
	case len(online) == 0:
		return nil, say.Errorf("「%s」只在 %s 上，它现在不在线。告诉本人要等它连上，不要让他去授权", name, deviceNames(away))
	case len(ids) > 1:
		return nil, say.Errorf("有 %d 个不同的仓库都叫「%s」：%s。按本人的话挑一个，用它的 id 作 name 再调一次。分不清就问本人", len(ids), name, strings.Join(choices, "；"))
	case here >= 0 && online[here].DiscoveryOnly:
		return nil, say.Errorf("「%s」就在这台设备的 %s，不用换。不过只是发现了它，本人没有授权在那里执行：先问他同不同意，同意了再进去", name, online[here].Path)
	case here >= 0:
		if others := slices.DeleteFunc(slices.Clone(online), func(c repoLocation) bool { return c.Node == sess.NodeID }); len(others) > 0 {
			return nil, say.Errorf("「%s」就在这台设备的 %s，直接到那里做，不用换。只有要用 %s 上那份里没提交的改动时，才用 device 写明换过去", name, online[here].Path, deviceNames(others))
		}
		return nil, say.Errorf("「%s」就在这台设备的 %s，直接到那里做，不用换", name, online[here].Path)
	}
	return online, nil
}

// whoGoesOn picks one of the devices, with the same executor if it can.
func whoGoesOn(ctx context.Context, h *Hub, sess domain.Session, at []repoLocation, spares bool) (going, error) {
	among, copies := spots{}, map[domain.NodeID]repoLocation{}
	for _, c := range at {
		if _, ok := among[c.Node]; !ok {
			s := spot{dir: c.Path}
			if c.Path == "" && c.Remote != "" {
				repo, ok := spareCalled(ctx, h, func(r spareRepo) bool { return r.Remote == c.Remote && slices.Contains(r.Nodes, c.Node) })
				if !ok {
					return going{}, say.Errorf("这台设备未获准接手仓库")
				}
				s.spare = &repo
			}
			if c.DiscoveryOnly { // it has to ask before it works in there
				s.dir = "."
			}
			among[c.Node], copies[c.Node] = s, c
		}
	}
	if spares && len(at) > 0 && !at[0].DiscoveryOnly {
		if s, ok := spareCalled(ctx, h, func(s spareRepo) bool { return s.ID == at[0].ID(at[0].Node) }); ok {
			for _, n := range s.ready(ctx, h) {
				if !among.has(n) {
					among[n] = spot{spare: &s}
				}
			}
		}
	}
	h.mu.Lock()
	labels := h.turnPrompt[sess.ID].labels
	h.mu.Unlock()
	runs := domain.ModelCandidate{Harness: sess.Harness}
	node, err := h.nodes.SelectNode(ctx, defaultNode(ctx, h, "", sess.Harness, among), sess.Harness, labels, among)
	if err != nil && sess.Tier != "" {
		node, runs, _, err = h.resolveTierCandidate(ctx, sess.Tier, "", "", labels, domain.Session{}, among)
	}
	if runs.Harness == sess.Harness {
		runs.Model, runs.Effort = sess.Model, sess.Effort
	}
	if s := among[node.ID].spare; s != nil && err == nil {
		// A verified handoff opens on dispatch, after the old turn ends.
		// Opening it now as well would fetch twice and race turn finalization.
		if len(spareWorks(ctx, h, func(w spareWork) bool {
			return w.Thread == sess.ThreadID && w.Repository == s.ID && w.Node == sess.NodeID && w.Handoff != ""
		})) > 0 {
			return going{Node: node.Name, ModelCandidate: runs}, nil
		}
		w, e := s.open(ctx, h, node.ID, sess.ThreadID)
		if e != nil {
			if _, pinned := errors.AsType[spareHandoffError](e); pinned || !spares {
				return going{}, e
			}
			if e = s.failed(ctx, h, node.ID, e); e != nil {
				return going{}, e
			}
			return whoGoesOn(ctx, h, sess, at, false)
		}
		among[node.ID] = spot{dir: w.Dir}
	}
	to := going{Node: node.Name, Dir: among[node.ID].dir, ModelCandidate: runs}
	if c := copies[node.ID]; c.DiscoveryOnly {
		to.Closed = c.Path
	}
	return to, err
}

// goesElsewhere reports whether a turn that has ended goes on elsewhere, because its
// executor asked for that.
func goesElsewhere(ctx context.Context, h *Hub, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session, command string, input turnInput) bool {
	raw, err := h.store.GetSystemState(ctx, goingKey(sess.ID))
	if err != nil || raw == "" {
		return false
	}
	_ = h.store.SetSystemState(ctx, goingKey(sess.ID), "")
	var to going
	if json.Unmarshal([]byte(raw), &to) != nil || to.Command != command || ev.EventType != protocol.EventSessionCompleted {
		return false
	}
	err = say.Errorf("Alex 中途重启过。再说一次就会重新安排")
	if to.Closed != "" {
		input.modelPrompt += "\n\n[仓库目录] 要去的仓库在 " + to.Node + " 的 " + to.Closed + "，不过只是发现了它，本人没有授权在那里执行。先问他同不同意，同意了再进去。"
	}
	var changed struct {
		Files []protocol.TurnFile `json:"files"`
	}
	if to.Copy != nil && (json.Unmarshal(ev.Payload, &changed) != nil || len(changed.Files) > 0) {
		err = say.Errorf(copyTooLate)
	} else if th.MissionID != "" && leftChanges(ev.Payload) {
		err = say.Errorf("这一轮在 %s 上又改了文件，还没有提交。先收好尾，再换设备", nameOfDevice(ctx, h, sess.NodeID))
	} else if input.text != "" {
		if to.Check != "" {
			input.modelPrompt += "\n" + to.Check
		}
		err = handOn(ctx, h, th, asNarrowed(ctx, h, sess, input), input, to, false)
	}
	switch {
	case err == nil:
		return true
	case errors.Is(err, store.ErrStopped):
		_, _ = stoppedAtLimit(ctx, h, th, sess, ev)
	default:
		text := say.T("没有换到 %s 上：%s", to.Node, failureReason(ctx, h, err))
		if to.Copy != nil {
			text = say.T("没有切换到副本：%s", failureReason(ctx, h, err))
		}
		_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: text})
		h.feishuLive.addReceipt(sess.ID, text)
	}
	return false
}

// leftChanges tells whether a turn has changed files and not committed them. Where
// the device does not say what is committed, every file it changed counts.
func leftChanges(raw json.RawMessage) bool {
	var did struct {
		protocol.ProjectReport
		Changed []protocol.TurnFile `json:"files"`
	}
	if json.Unmarshal(raw, &did) != nil {
		return true
	}
	if did.Files != nil {
		return len(did.Files.Made) > 0
	}
	return len(did.Changed) > 0
}

// devicesFor tells an executor which device is which in a list that has only
// their ids.
func devicesFor(ctx context.Context, h *Hub, here domain.NodeID) map[string]string {
	out := map[string]string{}
	nodes, _ := h.store.ListNodes(ctx)
	for _, n := range nodes {
		switch {
		case n.ID == here:
			out[string(n.ID)] = n.Name + "，就是这台"
			var ready []string
			for _, s := range readyOn(ctx, h, here) {
				ready = uniqueAppend(ready, "「"+s.Name+"」（id "+s.ID+"）")
			}
			if len(ready) > 0 {
				out[string(n.ID)] += "。" + strings.Join(ready, "、") + "的代码在这台也备好了：用 " + goToRepositoryTool + "，name 写它的 id，不写 device，就在这里做，不用换设备"
			}
		case h.nodes.IsOnline(n.ID):
			out[string(n.ID)] = n.Name + "，在线，上面的仓库用 " + goToRepositoryTool + " 换过去做"
		default:
			out[string(n.ID)] = n.Name + "，不在线"
		}
	}
	return out
}
