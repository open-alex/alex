package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"image/gif"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// Inspect the SDK's actual HTTP payloads, including the JSON inside CardKit's data
// field. Checking the renderer alone misses lost updates and stale terminal cards.
type motionCard struct {
	Schema string
	Config struct {
		Streaming *bool `json:"streaming_mode"`
		Typing    *struct {
			Frequency map[string]int `json:"print_frequency_ms"`
			Step      map[string]int `json:"print_step"`
		} `json:"streaming_config"`
	}
	Body struct {
		Elements []struct {
			ID       string `json:"element_id"`
			Expanded *bool
			Content  string
		}
	}
}

func motionEvidence(t *testing.T, name string, data []byte) {
	t.Helper()
	if dir := os.Getenv("ALEX_MOTION_EVIDENCE"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// A GIF can have twelve frames but still look frozen. Track the center of the
// blue arc (not the background ring) across consecutive frames and the loop seam.
func checkSpinnerUpload(t *testing.T, body string) {
	t.Helper()
	line, _, ok := strings.Cut(body, "\r\n")
	if !ok || !strings.HasPrefix(line, "--") {
		t.Fatal("missing multipart boundary")
	}
	reader := multipart.NewReader(strings.NewReader(body), line[2:])
	for {
		part, err := reader.NextPart()
		if err != nil {
			t.Fatalf("missing uploaded spinner: %v", err)
		}
		if part.FormName() != "image" {
			continue
		}
		data, err := io.ReadAll(part)
		if err != nil {
			t.Fatal(err)
		}
		anim, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		motionEvidence(t, "spinner.gif", data)
		if len(anim.Image) != 12 || anim.LoopCount != 0 {
			t.Fatal("expected a continuous 12-frame spinner")
		}
		angles := make([]float64, len(anim.Image))
		for i, frame := range anim.Image {
			var dx, dy float64
			for y := 0; y < frame.Rect.Dy(); y++ {
				for x := 0; x < frame.Rect.Dx(); x++ {
					r, _, b, a := frame.At(x, y).RGBA()
					if a > 0 && b > r && b-r > 80*257 {
						dx += float64(x) - float64(frame.Rect.Dx()-1)/2
						dy += float64(y) - float64(frame.Rect.Dy()-1)/2
					}
				}
			}
			if math.Hypot(dx, dy) < 1 || anim.Delay[i] != 6 {
				t.Fatalf("frame %d invisible or mistimed", i)
			}
			angles[i] = math.Atan2(dy, dx)
		}
		for i, a := range angles {
			degrees := math.Remainder(angles[(i+1)%len(angles)]-a, 2*math.Pi) * 180 / math.Pi
			if math.Abs(degrees-30) > 5 {
				t.Fatalf("frame %d advances %.1f degrees, want 30", i, degrees)
			}
		}
		return
	}
}

func TestFeishuMotion(t *testing.T) {
	for _, scenario := range []string{"stream", "quiet", "fallback", "failure", "fast_finish"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			mock := newMockFeishuOpenAPI(t)
			fallback := scenario == "fallback"
			if fallback {
				mock.cardKitCreateCode = 99991672
				mock.imageFail = true
			}
			// Hold the reply response until the terminal event has already arrived.
			release := make(chan struct{})
			if scenario == "fast_finish" {
				mock.onSendInteractive = func(string) { <-release }
			}
			h, _ := setupFeishuLiveHub(t, mock, scenario != "quiet")
			defer h.StopFeishu(ctx)
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{
				MessageID: "om_motion", ChatID: "oc_motion", ChatType: "p2p", SenderID: "ou_owner",
				MsgType: "text", Text: "检查构建失败原因", ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(ctx)),
			})
			if err != nil {
				t.Fatal(err)
			}
			emit := func(kind, payload string) {
				h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: kind, Payload: json.RawMessage(payload)})
			}
			wait := func(path string, n int) {
				t.Helper()
				waitForCondition(t, 4*time.Second, func() bool { return mock.countPathContains(path, "") >= n }, path)
			}
			if scenario == "quiet" {
				wait("/om_motion/reactions", 1)
				emit(protocol.EventAssistantDelta, `{"text":"内部草稿"}`)
				emit(protocol.EventToolStarted, `{"id":"step","tool":"commandExecution","target":"private.log"}`)
			} else {
				wait("/om_motion/reply", 1)
			}
			if scenario == "stream" {
				emit(protocol.EventAssistantDelta, `{"text":"已读"}`)
				wait("/elements/final_output/content", 1)
				emit(protocol.EventAssistantDelta, `{"text":"取日志"}`)
				wait("/elements/final_output/content", 2)
				emit(protocol.EventToolStarted, `{"id":"step","tool":"commandExecution","kind":"command","target":"go test"}`)
				wait("/cards/card_ck_1", 3) // two deltas, then the expanded trace
				emit(protocol.EventToolCompleted, `{"id":"step","tool":"commandExecution","kind":"command","target":"go test","status":"ok"}`)
				wait("/cards/card_ck_1", 4) // tool status changes before completion
			}
			reaction := "DONE"
			if scenario == "failure" {
				emit(protocol.EventSessionError, `{"error_class":"internal","message":"构建失败"}`)
				reaction = "ERROR"
			} else {
				emit(protocol.EventAssistantMessage, `{"text":"构建通过"}`)
				emit(protocol.EventSessionCompleted, `{}`)
			}
			unblock()
			waitForCondition(t, 4*time.Second, func() bool {
				sent, _ := h.store.ListOutbox(ctx, "sent")
				return len(sent) == 1
			}, "delivered terminal card")
			h.StopFeishu(ctx)

			checkMotionTimeline(t, mock, scenario, reaction)
		})
	}
}

