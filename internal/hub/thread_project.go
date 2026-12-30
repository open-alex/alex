package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	mostProjects  = 20 // to choose from in one question
	recentTitles  = 6  // of each that say what it is about
	recentThreads = 40 // looked at again once there is another project, see fileRecent
)

// considerProject lists a conversation in the project that it is about, if that is
// all but certain, and returns the name of the one it is in. It changes nothing else: a
// conversation keeps its session, its directory and its goal. Going by what was said
// to choose where work is done once moved small talk into a repository.
//
// Only a classifier on this device is asked, as for topics.
func considerProject(ctx context.Context, h *Hub, id domain.ThreadID) string {
	return lookForProject(ctx, h, id).name
}

// projectFound is what came of it.
type projectFound struct {
	name  string          // of the project it is in
	moved []store.MovedIn // if that was found out just now, with the others about the same matter
	mute  bool            // the classifier said nothing
}

func lookForProject(ctx context.Context, h *Hub, id domain.ThreadID) (found projectFound) {
	th, err := h.store.GetThread(ctx, id)
	if err != nil {
		return found
	}
	latest, err := h.store.LatestSessions(ctx, []domain.Thread{th})
	if err != nil {
		return found
	}
	in, err := projectsOf(ctx, h, []domain.Thread{th}, latest)
	if err != nil {
		return found
	}
	if in[id] != nil {
		return projectFound{name: in[id].Name}
	}
	none, err := h.store.OfNoMatter(ctx, []domain.ThreadID{id})
	if err != nil || none[id] || !h.localProfileAllowed(ctx, th) {
		return found
	}
	projects := toChooseFrom(ctx, h)
	if len(projects) == 0 {
		return found
	}
	now, upto, ok := projectMaterial(ctx, h, th)
	if !ok {
		return found
	}
	hints, err := projectHints(ctx, h, projects, id)
	if err != nil {
		return found
	}
	var among strings.Builder
	for _, p := range projects {
		fmt.Fprintln(&among, p.ID, p.Name, p.Description)
	}
	if ok, err = h.store.AskForProject(ctx, id, upto, domain.ComputeHash(among.String())); err != nil || !ok {
		return found
	}
	v, ok := inPassing(ctx, h, decide.WhichProject(now, hints), onThisDevice, addressPatience)
	if found.mute = !ok; !ok || v.Sure < decide.SureOfProject {
		return found
	}
	for i, p := range projects {
		if v.Choice != fmt.Sprintf("P%d", i+1) {
			continue
		}
		was, err := h.store.FileInProject(ctx, id, store.Filed{Project: p.ID, By: store.FiledByAlex})
		if err != nil {
			return found
		}
		for _, one := range was {
			found.moved = append(found.moved, store.MovedIn{WasFiled: one, To: p.ID})
		}
		h.bus.Publish("thread.filed", map[string]any{"thread_id": id})
		found.name = p.Name
		return found
	}
	return found
}

func onThisDevice(one ClassifierCandidate) bool { return one.Reach == "here" }

// toChooseFrom has the projects that a conversation can be put in without the owner, or none
// if nobody here can tell what it is about.
func toChooseFrom(ctx context.Context, h *Hub) []store.Project {
	c := readClassifier(ctx, h)
	if !c.On || !containsCandidate(c.Candidates, onThisDevice) {
		return nil
	}
	projects, err := h.store.ListProjects(ctx)
	if err != nil || len(projects) > mostProjects {
		return nil
	}
	return projects
}

func containsCandidate(all []ClassifierCandidate, is func(ClassifierCandidate) bool) bool {
	for _, one := range all {
		if one.Endpoint != "" && is(one) {
			return true
		}
	}
	return false
}

// projectMaterial is what he said first, and what the last answer comes to. Upto tells
// one state of the conversation from another.
func projectMaterial(ctx context.Context, h *Hub, th domain.Thread) (m decide.Matter, upto string, ok bool) {
	msgs, err := h.store.ListMessages(ctx, th.ID, 100)
	if err != nil {
		return m, "", false
	}
	for _, one := range msgs {
		switch {
		case one.Recalled || one.SenderID == "handoff":
		case one.SenderType == "user" && m.First == "":
			m.First, upto = projectWords(cleanThreadTitle(one.Content)), string(one.ID)
		case one.SenderType == "assistant" && one.Content != "":
			m.Answer, upto = projectWords(conclusion(one.Content)), string(one.ID)
		}
	}
	m.Title = forClassifier(cleanThreadTitle(th.Title), 0)
	return m, upto, m.First != ""
}

func projectWords(text string) string {
	return bothEnds(strings.Join(strings.Fields(store.RedactAndBoundPreview(text, 1200)), " "), 200)
}

func projectHints(ctx context.Context, h *Hub, projects []store.Project, but domain.ThreadID) ([]decide.ProjectHint, error) {
	page, err := h.store.ListThreadPage(ctx, store.ThreadFilter{Limit: 200})
	if err != nil {
		return nil, err
	}
	latest, err := h.store.LatestSessions(ctx, page.Threads)
	if err != nil {
		return nil, err
	}
	in, err := projectsOf(ctx, h, page.Threads, latest)
	if err != nil {
		return nil, err
	}
	titles := map[string][]string{}
	for _, th := range page.Threads {
		// What was only guessed is no evidence for the next guess.
		if p := in[th.ID]; p != nil && p.By == "" && th.ID != but && len(titles[p.ID]) < recentTitles {
			titles[p.ID] = append(titles[p.ID], forClassifier(cleanThreadTitle(th.Title), 0))
		}
	}
	out := make([]decide.ProjectHint, 0, len(projects))
	for _, p := range projects {
		out = append(out, decide.ProjectHint{Name: forClassifier(p.Name, 0), About: projectWords(p.Description), Recent: titles[p.ID]})
	}
	return out, nil
}

const mostFiledBack = 500

// fileInProject is his own choice, and stays. An empty project keeps it out of all. Back
// takes such a choice back: it is what the answer to it said, and each is again where it
// was, for the same reason.
func fileInProject(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var to struct {
			Project *string          `json:"project"`
			Back    []store.WasFiled `json:"back"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&to) != nil || (to.Project == nil) == (len(to.Back) == 0) || len(to.Back) > mostFiledBack ||
			slices.ContainsFunc(to.Back, func(one store.WasFiled) bool {
				return one.By != "" && one.By != store.ByOwner.By && one.By != store.FiledByAlex || one.By == "" && one.Project != ""
			}) {
			http.Error(w, say.T("没有说归到哪个项目"), http.StatusBadRequest)
			return
		}
		id := domain.ThreadID(r.PathValue("thread"))
		was := []store.WasFiled{}
		var err error
		if to.Project == nil {
			err = h.store.FileBack(r.Context(), to.Back)
		} else {
			was, err = h.store.FileInProject(r.Context(), id, store.Filed{Project: *to.Project, By: store.ByOwner.By})
		}
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, say.T("没有找到，请刷新后再试"), http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		h.bus.Publish("thread.filed", map[string]any{"thread_id": id})
		writeJSON(w, http.StatusOK, map[string]any{"was": was})
	}
}
