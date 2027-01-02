package desktop

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/open-alex/alex/internal/protocol"
)

// far is the end of the page, made from what the page does in seal.ts.
type far struct {
	key     *ecdh.PrivateKey
	out, in cipher.AEAD
	n       uint64
}

func (f *far) meet(t *testing.T, theirs []byte) {
	t.Helper()
	pub, err := ecdh.P256().NewPublicKey(theirs)
	if err != nil {
		t.Fatal(err)
	}
	shared, _ := f.key.ECDH(pub)
	for way, to := range map[string]*cipher.AEAD{"to the device": &f.out, "to the page": &f.in} {
		key, _ := hkdf.Key(sha256.New, shared, append(f.key.PublicKey().Bytes(), theirs...), "alex desktop "+way, 32)
		block, _ := aes.NewCipher(key)
		*to, _ = cipher.NewGCM(block)
	}
}

func (f *far) shut(what any) []byte {
	raw, _ := json.Marshal(what)
	f.n++
	number := binary.BigEndian.AppendUint64(nil, f.n)
	return f.out.Seal(number, nonce(number), raw, nil)
}

func (f *far) open(t *testing.T, sealed []byte) []byte {
	t.Helper()
	raw, err := f.in.Open(nil, nonce(sealed[:8]), sealed[8:], nil)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// looking is a page that looks at a screen that is made up.
type looking struct {
	t    *testing.T
	v    *visit
	far  *far
	log  string
	over chan string

	mu       sync.Mutex
	sealed   [][]byte // all that the Hub gets to see
	answer   string
	ice      []webrtc.ICECandidateInit
	route    string
	pictures int // that came through the Hub
}

func look(t *testing.T) *looking {
	t.Helper()
	l := &looking{t: t, far: &far{}, log: filepath.Join(t.TempDir(), "did"), over: make(chan string, 1)}
	l.far.key, _ = ecdh.P256().GenerateKey(rand.Reader)
	file, err := os.Create(l.log)
	if err != nil {
		t.Fatal(err)
	}
	old := Stuns
	Stuns = nil
	met, hub := make(chan struct{}), make(chan []byte, 1000)
	go func() {
		<-met
		for raw := range hub {
			l.heard(raw)
		}
	}()
	l.v = newVisit(&pretender{log: file, shows: "rest"}, func(raw []byte) { hub <- raw }, func(raw []byte) {
		var said struct{ Key []byte }
		_ = json.Unmarshal(raw, &said)
		l.far.meet(t, said.Key)
		close(met)
	}, func(why string) { l.over <- why })
	t.Cleanup(func() { l.v.end("left"); Stuns = old; _ = file.Close() })
	hello, _ := json.Marshal(map[string]any{"do": "hello", "key": l.far.key.PublicKey().Bytes()})
	l.v.open(hello)
	l.say(map[string]any{"do": "view", "w": 960, "h": 600})
	return l
}

func (l *looking) say(what any) { l.v.sealed(l.far.shut(what)) }

func (l *looking) heard(sealed []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sealed = append(l.sealed, sealed)
	raw := l.far.open(l.t, sealed)
	if raw[0] == kindPicture {
		l.pictures++
		go l.say2(map[string]any{"do": "drawn", "n": binary.BigEndian.Uint32(raw[1:]), "at": float64(time.Now().UnixMilli())})
		return
	}
	l.words(raw[1:])
}

// say2 is say from another place at the same time.
func (l *looking) say2(what any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.v.over() {
		l.v.sealed(l.far.shut(what))
	}
}

func (l *looking) words(raw []byte) {
	var said struct {
		Answer string
		Ice    *webrtc.ICECandidateInit
		How    *struct{ Route string }
	}
	_ = json.Unmarshal(raw, &said)
	if said.Answer != "" {
		l.answer = said.Answer
	}
	if said.Ice != nil {
		l.ice = append(l.ice, *said.Ice)
	}
	if said.How != nil {
		l.route = said.How.Route
	}
}

func (l *looking) until(what string, is func() bool) {
	l.t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		l.mu.Lock()
		ok := is()
		l.mu.Unlock()
		if ok {
			return
		}
	}
	l.t.Fatal("never: " + what)
}

func (l *looking) did() string {
	raw, _ := os.ReadFile(l.log)
	return string(raw)
}

