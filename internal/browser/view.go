package browser

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"time"

	"github.com/coder/websocket"
)

const (
	flying = 2                      // pictures on their way that a page has not drawn yet
	beat   = 40 * time.Millisecond  // between two pictures
	calm   = 300 * time.Millisecond // the same while nobody does anything and the page moves by itself
	after  = 2 * time.Second        // what somebody did may move the page for so long
	late   = 180 * time.Millisecond // a picture that takes longer to arrive is too big for the way there
)

// viewer is one page of the owner that shows the browser of a conversation.
type viewer struct {
	talk *talk
	come chan struct{}
	rev  int
	of   *tab // the picture it got last
	seq  int
	fly  int
	sent [flying]time.Time // when the last ones went out, the older one first
	said []any             // for it alone
}

func (v *viewer) wake() {
	select {
	case v.come <- struct{}{}:
	default:
	}
}

// Seen is how the browser of a conversation stands.
type Seen struct {
	Tabs   []SeenTab `json:"tabs"`
	At     string    `json:"at,omitempty"`
	Step   *Step     `json:"step,omitempty"`
	Last   *Step     `json:"last,omitempty"`
	Asks   string    `json:"asks,omitempty"`
	Held   bool      `json:"held,omitempty"`
	Owed   bool      `json:"owed,omitempty"`
	Cursor *cursor   `json:"cursor,omitempty"`
	Dialog *dialog   `json:"dialog,omitempty"`
}

type SeenTab struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Loading bool   `json:"loading,omitempty"`
	Crashed bool   `json:"crashed,omitempty"`
	Back    bool   `json:"back,omitempty"`
	Ahead   bool   `json:"ahead,omitempty"`
	Fixed   bool   `json:"fixed,omitempty"`
}

func (t *talk) seen() Seen {
	s := Seen{Tabs: []SeenTab{}, Step: t.step, Last: t.last, Asks: t.asks, Held: t.held, Owed: t.owed, Cursor: t.cursor}
	for _, b := range t.tabs {
		s.Tabs = append(s.Tabs, SeenTab{ID: b.id, Title: b.title, URL: b.url, Loading: b.loading, Crashed: b.crashed, Back: b.back, Ahead: b.ahead, Fixed: b.fixed})
	}
	if t.at != nil {
		s.At, s.Dialog = t.at.id, t.at.dialog
	}
	return s
}

// said is what a page of the owner sends.
type said struct {
	Do     string   `json:"do"`
	ID     string   `json:"id"`
	URL    string   `json:"url"`
	Text   string   `json:"text"`
	Yes    bool     `json:"yes"`
	W      int      `json:"w"`
	H      int      `json:"h"`
	DPR    float64  `json:"dpr"`
	Type   string   `json:"type"`
	X      float64  `json:"x"`
	Y      float64  `json:"y"`
	DX     float64  `json:"dx"`
	DY     float64  `json:"dy"`
	Button string   `json:"button"`
	Down   int      `json:"down"`
	Clicks int      `json:"clicks"`
	Mods   int      `json:"mods"`
	Key    string   `json:"key"`
	Code   string   `json:"code"`
	VK     int      `json:"vk"`
	Repeat bool     `json:"repeat"`
	Edit   []string `json:"edit"`
}

func (k *keeper) serveViewer(ctx context.Context, ws *websocket.Conn, id string) {
	v := &viewer{come: make(chan struct{}, 1), rev: -1}
	k.mu.Lock()
	v.talk = k.talk(id)
	v.talk.viewers[v] = true
	k.cast(v.talk)
	k.mu.Unlock()
	defer func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		t := v.talk
		delete(t.viewers, v)
		t.used = time.Now()
		if len(t.viewers) == 0 {
			t.w, t.h, t.dpr = defW, defH, 1
			for _, b := range t.tabs {
				k.fit(b)
			}
			k.cast(t)
		}
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer cancel()
		k.toViewer(ctx, ws, v)
	}()
	v.wake()
	go k.names(ctx, v.talk)
	for {
		_, raw, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var s said
		if json.Unmarshal(raw, &s) == nil {
			k.fromViewer(v, s)
		}
	}
}

// names keeps up with pages that give themselves another title while he looks.
func (k *keeper) names(ctx context.Context, t *talk) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
		k.mu.Lock()
		if b := t.at; b != nil {
			k.name(b)
			if b.rough && !t.lively() {
				b.rough = false
				k.recast(b) // it stands still, so he gets to see it sharp
			}
		}
		k.mu.Unlock()
	}
}

