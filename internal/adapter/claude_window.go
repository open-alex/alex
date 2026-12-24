package adapter

// claudeWindow is how much the model that answered last can take, as the result
// of a turn tells it. Helpers and models used before have entries of their own,
// and an entry may go by another name, like "[1m]" behind it.
func claudeWindow(result map[string]any, model string) (limit int64) {
	models, _ := result["modelUsage"].(map[string]any)
	for name, v := range models {
		m, _ := v.(map[string]any)
		if model == "" || name != model && m["canonicalModel"] != model {
			continue
		}
		n := int64FromAny(m["contextWindow"])
		if limit != 0 && limit != n { // which of them?
			return 0
		}
		limit = n
	}
	return limit
}
