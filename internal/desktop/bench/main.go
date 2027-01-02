//go:build deskbench

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"

	"github.com/open-alex/alex/internal/desktop"
)

const playout = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"

func cpu() time.Duration {
	var u syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &u)
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

type told struct {
	N     uint32  `json:"n"`
	Clock float64 `json:"clock"`
}

func main() {
	addr := flag.String("listen", "127.0.0.1:18500", "")
	dir := flag.String("dir", "/tmp/rd-proto", "")
	udp := flag.Int("udp", 18501, "")
	flag.Parse()
	var mu sync.Mutex
	begin := func(r *http.Request, out func(desktop.Picture)) (*desktop.Pattern, func()) {
		q := r.URL.Query()
		num := func(k string, d int) int { v := d; fmt.Sscan(q.Get(k), &v); return v }
		p := &desktop.Pattern{W: num("w", 3440), H: num("h", 1440), Load: q.Get("load"), Tail: q.Get("tail") != ""}
		if err := p.Start(*dir+"/page.png", num("fps", 60), num("rate", 20)*1000000, out); err != nil {
			log.Fatal(err)
		}
		c, t := cpu(), time.Now()
		return p, sync.OnceFunc(func() {
			mu.Lock()
			defer mu.Unlock()
			p.Stop()
			el := time.Since(t).Seconds()
			n := max(p.N.Load(), 1)
			fmt.Printf("DEVICE mode=%s load=%s rate=%s size=%dx%d frames=%.1f/s encode=%.1fms mbps=%.1f cpu=%.1f%% (drawing %.1f%% off)\n", q.Get("mode"), q.Get("load"), q.Get("rate"), p.W, p.H,
				float64(n)/el, float64(p.Ms.Load())/1000/float64(n), float64(p.Bytes.Load())*8/el/1e6, 100*(cpu()-c-time.Duration(p.Spent.Load())).Seconds()/el, 100*time.Duration(p.Spent.Load()).Seconds()/el)
		})
	}
	hear := func(p *desktop.Pattern, raw []byte, back func([]byte)) {
		var t told
		_ = json.Unmarshal(raw, &t)
		if t.Clock != 0 {
			b, _ := json.Marshal(map[string]float64{"clock": t.Clock, "here": float64(time.Now().UnixMicro()) / 1000})
			back(b)
			return
		}
		p.Asked.Store(t.N)
	}
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, *dir+"/view.html") })
	http.HandleFunc("/result", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		fmt.Printf("PAGE %s\n", b)
	})
	frame := func(p desktop.Picture) []byte {
		b := make([]byte, 9, 9+len(p.Data))
		if p.Key {
			b[0] = 1
		}
		binary.BigEndian.PutUint64(b[1:], uint64(p.At.Microseconds()))
		return append(b, p.Data...)
	}
	// What the Hub does today: every frame is JSON with base64 on its way in.
	relay := func(up *websocket.Conn, w http.ResponseWriter, r *http.Request) {}
	_ = relay
	http.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		send := func(b []byte) { _ = c.Write(ctx, websocket.MessageBinary, b) }
		if r.URL.Query().Get("mode") == "c" { // through a hub
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				d, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				d.SetReadLimit(64 << 20)
				for {
					_, raw, err := d.Read(r.Context())
					if err != nil {
						return
					}
					var m struct{ Data []byte }
					_ = json.Unmarshal(raw, &m)
					_ = c.Write(ctx, websocket.MessageBinary, m.Data)
				}
			}))
			defer hub.Close()
			d, _, err := websocket.Dial(ctx, strings.Replace(hub.URL, "http", "ws", 1), nil)
			if err != nil {
				return
			}
			defer d.CloseNow()
			send = func(b []byte) {
				raw, _ := json.Marshal(struct{ Data []byte }{b})
				_ = d.Write(ctx, websocket.MessageText, raw)
			}
		}
		// The newest pictures wait here; what is too late is dropped up to a whole one.
		q := make(chan desktop.Picture, 2)
		var p *desktop.Pattern
		wait := false
		p, end := begin(r, func(x desktop.Picture) {
			if wait && !x.Key {
				return
			}
			select {
			case q <- x:
				wait = false
			default:
				wait = true
				p.Key()
			}
		})
		defer end()
		go func() {
			for x := range q {
				send(frame(x))
			}
		}()
		for {
			_, raw, err := c.Read(ctx)
			if err != nil {
				return
			}
			hear(p, raw, func(b []byte) { _ = c.Write(context.Background(), websocket.MessageText, b) })
		}
	})
	http.HandleFunc("/offer", func(w http.ResponseWriter, r *http.Request) {
		media := r.URL.Query().Get("mode") == "a"
		me := &webrtc.MediaEngine{}
		must(me.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=640034", RTCPFeedback: []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "transport-cc"}}}, PayloadType: 102}, webrtc.RTPCodecTypeVideo))
		must(me.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: playout}, webrtc.RTPCodecTypeVideo))
		ir := &interceptor.Registry{}
		must(webrtc.RegisterDefaultInterceptors(me, ir))
		se := webrtc.SettingEngine{}
		must(se.SetEphemeralUDPPortRange(uint16(*udp), uint16(*udp)+50))
		se.SetIncludeLoopbackCandidate(true)
		pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{})
		must(err)
		var offer webrtc.SessionDescription
		must(json.NewDecoder(r.Body).Decode(&offer))
		var track *webrtc.TrackLocalStaticRTP
		var sender *webrtc.RTPSender
		if media {
			track, _ = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264}, "screen", "screen")
			sender, err = pc.AddTrack(track)
			must(err)
		}
		pc.OnDataChannel(func(dc *webrtc.DataChannel) {
			if dc.Label() != "input" {
				return
			}
			var p *desktop.Pattern
			var end func()
			dc.OnOpen(func() {
				if media {
					pk := rtp.NewPacketizer(1200, 102, 1, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000)
					ext := uint8(0)
					for _, e := range sender.GetParameters().HeaderExtensions {
						if e.URI == playout {
							ext = uint8(e.ID)
						}
					}
					p, end = begin(r, func(x desktop.Picture) {
						ps := pk.Packetize(x.Data, 0)
						for _, one := range ps {
							one.Timestamp = uint32(x.At.Microseconds() * 90 / 1000)
							if ext != 0 {
								_ = one.Header.SetExtension(ext, []byte{0, 0, 0})
							}
							_ = track.WriteRTP(one)
						}
					})
					go func() {
						for {
							ps, _, err := sender.ReadRTCP()
							if err != nil {
								return
							}
							for _, one := range ps {
								if _, ok := one.(*rtcp.PictureLossIndication); ok {
									p.Key()
								}
							}
						}
					}()
				} else {
					var video *webrtc.DataChannel
					ordered := true
					video, err = pc.CreateDataChannel("video", &webrtc.DataChannelInit{Ordered: &ordered})
					must(err)
					video.OnOpen(func() {
						wait := false
						p, end = begin(r, func(x desktop.Picture) {
							if wait && !x.Key {
								return
							}
							if video.BufferedAmount() > 400000 {
								wait = true
								p.Key()
								return
							}
							wait = false
							b := frame(x)
							for i := 0; i < len(b); i += 16000 { // one message may not be larger
								part := b[i:min(i+16000, len(b))]
								last := byte(0)
								if i+16000 >= len(b) {
									last = 1
								}
								_ = video.Send(append([]byte{last}, part...))
							}
						})
					})
				}
			})
			dc.OnMessage(func(m webrtc.DataChannelMessage) {
				if p != nil {
					hear(p, m.Data, func(b []byte) { _ = dc.SendText(string(b)) })
				}
			})
			dc.OnClose(func() {
				if end != nil {
					end()
				}
				_ = pc.Close()
			})
		})
		must(pc.SetRemoteDescription(offer))
		ans, err := pc.CreateAnswer(nil)
		must(err)
		done := webrtc.GatheringCompletePromise(pc)
		must(pc.SetLocalDescription(ans))
		<-done
		_ = json.NewEncoder(w).Encode(pc.LocalDescription())
	})
	log.Fatal(http.ListenAndServe(*addr, nil))
}

func must(err error) {
	if err != nil {
		log.Panic(err)
	}
}