// toViewer writes how things stand, and the newest picture once there is room for it.
// What came in between is left out.
func (k *keeper) toViewer(ctx context.Context, ws *websocket.Conn, v *viewer) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-v.come:
		}
		k.mu.Lock()
		words := v.said
		v.said = nil
		if v.rev != v.talk.rev {
			v.rev = v.talk.rev
			words = append(words, v.talk.seen())
		}
		var picture []byte
		if b := v.talk.at; b != nil && b.frame != nil && (v.of != b || v.seq != b.seq) && v.fly < flying {
			v.of, v.seq = b, b.seq
			v.fly++
			copy(v.sent[:], v.sent[1:])
			v.sent[flying-1] = time.Now()
			picture = make([]byte, 4, 4+len(b.frame))
			binary.BigEndian.PutUint16(picture, uint16(min(b.w, math.MaxUint16)))
			binary.BigEndian.PutUint16(picture[2:], uint16(min(b.h, math.MaxUint16)))
			picture = append(picture, b.frame...)
			k.goOn(b)
		}
		k.mu.Unlock()
		for _, what := range words {
			raw, _ := json.Marshal(what)
			if ws.Write(ctx, websocket.MessageText, raw) != nil {
				return
			}
		}
		if picture != nil && ws.Write(ctx, websocket.MessageBinary, picture) != nil {
			return
		}
	}
}

// drawn keeps the newest picture of a page. With k.mu held.
func (k *keeper) drawn(b *tab, data string, session int) {
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return
	}
	b.frame, b.unacked = raw, session
	b.seq++
	for v := range b.talk.viewers {
		v.wake()
	}
	if b.talk.at != b {
		k.goOn(b)
	}
}

// goOn lets the browser draw the next one: not faster than the eye needs, and not while
// nobody has room for it. With k.mu held.
func (k *keeper) goOn(b *tab) {
	room := false
	for v := range b.talk.viewers {
		room = room || v.fly < flying
	}
	if b.unacked == 0 || !room {
		return
	}
	n := b.unacked
	b.unacked = 0
	b.ack = func() {
		b.ack = nil
		b.later.Stop()
		b.acked = time.Now()
		k.chrome.send(b.session, "Page.screencastFrameAck", map[string]any{"sessionId": n}, nil)
	}
	pace := calm
	if b.talk.lively() {
		pace = beat
	}
	var mine *time.Timer
	mine = time.AfterFunc(max(pace-time.Since(b.acked), 0), func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		if b.ack != nil && b.later == mine {
			b.ack()
		}
	})
	b.later = mine
}

// lively is a conversation in whose browser somebody does something. With k.mu held.
func (t *talk) lively() bool { return t.step != nil || time.Since(t.moved) < after }

// stir has the next picture come at once. With k.mu held.
func (t *talk) stir() {
	t.moved = time.Now()
	if b := t.at; b != nil && b.ack != nil && time.Since(b.acked) > beat {
		b.ack()
	}
}

// cast has the browser draw the page that is looked at, and no other. With k.mu held.
func (k *keeper) cast(t *talk) {
	for _, b := range t.tabs {
		on := b == t.at && len(t.viewers) > 0
		if b.session == "" || on == b.casting {
			continue
		}
		b.casting = on
		if !on {
			b.frame, b.unacked, b.ack = nil, 0, nil
			k.chrome.send(b.session, "Page.stopScreencast", nil, nil)
			continue
		}
		quality := 80
		if b.rough {
			quality = 40
		}
		k.chrome.send(b.session, "Page.startScreencast", map[string]any{"format": "jpeg", "quality": quality,
			"maxWidth": int(float64(b.w) * t.dpr), "maxHeight": int(float64(b.h) * t.dpr), "everyNthFrame": 1}, nil)
	}
}

// recast begins anew: the size that was asked for is another one now.
func (k *keeper) recast(b *tab) {
	if b.casting {
		k.chrome.send(b.session, "Page.stopScreencast", nil, nil)
		b.casting, b.unacked, b.ack = false, 0, nil
		k.cast(b.talk)
	}
}

const selected = `(() => { const e = document.activeElement;
if (e && e.type !== "password" && typeof e.selectionStart === "number") return e.value.slice(e.selectionStart, e.selectionEnd);
return String(getSelection()); })()`

