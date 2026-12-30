package protocol

import "github.com/open-alex/alex/internal/say"

const (
	ChoiceTool = "alex_ask_owner"

	// FormerAskTool is what the same tool was called while it took kind and summary. A
	// device from before that, or a session that has the old list, still calls it.
	FormerAskTool = "alex_approval_request"

	FewestOptions, MostOptions = 2, 4
)

func choiceTool() declaration {
	return declaration{
		Builtin: Builtin{
			Name: ChoiceTool, Tier: TierWrite, DefaultAction: ActionAllow,
			Offer: ordinary, Load: always, Who: ToolOwner, Plan: PlanQuestion,
			Label: ToolLabel{DisplayName: say.Later("请你选一个做法"), Category: "mission", IsInternal: true},
			Run:   BuiltinCall.AskChoice,
		},
		Description: "Ask the owner to decide between 2 to 4 ways to go on, when only he can say which. First decide for yourself whatever the code, the files, what he said before or common sense can tell, and what is easily undone: go on with that and mention it in your answer. " +
			"Use it as well when the work is over and your answer would close with something only he can settle: which version to take, whether to go on with the part you left, or whether to publish. A question that stands only in the answer is on no list of his and gets lost. Ask the one that matters most. What you merely offer or happened to notice stays in the answer. " +
			"Then write what came of this turn as your answer and end it. Do not wait, ask again or go on with what depends on it. He may answer in hours, by a click or in words of his own, and this conversation goes on from there. A conversation has one open question: the next one takes the place of it. " +
			"It is not an approval. Whatever he picks, a step that needs his permission is still asked for in the usual way, so never use this to get one.",
		InputSchema: map[string]any{"type": "object", "required": []string{"question", "options"}, "additionalProperties": false, "properties": map[string]any{
			"question": map[string]any{"type": "string", "description": "One question in his language, with what he has to know to decide. He may read it on his phone and not remember the work."},
			"options": map[string]any{"type": "array", "minItems": FewestOptions, "maxItems": MostOptions, "items": map[string]any{
				"type": "object", "required": []string{"name", "result"}, "additionalProperties": false,
				"properties": map[string]any{
					"name":   map[string]any{"type": "string", "description": "What you would do, in a few words. It is the text of a button."},
					"result": map[string]any{"type": "string", "description": "What comes of it, in one sentence, also what it costs."},
				},
			}},
			"recommended": map[string]any{"type": "string", "description": "The name of the option that you would take, if there is one."},
		}},
	}
}

// formerAskTool is accepted when called but offered to nobody.
func formerAskTool() declaration {
	return declaration{
		Builtin: Builtin{
			Name: FormerAskTool, Tier: TierWrite, DefaultAction: ActionAllow,
			Offer: legacy, Load: onDemand, Who: ToolOwner, Plan: PlanQuestion,
			Label: ToolLabel{DisplayName: say.Later("发起审批请求"), Category: "security", IsInternal: true},
			Run:   BuiltinCall.AskChoice,
		},
		Description: "Ask the owner whether to go on, see " + ChoiceTool + ".",
		InputSchema: map[string]any{"type": "object", "required": []string{"summary"}, "properties": map[string]any{
			"kind": map[string]any{"type": "string"}, "summary": map[string]any{"type": "string"},
		}},
	}
}
