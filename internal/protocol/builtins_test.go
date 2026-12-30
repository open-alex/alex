package protocol

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Check the declarations before indexing: a duplicate name would disappear
// from a map, and an omitted offer would disappear from every manifest.
func TestBuiltinDeclarations(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range declarations() {
		if !strings.HasPrefix(d.Name, "alex_") || strings.TrimSpace(d.Name) != d.Name || seen[d.Name] {
			t.Errorf("invalid or duplicate builtin name %q", d.Name)
		}
		seen[d.Name] = true
		if d.Tier != TierRead && d.Tier != TierWrite && d.Tier != TierAdmin {
			t.Errorf("%s: missing or invalid tier", d.Name)
		}
		if d.DefaultAction != ActionAllow && d.DefaultAction != ActionAsk && d.DefaultAction != ActionDeny {
			t.Errorf("%s: missing or invalid default action", d.Name)
		}
		if d.Load != always && d.Load != onDemand {
			t.Errorf("%s: specify always or onDemand", d.Name)
		}
		if d.Offer != ordinary && d.Offer != DeskOnly && d.Offer != onlyNamed && d.Offer != legacy {
			t.Errorf("%s: missing or invalid offer", d.Name)
		}
		if d.Who < ToolReader || d.Who > ToolAnyone || (d.Who == ToolReader) != (d.Tier == TierRead) || (d.Who == ToolAnyone) != (strings.TrimSpace(d.Why) != "") {
			t.Errorf("%s: invalid audience or missing justification", d.Name)
		}
		if d.Outside == outsideRead && (d.Tier != TierRead || d.RequiresScopeCheck) {
			t.Errorf("%s: external access requires an unscoped read", d.Name)
		}
		if strings.TrimSpace(d.Label.DisplayName) == "" || strings.TrimSpace(d.Label.Category) == "" {
			t.Errorf("%s: missing display name or category", d.Name)
		}
		if strings.TrimSpace(d.Description) == "" || d.InputSchema["type"] != "object" || d.InputSchema["properties"] == nil {
			t.Errorf("%s: missing description or object schema", d.Name)
		}
		if (d.Group != 0) != (d.RunGroup != nil) || d.Group > GroupService {
			t.Errorf("%s: group capability and group handler must be declared together", d.Name)
		}
		if d.Run == nil {
			t.Errorf("%s: missing handler", d.Name)
		}
	}
}

// Bound both the number of always-loaded tools and their wire size, including
// schema text. A large schema costs context even with a short description.
func TestBuiltinResidentBudget(t *testing.T) {
	ordinary := RegisteredMCPTools()
	for _, tc := range []struct {
		name         string
		tools        []ToolPolicy
		count, bytes int
	}{
		{"ordinary", ordinary, 4, 16 << 10},
		{"all", slices.Concat(ordinary, DeskTools(), HistoryTools(), AskOwnerTools(), formerTools()), 11, 22 << 10},
	} {
		var resident []ToolPolicy
		for _, tool := range tc.tools {
			if tool.Meta["anthropic/alwaysLoad"] == true {
				resident = append(resident, tool)
			}
		}
		raw, err := json.Marshal(resident)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %d always-loaded tools, %d bytes", tc.name, len(resident), len(raw))
		if len(resident) > tc.count || len(raw) > tc.bytes {
			t.Errorf("%s: %d tools / %d bytes exceeds budget of %d tools / %d bytes", tc.name, len(resident), len(raw), tc.count, tc.bytes)
		}
	}
}