func (k *keeper) fromViewer(v *viewer, s said) {
	k.mu.Lock()
	defer k.mu.Unlock()
	t, b := v.talk, v.talk.at
	do := func(method string, params map[string]any) { k.chrome.send(b.session, method, params, nil) }
	t.used = time.Now()
	switch s.Do {
	case "drawn":
		if v.fly > 0 {
			if b != nil && !b.rough && t.lively() && time.Since(v.sent[flying-v.fly]) > late {
				b.rough = true
				k.recast(b)
			}
			v.fly--
		}
		v.wake()
		if b != nil {
			k.goOn(b)
		}
		return
	case "find", "marks":
		go func() {
			said := map[string]any{"marks": []Place{}}
			if s.Do == "find" {
				said = map[string]any{"found": k.places.find(s.Text), "for": s.Text}
			} else {
				said["marks"] = k.places.marks()
			}
			k.mu.Lock()
			v.said = append(v.said, said)
			k.mu.Unlock()
			v.wake()
		}()
		return
	case "size":
		if s.W < 200 || s.H < 150 || s.W > 4000 || s.H > 4000 {
			return
		}
		t.w, t.h, t.dpr = s.W, s.H, min(max(s.DPR, 1), 2)
		for _, b := range t.tabs {
			k.fit(b)
			k.recast(b)
		}
		return
	case "take":
		if !t.held {
			t.held, t.freed = true, make(chan struct{})
		}
		t.hand = time.Now()
		k.touch(t)
		return
	case "give":
		k.free(t)
		return
	case "new":
		go func() {
			if id, err := k.open(t, "about:blank"); err == nil {
				k.mu.Lock()
				defer k.mu.Unlock()
				if b := k.tabs[id]; b != nil {
					k.show(b)
				}
			}
		}()
		return
	case "tab":
		if b := k.tabs[s.ID]; b != nil && b.talk == t {
			k.show(b)
		}
		return
	case "close":
		if b := k.tabs[s.ID]; b != nil && b.talk == t {
			k.chrome.send("", "Target.closeTarget", map[string]any{"targetId": b.id}, nil)
		}
		return
	}
	if s.Do == "go" && b == nil && webAddress(s.URL) {
		go func() { _, _ = k.open(t, s.URL) }()
		return
	}
	if s.Do == "go" && b != nil && b.session == "" && webAddress(s.URL) {
		b.want = s.URL
		return
	}
	// In the middle of what the agent does he would only get in its way. He takes over first.
	if b == nil || b.session == "" || t.step != nil && !t.held {
		return
	}
	t.hand = time.Now()
	t.stir()
	switch s.Do {
	case "go":
		if webAddress(s.URL) {
			do("Page.navigate", map[string]any{"url": s.URL})
		}
	case "reload":
		do("Page.reload", nil)
	case "stop":
		do("Page.stopLoading", nil)
	case "back", "ahead":
		k.chrome.send(b.session, "Page.getNavigationHistory", nil, func(m message) {
			var h struct {
				At  int `json:"currentIndex"`
				All []struct {
					ID int `json:"id"`
				} `json:"entries"`
			}
			to := map[string]int{"back": -1, "ahead": 1}[s.Do]
			if json.Unmarshal(m.Result, &h) == nil && h.At+to >= 0 && h.At+to < len(h.All) {
				k.chrome.send(b.session, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.All[h.At+to].ID}, nil)
			}
		})
	case "answer":
		do("Page.handleJavaScriptDialog", map[string]any{"accept": s.Yes, "promptText": s.Text})
	case "mouse":
		p := map[string]any{"type": s.Type, "x": s.X, "y": s.Y, "modifiers": s.Mods, "buttons": s.Down}
		if s.Type == "mouseWheel" {
			p["deltaX"], p["deltaY"] = s.DX, s.DY
		} else {
			p["button"], p["clickCount"] = orNone(s.Button), s.Clicks
		}
		do("Input.dispatchMouseEvent", p)
	case "key":
		p := map[string]any{"type": s.Type, "key": s.Key, "code": s.Code, "modifiers": s.Mods, "windowsVirtualKeyCode": s.VK, "nativeVirtualKeyCode": s.VK, "autoRepeat": s.Repeat}
		if s.Text != "" {
			p["text"], p["unmodifiedText"] = s.Text, s.Text
		}
		if len(s.Edit) > 0 {
			p["commands"] = s.Edit
		}
		do("Input.dispatchKeyEvent", p)
	case "text":
		do("Input.insertText", map[string]any{"text": s.Text})
	case "copy":
		k.chrome.send(b.session, "Runtime.evaluate", map[string]any{"expression": selected, "returnByValue": true}, func(m message) {
			var got struct {
				Result struct {
					Value string `json:"value"`
				} `json:"result"`
			}
			_ = json.Unmarshal(m.Result, &got)
			k.mu.Lock()
			v.said = append(v.said, map[string]string{"copied": got.Result.Value})
			k.mu.Unlock()
			v.wake()
		})
	}
}

func orNone(button string) string {
	if button == "" {
		return "none"
	}
	return button
}
