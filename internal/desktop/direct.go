package desktop

import (
	"encoding/binary"
	"encoding/json"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
)

// Two headers that go along with every packet: that a picture is to be shown at once, and
// a number by which the page says when each one came.
const (
	atOnce   = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"
	counted  = "http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01"
	tooLarge = 1180 // for one packet
)

// Stuns tell the two ends how each looks from outside. They learn its address, and nothing
// of what goes on. The page has them from here.
var Stuns = []string{"stun:stun.chat.bilibili.com:3478", "stun:stun.cloudflare.com:3478", "stun:stun.l.google.com:19302"}

func outside() []webrtc.ICEServer {
	if len(Stuns) == 0 {
		return nil
	}
	return []webrtc.ICEServer{{URLs: Stuns}}
}

// direct is a way from this device to the page with nothing of Alex between.
type direct struct {
	v      *visit
	pc     *webrtc.PeerConnection
	track  *webrtc.TrackLocalStaticRTP
	sender *webrtc.RTPSender
	pack   rtp.Packetizer
	once   sync.Once

	mu           sync.Mutex
	words        *webrtc.DataChannel
	delay, count uint8 // the numbers of the two headers here
	next         uint16
	flying       [1 << 12]flown // by the number of the packet
	early        []webrtc.ICECandidateInit
	ready        bool
}

// flown is a packet on its way.
type flown struct {
	n    uint32 // its picture
	seq  uint16
	last bool // of the picture
	used bool
}

func answerTo(v *visit, sdp string) (*direct, string, error) {
	media := &webrtc.MediaEngine{}
	feedback := []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "transport-cc"}}
	// The same pictures under each name that browsers know them by.
	for i, profile := range []string{"640c34", "640034", "4d0034", "42e034"} {
		if err := media.RegisterCodec(webrtc.RTPCodecParameters{PayloadType: webrtc.PayloadType(102 + i), RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType: webrtc.MimeTypeH264, ClockRate: 90000, RTCPFeedback: feedback,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=" + profile,
		}}, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, "", err
		}
	}
	for _, uri := range []string{atOnce, counted} {
		if err := media.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: uri}, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, "", err
		}
	}
	between := &interceptor.Registry{}
	if err := webrtc.ConfigureNack(media, between); err != nil {
		return nil, "", err
	}
	if err := webrtc.ConfigureRTCPReports(between); err != nil {
		return nil, "", err
	}
	set := webrtc.SettingEngine{}
	set.SetICETimeouts(3*time.Second, 6*time.Second, time.Second)
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(media), webrtc.WithInterceptorRegistry(between), webrtc.WithSettingEngine(set)).
		NewPeerConnection(webrtc.Configuration{ICEServers: outside()})
	if err != nil {
		return nil, "", err
	}
	d := &direct{v: v, pc: pc}
	fail := func(err error) (*direct, string, error) {
		d.close()
		return nil, "", err
	}
	if d.track, err = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264}, "screen", "screen"); err != nil {
		return fail(err)
	}
	if d.sender, err = pc.AddTrack(d.track); err != nil {
		return fail(err)
	}
	d.pack = rtp.NewPacketizer(tooLarge, 0, rand.Uint32(), &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000)
	pc.OnDataChannel(func(c *webrtc.DataChannel) {
		c.OnMessage(func(m webrtc.DataChannelMessage) { v.hear(m.Data, d) })
		if c.Label() == "words" {
			c.OnOpen(func() {
				d.mu.Lock()
				d.words = c
				d.mu.Unlock()
				v.found(d)
			})
			c.OnClose(func() { go v.broken(d) })
		}
	})
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateDisconnected || s == webrtc.PeerConnectionStateFailed {
			go v.broken(d)
		}
	})
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		d.mu.Lock()
		if !d.ready {
			d.early = append(d.early, c.ToJSON())
			d.mu.Unlock()
			return
		}
		d.mu.Unlock()
		v.say(map[string]any{"ice": c.ToJSON()})
	})
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}); err != nil {
		return fail(err)
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return fail(err)
	}
	if err = pc.SetLocalDescription(answer); err != nil {
		return fail(err)
	}
	for _, e := range d.sender.GetParameters().HeaderExtensions {
		switch e.URI {
		case atOnce:
			if !v.gentle {
				d.delay = uint8(e.ID)
			}
		case counted:
			d.count = uint8(e.ID)
		}
	}
	go d.listen()
	return d, answer.SDP, nil
}