// What goes through the Hub shows nothing of the screen and of what is typed.
func TestTheHubSeesNothing(t *testing.T) {
	l := look(t)
	l.until("a picture", func() bool { return l.pictures > 0 })
	l.say2(map[string]any{"do": "text", "text": "口令 hunter2"})
	l.say2(map[string]any{"do": "press", "button": 0, "down": true, "clicks": 1, "x": 0.5, "y": 2.0})
	l.until("it is typed", func() bool { return strings.Contains(l.did(), "text 口令 hunter2\n") })
	l.until("and pressed, within the screen", func() bool { return strings.Contains(l.did(), "press 0 true 1 480 599\n") })
	picture, _ := pretended.ReadFile("pretend/rest.h264")
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, raw := range l.sealed {
		if bytes.Contains(raw, picture[100:140]) || bytes.Contains(raw, []byte("displays")) {
			t.Fatal("the Hub could read this")
		}
	}
}

// Somebody between the two can neither say something nor say it again.
func TestWhatIsNotFromThePageEndsIt(t *testing.T) {
	for name, wrong := range map[string]func(good []byte) []byte{
		"again":   func(good []byte) []byte { return good },
		"changed": func(good []byte) []byte { good[len(good)-1] ^= 1; good[7]++; return good },
		"short":   func([]byte) []byte { return []byte{1} },
	} {
		l := look(t)
		l.until("a picture", func() bool { return l.pictures > 0 })
		l.mu.Lock()
		good := l.far.shut(map[string]any{"do": "key", "code": "KeyA", "down": true})
		l.v.sealed(good)
		l.v.sealed(wrong(bytes.Clone(good)))
		l.mu.Unlock()
		if why := <-l.over; why != "failed" {
			t.Errorf("%s: %q", name, why)
		}
		if n := strings.Count(l.did(), "key KeyA true"); n != 1 {
			t.Errorf("%s: pressed %d times", name, n)
		}
	}
}

// The two ends find a way of their own, and go back through the Hub when it is gone.
func TestAWayOfTheirOwnAndBack(t *testing.T) {
	l := look(t)
	l.until("a picture", func() bool { return l.pictures > 0 })
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pc.Close() }()
	words, _ := pc.CreateDataChannel("words", nil)
	words.OnMessage(func(m webrtc.DataChannelMessage) { l.mu.Lock(); l.words(m.Data); l.mu.Unlock() })
	if _, err = pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	came := make(chan struct{})
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if _, _, err := track.ReadRTP(); err == nil {
			close(came)
		}
	})
	offer, _ := pc.CreateOffer(nil)
	gathered := webrtc.GatheringCompletePromise(pc)
	_ = pc.SetLocalDescription(offer)
	<-gathered
	l.say2(map[string]any{"do": "offer", "sdp": pc.LocalDescription().SDP})
	l.until("an answer", func() bool { return l.answer != "" })
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: l.answer}); err != nil {
		t.Fatal(err)
	}
	l.until("it says where it can be found", func() bool { return len(l.ice) > 0 })
	l.mu.Lock()
	for _, one := range l.ice {
		_ = pc.AddICECandidate(one)
	}
	l.mu.Unlock()
	select {
	case <-came:
	case <-time.After(8 * time.Second):
		t.Fatal("no picture by the way of their own")
	}
	l.until("it says so", func() bool { return l.route == "direct" })
	_ = words.SendText(`{"do":"text","text":"直连"}`)
	l.until("it is typed", func() bool { return strings.Contains(l.did(), "text 直连\n") })

	l.mu.Lock()
	before := l.pictures
	l.mu.Unlock()
	_ = pc.Close()
	l.until("back through the Hub", func() bool { return l.pictures > before+2 && l.route == "relay" })
	if !strings.Contains(l.did(), "let go") {
		t.Error("a key could stay down")
	}
}

// A display that sleeps is given the time to wake, and one that does not is said to be missing.
func TestADisplayThatSleeps(t *testing.T) {
	old := wakesIn
	wakesIn = 600 * time.Millisecond
	t.Cleanup(func() { wakesIn = old })
	for name, wakes := range map[string]bool{"wakes": true, "stays dark": false} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "screen")
			if err := os.WriteFile(path+".state", []byte(NoDisplay), 0o600); err != nil {
				t.Fatal(err)
			}
			over, seen := make(chan string, 1), make(chan struct{}, 1)
			v := newVisit(&pretender{log: io.Discard, shows: "rest", path: path}, func([]byte) {
				select {
				case seen <- struct{}{}:
				default:
				}
			}, func([]byte) {}, func(why string) { over <- why })
			defer v.end("left")
			key, _ := ecdh.P256().GenerateKey(rand.Reader)
			v.lock, _, _ = meet(key.PublicKey().Bytes())
			v.view(asks{W: 960, H: 600})
			v.view(asks{W: 480, H: 300}) // the page was made smaller meanwhile
			if wakes {
				_ = os.Remove(path + ".state")
			}
			select {
			case why := <-over:
				if wakes || why != NoDisplay {
					t.Errorf("it ended: %q", why)
				}
			case <-seen:
				v.mu.Lock()
				defer v.mu.Unlock()
				if !wakes || v.room.w != 480 {
					t.Errorf("a picture, for %d", v.room.w)
				}
			case <-time.After(5 * time.Second):
				t.Error("nothing came of it")
			}
		})
	}
}