func checkMotionTimeline(t *testing.T, mock *mockFeishuOpenAPI, scenario, reaction string) {
	t.Helper()
	fallback := scenario == "fallback"
	var events, chunks []string
	var frames []json.RawMessage
	seq := 0
	for _, c := range mock.snapshotCalls() {
		if scenario == "quiet" && (strings.Contains(c.Path, "/cardkit/") || strings.HasSuffix(c.Path, "/images") || c.Method == http.MethodPatch) {
			t.Fatalf("unexpected process update in quiet mode: %s", c.Path)
		}
		if strings.HasSuffix(c.Path, "/images") {
			if scenario == "stream" {
				checkSpinnerUpload(t, c.Body)
				events = append(events, "spinner")
			}
			continue
		}
		var wire struct {
			Data, Content string
			Card          struct{ Data string }
			Sequence      int
			Reaction      struct {
				Emoji string `json:"emoji_type"`
			} `json:"reaction_type"`
		}
		if c.Body != "" {
			if err := json.Unmarshal([]byte(c.Body), &wire); err != nil {
				t.Fatal(err)
			}
		}
		if strings.Contains(c.Path, "/cardkit/v1/cards/") {
			if wire.Sequence <= seq {
				t.Fatalf("non-increasing sequence %d after %d", wire.Sequence, seq)
			}
			seq = wire.Sequence
		}
		var raw string
		switch {
		case strings.HasSuffix(c.Path, "/om_motion/reactions"):
			events = append(events, wire.Reaction.Emoji)
		case strings.HasSuffix(c.Path, "/om_motion/reactions/rx_1") && c.Method == http.MethodDelete:
			events = append(events, "remove")
		case strings.HasSuffix(c.Path, "/om_motion/reply"):
			if fallback || scenario == "quiet" {
				raw = wire.Content
			} else if !strings.Contains(wire.Content, "card_ck_1") {
				t.Fatal("wrong CardKit reference")
			}
		case strings.HasSuffix(c.Path, "/cards") && !fallback:
			raw = wire.Data
		case strings.HasSuffix(c.Path, "/elements/final_output/content"):
			chunks = append(chunks, wire.Content)
			events = append(events, "delta")
		case strings.HasSuffix(c.Path, "/cards/card_ck_1"):
			raw = wire.Card.Data
		case strings.HasSuffix(c.Path, "/messages/om_srv_1") && c.Method == http.MethodPatch:
			raw = wire.Content
		default:
			continue
		}
		if raw == "" {
			continue
		}
		frames = append(frames, json.RawMessage(raw))
		var card motionCard
		if err := json.Unmarshal([]byte(raw), &card); err != nil {
			t.Fatal(err)
		}
		if scenario == "quiet" {
			if card.Schema != "2.0" || (card.Config.Streaming != nil && *card.Config.Streaming) ||
				card.Config.Typing != nil || !strings.Contains(raw, "构建通过") ||
				strings.Contains(raw, "内部草稿") || strings.Contains(raw, "private.log") || strings.Contains(raw, "trace_overview") {
				t.Fatalf("wrong final-only reply: %s", raw)
			}
			events = append(events, "terminal")
			continue
		}
		if card.Schema != "2.0" || card.Config.Streaming == nil {
			t.Fatalf("invalid card: %s", raw)
		}
		running := *card.Config.Streaming
		loading := "img_spinner_key"
		if fallback {
			loading = "loading_outlined"
		}
		if running {
			events = append(events, "running")
			cfg := card.Config.Typing
			if cfg == nil || cfg.Frequency["default"] != 40 || cfg.Step["default"] != 4 ||
				!strings.Contains(raw, loading) || !strings.Contains(raw, `"element_id":"interrupt"`) {
				t.Fatalf("missing typing, spinner or interrupt: %s", raw)
			}
		} else {
			events = append(events, "terminal")
			if card.Config.Typing != nil || strings.Contains(raw, "img_spinner_key") || strings.Contains(raw, "loading_outlined") || strings.Contains(raw, `"element_id":"interrupt"`) {
				t.Fatalf("stale controls: %s", raw)
			}
			failed := scenario == "failure"
			if strings.Contains(raw, `"element_id":"retry"`) != failed || (failed && !strings.Contains(raw, "构建失败")) {
				t.Fatalf("wrong retry/error display: %s", raw)
			}
		}
		var output, trace bool
		for _, el := range card.Body.Elements {
			switch el.ID {
			case "trace_overview":
				trace = true
				if el.Expanded == nil || *el.Expanded != running {
					t.Fatalf("trace expanded state inconsistent with streaming=%v", running)
				}
			case "final_output":
				output = true
				if !running && scenario != "failure" && el.Content != "构建通过" {
					t.Fatalf("wrong final output: %s", el.Content)
				}
			}
		}
		if scenario == "stream" && len(frames) > 1 && !trace {
			t.Fatalf("missing tool panel in frame %d", len(frames))
		}
		if !output {
			t.Fatalf("missing output or trace: %s", raw)
		}
	}
	t.Logf("timeline %v, chunks %v", events, chunks)
	timeline, err := json.MarshalIndent(map[string]any{"events": events, "chunks": chunks, "cards": frames}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	motionEvidence(t, scenario+".json", timeline)
	want := []string{"OnIt", "running", "terminal", "remove", reaction}
	if scenario == "quiet" {
		want = []string{"OnIt", "terminal", "remove", "DONE"}
	}
	if scenario == "stream" {
		if !slices.Equal(chunks, []string{"已读", "已读取日志"}) {
			t.Fatalf("non-cumulative output %q", chunks)
		}
		want = []string{"OnIt", "spinner", "running", "delta", "delta", "running", "running", "terminal", "remove", "DONE"}
	}
	if !slices.Equal(events, want) || mock.countPathContains("/reply", http.MethodPost) != 1 {
		t.Fatalf("unexpected timeline, want %v and exactly one reply", want)
	}
}
