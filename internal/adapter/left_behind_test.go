package adapter

import (
	"maps"
	"testing"
)

func TestLeftBehind(t *testing.T) {
	const shim = "/opt/alex mcp-shim --socket /tmp/a.sock --session "
	all := map[int]programLine{
		// A device program was killed, and its Claude and Codex go on.
		10: {1, "claude -p --mcp-config /tmp/alex-mcp-1.json -- work"},
		11: {10, shim + "ses_A"},
		12: {10, "/bin/zsh -c sleep 60"},
		20: {1, "node /opt/codex app-server -c mcp_servers.alex.args=[\"mcp-shim\",\"--socket\",\"/tmp/b.sock\",\"--session\",\"ses_B\"]"},
		21: {20, "codex app-server -c mcp_servers.alex.args=[\"mcp-shim\",\"--socket\",\"/tmp/b.sock\",\"--session\",\"ses_B\"]"},
		22: {21, shim + "ses_B"},
		// Another device program runs and looks after the same session, in a copy of this home.
		30: {1, "/opt/alex node up --name other"},
		31: {30, "claude -p --mcp-config /tmp/alex-mcp-2.json -- work"},
		32: {31, shim + "ses_C"},
		// Of no concern to this device.
		40: {1, "claude"},
		41: {40, shim + "ses_D"},
		50: {1, "tail -f ses_A.log"},
		// This program's own.
		60: {1, "alex-test"},
		61: {60, shim + "ses_E"},
	}
	got := leftBehind(all, 60, func(s string) bool { return s != "ses_D" })
	if want := map[string]int{"ses_A": 10, "ses_B": 20}; !maps.Equal(got, want) {
		t.Fatalf("it would end %v, want %v", got, want)
	}
}