// One looks at a time, the last that came, and whoever is in front of the device is told.
func TestTheLastPageHasIt(t *testing.T) {
	var notices []bool
	h := &host{m: &pretender{log: io.Discard, shows: "rest"}, out: make(chan protocol.DesktopFrame, 64), notice: func(on bool) { notices = append(notices, on) }}
	over := func(want protocol.DesktopFrame) {
		t.Helper()
		if got := <-h.out; got.Viewer != want.Viewer || got.Over != want.Over {
			t.Errorf("%+v, not %+v", got, want)
		}
	}
	h.hear(protocol.DesktopFrame{Viewer: "a", Start: true})
	h.hear(protocol.DesktopFrame{Viewer: "b", Start: true})
	over(protocol.DesktopFrame{Viewer: "a", Over: "taken"})
	h.hear(protocol.DesktopFrame{Viewer: "a", Leave: true}) // it is gone already
	h.cut()
	over(protocol.DesktopFrame{Viewer: "b", Over: "cut"})
	if !slices.Equal(notices, []bool{true, false, true, false}) {
		t.Errorf("told %v", notices)
	}
}

// The rate goes down when pictures wait on their way, and up again only when it is used.
func TestThePaceFollowsTheWay(t *testing.T) {
	p, now := newPace(), time.Now()
	began := now
	run := func(seconds float64, queue time.Duration, bits int) {
		for end := now.Add(time.Duration(seconds * float64(time.Second))); now.Before(end); now = now.Add(time.Second / 60) {
			sent := now.Sub(began)
			p.came(sent, sent+20*time.Millisecond+queue, bits/8/60, false, now)
		}
	}
	run(1, 0, 1_000)
	if p.rate != first {
		t.Errorf("%d although nothing was asked of it", p.rate)
	}
	run(3, 0, first)
	up := p.rate
	if up <= first {
		t.Errorf("%d with room to spare", up)
	}
	run(2, 90*time.Millisecond, up)
	if p.rate > up/2 {
		t.Errorf("%d while all waits", p.rate)
	}
	now = now.Add(time.Second)
	low := p.rate
	p.lost(50, 100, now)
	if p.rate >= low {
		t.Errorf("%d with half of it lost", p.rate)
	}
	for range 50 {
		now = now.Add(time.Second)
		p.stuck(now)
	}
	if p.rate != slowest {
		t.Errorf("%d, never less than %d", p.rate, slowest)
	}
}

func TestPicturesAreNoLargerThanOfUse(t *testing.T) {
	for _, c := range []struct{ w, h, roomW, roomH, rate, wantW, wantH int }{
		{3440, 1440, 0, 0, fastest, 3440, 1440},
		{3440, 1440, 1720, 720, fastest, 1720, 720},
		{3440, 1440, 9000, 9000, fastest, 3440, 1440},
		{3440, 1440, 390, 844, fastest, 688, 288},
		{3456, 2234, 0, 0, 500_000, 964, 622},
	} {
		if w, h := fit(c.w, c.h, c.roomW, c.roomH, c.rate); w != c.wantW || h != c.wantH {
			t.Errorf("%+v: %d × %d", c, w, h)
		}
	}
}

type wholes struct {
	camera
	asked int
}

func (w *wholes) whole() { w.asked++ }

func TestSafariStartsOverInTime(t *testing.T) {
	for gentle, want := range map[bool]int{true: 2, false: 0} {
		cam := &wholes{}
		v := &visit{lock: &lock{}, gentle: gentle, cam: cam, pace: newPace(), stop: make(chan struct{}), route: &direct{}}
		for range 2500 {
			v.count(cam.asked > 0 && v.since >= 1000)
		}
		if cam.asked != want {
			t.Errorf("gentle %v: asked %d times", gentle, cam.asked)
		}
	}
}
