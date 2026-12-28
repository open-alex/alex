package hub

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const toldHow = "要让本人看到图、收到文件"

// filesDesk is his private chat, with a device that has whatever file an answer names.
func filesDesk(t *testing.T) (*Hub, *stopDevice, *phoneDesk) {
	t.Helper()
	h, mac, mock, _ := ownerPhone(t)
	mac.answer = func(msg protocol.WireMessage) any {
		var ask protocol.TurnFileParams
		if msg.Method != protocol.MethodTurnFile || json.Unmarshal(msg.Params, &ask) != nil {
			return nil
		}
		data := map[bool]string{true: pngStart, false: "内容"}[strings.HasSuffix(ask.Path, ".png")]
		return protocol.TurnFileResult{Name: ask.Path, Size: int64(len(data)), Data: []byte(data)}
	}
	mac.drop()
	mac.version = "test"
	mac.connect()
	feishuOnline(t, h)
	return h, mac, &phoneDesk{T: t, h: h, mock: mock}
}

func knowsHow(cmd protocol.DispatchCommandParams) bool {
	return strings.Contains(cmd.LedgerBlock+cmd.PrefixBlock+cmd.UserPrompt, toldHow)
}

// ends has the turn answer with a picture and a file, and both come below his message.
func (d *phoneDesk) endsWithFiles(mac *stopDevice, cmd protocol.DispatchCommandParams, id string) {
	d.Helper()
	mac.works(cmd, "cli-1")
	mac.answers(cmd, "理好了 ![图](a.png) ![手册](手册.md)")
	waitForCondition(d.T, 10*time.Second, func() bool { return strings.Contains(d.mock.under(id), "理好了 ![图](img_v3_") }, "the picture")
	d.gets(id, "手册.md")
}

func (d *phoneDesk) reboots(mac *stopDevice, active ...domain.SessionID) *Hub {
	d.Helper()
	d.h.StopOutboxWorker()
	d.h = rebootHub(d.T, d.h, mac, active...)
	feishuOnline(d.T, d.h)
	return d.h
}

func TestFilesGoWhereHeAsksFromEitherSide(t *testing.T) {
	h, mac, d := filesDesk(t)
	first := sayOnWeb(viaLocal)(t, h, "", "整理手册")
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	mac.answers(cmd, "![手册](手册.md)")
	settled(t, h, first.ThreadID)
	if knowsHow(cmd) || len(d.mock.took()) != 0 {
		t.Errorf("the page: told %v, %d uploads", knowsHow(cmd), len(d.mock.took()))
	}
	if res := tellFeishu(t, h, "om_a", "发我"); res.ThreadID != first.ThreadID {
		t.Fatal("another conversation")
	}
	next := mac.dispatched(2)
	if next.SessionID != cmd.SessionID || !knowsHow(next) {
		t.Errorf("same session %v, told %v", next.SessionID == cmd.SessionID, knowsHow(next))
	}
	d.endsWithFiles(mac, next, "om_a")
	n := len(d.mock.snapshotCalls())
	sayOnWeb(viaLocal)(t, h, first.ThreadID, "再写一份")
	mac.answers(mac.dispatched(3), "![图](b.png) ![手册](第二份.md)")
	settled(t, h, first.ThreadID)
	time.Sleep(time.Second)
	if more := len(d.mock.snapshotCalls()) - n; more != 0 {
		t.Errorf("what he asks on the page goes to Feishu: %d calls", more)
	}
}

func TestFilesComeAfterALimit(t *testing.T) {
	for _, reboot := range []bool{false, true} {
		t.Run(fmt.Sprint(reboot), func(t *testing.T) {
			h, mac, p := filesDesk(t)
			inSettings(t, h, "auto")
			d := &quotaDesk{relay: &relay{T: t, h: h, mac: mac}, start: time.Now()}
			d.clocked(h)
			d.res = tellFeishu(t, h, "om_a", "整理值班手册发我")
			cmd := mac.dispatched(1)
			mac.works(cmd, "cli-1")
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit", "resets_at": d.start.Add(2 * time.Hour).Unix()}))
			waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(p.mock.under("om_a"), "到点自己接着做") }, "the line")
			if reboot {
				h = p.reboots(mac)
				d.clocked(h)
			}
			d.later(3 * time.Hour)
			next := mac.dispatched(2)
			if !knowsHow(next) {
				t.Error("it is not told")
			}
			p.endsWithFiles(mac, next, "om_a")
			followUpInFeishu(t.Context(), h, d.res.ThreadID, "remind-1", "到点了：该开会了")
			waitForCondition(t, 10*time.Second, func() bool { return strings.Contains(p.mock.under("om_a"), "该开会了") }, "the reminder")
		})
	}
}

func TestFilesComeOnceItGoesOnAfterARestart(t *testing.T) {
	for _, hub := range []bool{false, true} {
		t.Run(fmt.Sprint("half done ", hub), func(t *testing.T) {
			h, mac, d := filesDesk(t)
			inSettings(t, h, "auto")
			tellFeishu(t, h, "om_a", "整理值班手册发我")
			cmd := mac.dispatched(1)
			waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, h, "om_a") }, "the card")
			if hub {
				h.StopOutboxWorker()
			}
			if d.h = cutThere(t, h, mac, cmd, hub, nil); hub {
				feishuOnline(t, d.h)
			}
			next := mac.dispatched(2) // the same native session, which was told
			if !knowsHow(cmd) || next.ResumeRef != "cli-1" {
				t.Errorf("told %v, goes on in %q", knowsHow(cmd), next.ResumeRef)
			}
			d.endsWithFiles(mac, next, "om_a")
		})
	}
	t.Run("in line", func(t *testing.T) {
		h, mac, d := filesDesk(t)
		h.SetClock(time.Now)
		if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
			t.Fatal(err)
		}
		chat(t, h, "先跑这个", nil)
		busy := mac.dispatched(1)
		if res := tellFeishu(t, h, "om_a", "/new 整理值班手册发我"); !res.Queued {
			t.Fatalf("%+v", res)
		}
		h = d.reboots(mac, busy.SessionID)
		mac.done(busy)
		settled(t, h, busy.ThreadID)
		sendWaiting(t.Context(), h)
		next := mac.dispatched(2)
		if !knowsHow(next) {
			t.Error("it is not told")
		}
		d.endsWithFiles(mac, next, "om_a")
		if got := d.files("om_a"); !slices.Equal(got, []string{"手册.md"}) {
			t.Errorf("%q", got)
		}
	})
}
