package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	mostProjects  = 20   // to choose from in one question
	likeTitles    = 6    // of each that are most like the conversation in question
	filedTitles   = 1000 // of all that he put in a project, to choose those from
	guesses       = 3
	guessKey      = "project-guess:" // and the conversation
	recentThreads = 40               // looked at again once there is another project, see fileRecent
)

// considerProject lists a conversation in the project that it is about, if that is
// all but certain, and returns the name of the one it is in. It changes nothing else: a
// conversation keeps its session, its directory and its goal. Going by what was said
// to choose where work is done once moved small talk into a repository.
//
// Only a classifier on this device is asked, as for topics.
func considerProject(ctx context.Context, h *Hub, id domain.ThreadID) string {
	found := lookForProject(ctx, h, id)
	recordAutomatic(ctx, h, found.moved)
	if found.unmatched {
		requestSuggestions(h)
	}
	return found.name
}

// projectFound is what came of it.
type projectFound struct {
	name      string // of the project it is in
	unmatched bool
	moved     []store.MovedIn // if that was found out just now, with the others about the same matter
	mute      bool            // the classifier said nothing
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
	if err != nil || none[id] || isDesk(ctx, h, id) || !h.localProfileAllowed(ctx, th) {
		return found
	}
	projects := toChooseFrom(ctx, h)
	if projects == nil {
		return found
	}
	now, upto, ok := projectMaterial(ctx, h, th)
	if !ok {
		return found
	}
	if len(projects) == 0 {
		found.unmatched = true
		return found
	}
	among := projectSet(projects)
	if ok, err = h.store.AskForProject(ctx, id, upto, among); err != nil || !ok {
		return found
	}
	hints, err := projectHints(ctx, h, projects, id, now)
	if err != nil {
		h.store.RetryProject(ctx, id, upto, among)
		return found
	}
	projects, hints = closestProjects(projects, hints, now)
	v, ok := inPassing(ctx, h, decide.WhichProject(now, hints), onThisDevice, addressPatience)
	if found.mute = !ok; !ok {
		h.store.RetryProject(context.WithoutCancel(ctx), id, upto, among)
		return found
	}
	if v.Choice == "none" && v.Sure >= decide.SureOfProject {
		found.unmatched = h.store.NoteNoProject(ctx, id, upto, among)
	}
	if v.Sure < decide.SureOfProject || !strings.HasPrefix(v.Choice, "P") {
		keepGuesses(ctx, h, id, likeliest(projects, v.Answer))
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
		tellFiled(h, was)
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
	if err != nil {
		return nil
	}
	return projects
}

func projectSet(projects []store.Project) string {
	var among strings.Builder
	for _, p := range projects {
		fmt.Fprintln(&among, p.ID, p.Name, p.Description)
	}
	// Earlier decisions did not record whether the classifier ruled out all projects.
	return domain.ComputeHash("with-none", among.String())
}

// Rank only to limit the question. The classifier still has to choose a project.
func closestProjects(all []store.Project, hints []decide.ProjectHint, now decide.Matter) ([]store.Project, []decide.ProjectHint) {
	if len(all) <= mostProjects {
		return all, hints
	}
	byID := make(map[string]int, len(all))
	var known []store.TitleInProject
	for i, p := range all {
		byID[p.ID] = i
		known = append(known, store.TitleInProject{Project: p.ID, Title: strings.Join([]string{p.Name, p.Description, strings.Join(hints[i].Recent, " ")}, " ")})
	}
	var projects []store.Project
	var chosen []decide.ProjectHint
	for _, one := range mostLike(known, now)[:mostProjects] {
		i := byID[one.Project]
		projects, chosen = append(projects, all[i]), append(chosen, hints[i])
	}
	return projects, chosen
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
	first, answer, err := h.store.ProjectMessages(ctx, th.ID)
	if err != nil {
		return m, "", false
	}
	m.First = projectWords(feishu.CleanThreadTitle(first.Content))
	m.Answer = projectWords(conclusion(answer.Content))
	upto = domain.ComputeHash(string(first.ID), string(answer.ID))
	m.Title = forClassifier(feishu.CleanThreadTitle(th.Title), 0)
	return m, upto, m.First != ""
}

func projectWords(text string) string {
	return bothEnds(strings.Join(strings.Fields(store.RedactAndBoundPreview(text, 1200)), " "), 200)
}

// projectHints shows of each project what the owner put there himself, here or on a device,
// and of that what is most like this conversation. So each that he files tells more about the
// next. What was only guessed is no evidence for the next guess.
func projectHints(ctx context.Context, h *Hub, projects []store.Project, but domain.ThreadID, now decide.Matter) ([]decide.ProjectHint, error) {
	known, err := h.store.TitlesInProjects(ctx, filedTitles)
	if err != nil {
		return nil, err
	}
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
	for _, th := range page.Threads { // by its goal or its directory
		p := in[th.ID]
		if p != nil && p.By == "" && !slices.ContainsFunc(known, func(one store.TitleInProject) bool { return one.Thread == th.ID }) {
			known = append(known, store.TitleInProject{Thread: th.ID, Project: p.ID, Title: th.Title})
		}
	}
	known = slices.DeleteFunc(known, func(one store.TitleInProject) bool { return one.Thread != "" && one.Thread == but })
	titles := map[string][]string{}
	for _, one := range mostLike(known, now) {
		title := forClassifier(feishu.CleanThreadTitle(one.Title), 0)
		if title != "" && len(titles[one.Project]) < likeTitles && !slices.Contains(titles[one.Project], title) {
			titles[one.Project] = append(titles[one.Project], title)
		}
	}
	out := make([]decide.ProjectHint, 0, len(projects))
	for _, p := range projects {
		out = append(out, decide.ProjectHint{Name: forClassifier(p.Name, 0), About: projectWords(p.Description), Recent: titles[p.ID]})
	}
	return out, nil
}

// mostLike puts those first that share the rarest words with it. The others keep their order.
func mostLike(known []store.TitleInProject, now decide.Matter) []store.TitleInProject {
	wordsOf := func(text string) map[string]bool {
		words := map[string]bool{}
		for _, w := range sag2.Tokenize(text) {
			if utf8.RuneCountInString(w) > 1 {
				words[w] = true
			}
		}
		return words
	}
	type scored struct {
		store.TitleInProject
		words map[string]bool
		score float64
	}
	all, in := make([]scored, 0, len(known)), map[string]int{}
	for _, one := range known {
		words := wordsOf(one.Title)
		for w := range words {
			in[w]++
		}
		all = append(all, scored{one, words, 0})
	}
	said := wordsOf(now.Title + " " + now.First + " " + now.Answer)
	for i := range all {
		for w := range all[i].words {
			if said[w] {
				all[i].score += math.Log(1 + float64(len(all))/float64(in[w]))
			}
		}
	}
	slices.SortStableFunc(all, func(a, b scored) int { return cmp.Compare(b.score, a.score) })
	out := make([]store.TitleInProject, 0, len(all))
	for _, one := range all {
		out = append(out, one.TitleInProject)
	}
	return out
}

// likeliest has the few projects to offer when it is not sure enough. Even if it finds that
// there is none, or cannot tell, the right one is nearly always among the first three.
func likeliest(projects []store.Project, a decide.Answer) []string {
	type likely struct {
		id   string
		odds float64
	}
	var all []likely
	for i, p := range projects {
		option := fmt.Sprintf("P%d", i+1)
		odds := a.Odds[option]
		if odds == 0 && a.Choice == option {
			odds = a.Sure
		}
		if odds > 0 {
			all = append(all, likely{p.ID, odds})
		}
	}
	slices.SortStableFunc(all, func(a, b likely) int { return cmp.Compare(b.odds, a.odds) })
	ids := []string{}
	for _, one := range all[:min(len(all), guesses)] {
		ids = append(ids, one.id)
	}
	return ids
}

// tellFiled names each of them: a whole matter is filed together.
func tellFiled(h *Hub, moved []store.WasFiled) {
	for _, one := range moved {
		h.bus.Publish("thread.filed", map[string]any{"thread_id": one.ID})
	}
}

func keepGuesses(ctx context.Context, h *Hub, id domain.ThreadID, projects []string) {
	raw, err := json.Marshal(projects)
	if err == nil && h.store.SetSystemState(ctx, guessKey+string(id), string(raw)) == nil {
		h.bus.Publish("thread.filed", map[string]any{"thread_id": id})
	}
}

// guessesFor has the projects to offer for a conversation that is in none, unless he said
// that it is to stay in none.
func guessesFor(ctx context.Context, h *Hub, id domain.ThreadID) []whichProject {
	filed, err := h.store.FiledThreads(ctx, []domain.ThreadID{id})
	if err != nil || filed[id].By == store.ByOwner.By {
		return nil
	}
	raw, err := h.store.GetSystemState(ctx, guessKey+string(id))
	var ids []string
	if err != nil || json.Unmarshal([]byte(raw), &ids) != nil {
		return nil
	}
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		return nil
	}
	var out []whichProject
	for _, one := range ids {
		if i := slices.IndexFunc(projects, func(p store.Project) bool { return p.ID == one }); i >= 0 {
			out = append(out, whichProject{ID: one, Name: projects[i].Name})
		}
	}
	return out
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
		tellFiled(h, append(to.Back, was...))
		writeJSON(w, http.StatusOK, map[string]any{"was": was})
	}
}
