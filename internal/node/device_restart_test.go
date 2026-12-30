package node

import (
	"slices"
	"testing"
)

// The code a device was paired with works once, and nothing secret is to stay among the
// arguments of the process that takes its place.
func TestARestartLeavesTheCredentialsBehind(t *testing.T) {
	args, env := again("studio", []string{"alex", "node", "up", "--name", "up", "--pair-token", "alex_pair_x", "-token=alex_node_x", "--hub-url", "http://127.0.0.1:1", "--allow-update"},
		[]string{"HOME=/h", "ALEX_PAIR_TOKEN=alex_pair_x", "ALEX_HOME=/h/a"})
	if want := []string{"alex", "node", "up", "--node-id", "studio", "--name", "up", "--hub-url", "http://127.0.0.1:1", "--allow-update"}; !slices.Equal(args, want) {
		t.Errorf("%q", args)
	}
	if want := []string{"HOME=/h", "ALEX_HOME=/h/a"}; !slices.Equal(env, want) {
		t.Errorf("%q", env)
	}
}
