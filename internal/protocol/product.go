package protocol

import "github.com/open-alex/alex/internal/say"

// ProductTool puts on record what a turn has made, so that the owner finds it without
// reading how it came about.
const ProductTool = "alex_product"

// MethodCommitFacts asks a device what a commit is. Nobody goes by what an answer says of it.
const MethodCommitFacts = "hub.commit_facts"

// CommitAsk names a commit and where the work was done, the likeliest directory first.
type CommitAsk struct {
	Dirs   []string `json:"dirs"`
	Commit string   `json:"commit"`
	File   string   `json:"file,omitempty"` // of which the changes are wanted as well
}

// MostCommitFiles is how many files of a commit are named. All of them are counted.
const MostCommitFiles = 100

type CommitFacts struct {
	Repository string     `json:"repository"`
	Commit     string     `json:"commit"` // in full
	Subject    string     `json:"subject,omitempty"`
	Files      []TurnFile `json:"files,omitempty"`
	Count      int        `json:"count"`
	Added      int        `json:"added"`
	Removed    int        `json:"removed"`
	Diff       string     `json:"diff,omitempty"`
	Unpushed   bool       `json:"unpushed,omitempty"` // the repository has a remote, and none is known to have the commit
}

// The kinds of things that can be made. A page shows each in its own way.
var ProductKinds = []string{"code", "page", "picture", "media", "file", "change", "finding"}

// What an executor may say of how far a thing is. How far code is, Alex finds out by itself.
var ProductStates = []string{"draft", "ready", "in_effect", "dropped"}

const MostProducts = 10

func productTool() declaration {
	text := func(about string) map[string]any { return map[string]any{"type": "string", "description": about} }
	return declaration{
		Builtin: Builtin{
			Name: ProductTool, Tier: TierWrite, DefaultAction: ActionAllow,
			Offer: ordinary, Load: onDemand, Who: ToolOwner,
			Label: ToolLabel{DisplayName: say.Later("记下做出了什么"), Category: "mission", IsInternal: true},
			Run:   BuiltinCall.Product,
		},
		Description: "Put on record what you made for the owner, so that he can open it without reading the conversation. Call it once before your final answer, whenever this turn made or changed something he would look at: a commit or pull request, a published page or document, a picture, a recording, a file for him, a change to a configuration, to data or to something that runs, or the answer to what he wanted investigated. " +
			"Not for scratch files, test logs or steps on the way. Put things that belong together in one entry: ten commits for one thing are one entry with the last commit. The same commit, url, path or title again in this conversation updates its entry, so call it again when something you recorded has moved on. " +
			"Say only what you have seen: a page counts as in_effect once you have seen it published.",
		InputSchema: map[string]any{"type": "object", "required": []string{"result", "products"}, "additionalProperties": false, "properties": map[string]any{
			"result": map[string]any{"type": "object", "required": []string{"title", "summary"}, "additionalProperties": false,
				"description": "The one thing he can check off that these were made for. What he would accept on its own is a result of its own, so a conversation can have several: call this once for each. Going on with the same thing keeps its title.",
				"properties": map[string]any{
					"title":   text("What he gets, in a few words of his language, not what you did."),
					"summary": text("What is achieved by now, in one sentence."),
					"id":      text("From an earlier receipt, to go on with a result of another conversation or to give it another title."),
				}},
			"milestones": map[string]any{"type": "array", "description": "Only for the owner's numbered completion criteria. Report each one. If the receipt asks for missing entries, update this result in this turn.",
				"items": map[string]any{"type": "object", "required": []string{"number"}, "additionalProperties": false, "properties": map[string]any{
					"number":   map[string]any{"type": "integer", "minimum": 1, "description": "Criterion number, starting at 1."},
					"evidence": text("Command and outcome, commit, URL or screenshot. Omit if unmet or unverified."),
					"reason":   text("If unmet or unverified, say which and why instead of giving evidence."),
				}}},
			"products": map[string]any{"type": "array", "minItems": 1, "maxItems": MostProducts, "items": map[string]any{
				"type": "object", "required": []string{"kind", "title", "note"}, "additionalProperties": false,
				"properties": map[string]any{
					"kind":        map[string]any{"type": "string", "enum": ProductKinds, "description": "page: a website, document or pull request, with url. media: sound or video. change: configuration, data or something that runs. finding: what you found out."},
					"title":       text("What it is, in a few words of his language. No commit, no file name."),
					"note":        text("What is different now from before, or for a finding the conclusion. One or two sentences, in words he would use."),
					"commit":      text("For code. The device looks it up, so it has to exist."),
					"directory":   text("The absolute directory of the repository, if you did not work in it by editing files there."),
					"url":         text("Where it can be opened."),
					"path":        text("A file on this device. A copy is kept, so that it can still be opened when the file is gone."),
					"before_path": text("For a picture of a page that you changed: the same view before the change."),
					"state":       map[string]any{"type": "string", "enum": ProductStates, "description": "Leave it out for a commit: Alex follows that by itself."},
					"checked":     text("What you did to see that it works, if anything."),
					"unchecked":   text("What nobody has checked yet, if anything."),
					"for":         map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}, "description": "The numbers of the owner's completion criteria that this is proof of, if he set any."},
					"replaces":    text("The title of an earlier entry of this conversation that this one takes the place of."),
				},
			}},
		}},
	}
}
