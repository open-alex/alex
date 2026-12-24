package node

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const (
	hello  = `echo '{"type":"system","subtype":"init","session_id":"s1"}'`
	result = `echo '{"type":"result","subtype":"success","result":"做完了"}'`
)

func impatient(d *Daemon) {
	d.cfg.Harnesses = []domain.NodeHarness{{Harness: domain.HarnessCC, Status: "ready"}}
	d.cfg.WatchdogIdle, d.startLimit, d.recheck = 300*time.Millisecond, 700*time.Millisecond, 400*time.Millisecond
}

func (h *stopHub) toldState(want string) {
	h.t.Helper()
	h.wait("the news that Claude is "+want, func(msg protocol.WireMessage) bool {
		var p protocol.RefreshCatalogResult
		return msg.Method == protocol.MethodNodeHarnesses && json.Unmarshal(msg.Params, &p) == nil &&
			len(p.Harnesses) == 1 && p.Harnesses[0].Harness == domain.HarnessCC && p.Harnesses[0].Status == want
	})
}

// It worked when the device started and hangs since, for example after an update of its own.
func TestTurnOfAProgramThatHangsAtItsStart(t *testing.T) {
	t.Parallel()
	d, hub := connectStandIn(t, t.Context(), `[ -e "$0.well" ] || exec sleep 300
[ "$1" = --version ] && exit 0
`+hello+"\n"+result, impatient, func(d *Daemon) {
		d.cfg.RefreshAdapters = func(context.Context) (map[domain.HarnessKind]protocol.HarnessAdapter, []domain.NodeHarness) {
			return nil, []domain.NodeHarness{{Harness: domain.HarnessCC, Status: "ready"}}
		}
	})
	hub.say("cmd_stuck")
	hub.toldState(adapter.Stuck)
	_, end := hub.event(protocol.EventSessionError)
	if said, _ := end["message"].(string); end["error_class"] != string(domain.ErrNotRun) || !strings.Contains(said, "启动没反应，这一轮没有开始") || end["command_id"] != "cmd_stuck" {
		t.Fatalf("the owner reads %v", end)
	}

	d.mu.Lock()
	cli := adapter.Binary(d.cfg.Adapters[domain.HarnessCC])
	d.mu.Unlock()
	if err := os.WriteFile(cli+".well", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	hub.toldState("ready")
	hub.say("cmd_again")
	if _, said := hub.event(protocol.EventAssistantMessage); said["text"] != "做完了" {
		t.Fatalf("the next turn said %v", said)
	}
}

func TestQuietTurnIsLeftAlone(t *testing.T) {
	t.Parallel()
	for name, script := range map[string]string{
		"slow to say its first word":            `[ "$1" = --version ] && exit 0; sleep 2; ` + hello + "; " + result,
		"long command, and an update meanwhile": `[ "$1" = --version ] && exec sleep 300; ` + hello + "; sleep 7; " + result,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, hub := connectStandIn(t, t.Context(), script, impatient, func(d *Daemon) {
				d.startLimit = 5 * time.Second // a busy machine takes its time to start a program
				if strings.HasPrefix(name, "slow") {
					d.startLimit = 20 * time.Second
				}
			})
			hub.say("cmd_quiet")
			if kind, end := hub.event(protocol.EventSessionError, protocol.EventAssistantMessage); kind != protocol.EventAssistantMessage {
				t.Fatalf("a working turn was ended: %v", end)
			}
		})
	}
}

// The list of models was not there in time when the device started. That is no
// reason to do without the CLI until somebody presses a button.
func TestAMissingModelListIsAskedForAgain(t *testing.T) {
	t.Parallel()
	asked := 0
	_, hub := connectStandIn(t, t.Context(), hello+"\n"+result, impatient, func(d *Daemon) {
		d.cfg.Harnesses = []domain.NodeHarness{{Harness: domain.HarnessCC, Status: "degraded"}}
		d.cfg.RefreshAdapters = func(context.Context) (map[domain.HarnessKind]protocol.HarnessAdapter, []domain.NodeHarness) {
			status := "ready"
			if asked++; asked == 1 {
				status = "degraded"
			}
			return nil, []domain.NodeHarness{{Harness: domain.HarnessCC, Status: status}}
		}
	})
	hub.toldState("ready")
}