// start tells the page where this device can be found, once it knows the answer.
func (d *direct) start() {
	d.mu.Lock()
	early := d.early
	d.early, d.ready = nil, true
	d.mu.Unlock()
	for _, c := range early {
		d.v.say(map[string]any{"ice": c})
	}
}

func (d *direct) candidate(raw json.RawMessage) {
	var c webrtc.ICECandidateInit
	if json.Unmarshal(raw, &c) == nil && c.Candidate != "" {
		_ = d.pc.AddICECandidate(c)
	}
}

func (d *direct) close() { d.once.Do(func() { go func() { _ = d.pc.Close() }() }) }

func (d *direct) say(raw []byte) bool {
	d.mu.Lock()
	c := d.words
	d.mu.Unlock()
	return c != nil && c.ReadyState() == webrtc.DataChannelStateOpen && c.SendText(string(raw)) == nil
}

func (d *direct) picture(n uint32, p picture) {
	d.mu.Lock()
	defer d.mu.Unlock()
	packets := d.pack.Packetize(p.data, 0)
	for i, one := range packets {
		one.Timestamp = uint32(p.at.Microseconds() * 9 / 100)
		if d.delay != 0 {
			_ = one.Header.SetExtension(d.delay, []byte{0, 0, 10}) // none at least, 100 ms at most
		}
		if d.count != 0 {
			_ = one.Header.SetExtension(d.count, binary.BigEndian.AppendUint16(nil, d.next))
			d.flying[int(d.next)%len(d.flying)] = flown{n: n, seq: d.next, last: i == len(packets)-1, used: true}
			d.next++
		}
		_ = d.track.WriteRTP(one)
	}
}

// listen hears what the page says of the packets.
func (d *direct) listen() {
	var asked time.Time
	for {
		packets, _, err := d.sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, p := range packets {
			switch p := p.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				if time.Since(asked) > 250*time.Millisecond {
					asked = time.Now()
					d.v.hear([]byte(`{"do":"whole"}`), d)
				}
			case *rtcp.TransportLayerCC:
				d.arrived(p)
			}
		}
	}
}

// arrived reads which packets came, and when.
func (d *direct) arrived(p *rtcp.TransportLayerCC) {
	clock := time.Duration(p.ReferenceTime) * 64 * time.Millisecond
	seq, delta, all, gone := p.BaseSequenceNumber, 0, 0, 0
	type there struct {
		n  uint32
		at time.Duration
	}
	var came []there
	one := func(symbol uint16) {
		if all == int(p.PacketStatusCount) {
			return
		}
		all++
		if symbol == rtcp.TypeTCCPacketNotReceived {
			gone++
		} else if delta < len(p.RecvDeltas) {
			clock += time.Duration(p.RecvDeltas[delta].Delta) * time.Microsecond
			delta++
			d.mu.Lock()
			if f := d.flying[int(seq)%len(d.flying)]; f.used && f.seq == seq && f.last {
				came = append(came, there{f.n, clock})
			}
			d.mu.Unlock()
		}
		seq++
	}
	for _, chunk := range p.PacketChunks {
		switch c := chunk.(type) {
		case *rtcp.RunLengthChunk:
			for range c.RunLength {
				one(c.PacketStatusSymbol)
			}
		case *rtcp.StatusVectorChunk:
			for _, s := range c.SymbolList {
				one(s)
			}
		}
	}
	for _, t := range came {
		d.v.came(t.n, t.at)
	}
	d.v.mu.Lock()
	d.v.pace.lost(gone, all, time.Now())
	d.v.mu.Unlock()
}
