package desktop

import (
	"encoding/binary"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// encoder has the chip make H.264 of pictures, one at a time and none held back.
type encoder struct {
	session uintptr
	key     atomic.Bool // the next one has to stand alone
	w, h    int
	rate    int
	fps     int
	out     func(picture)
	idle    func(made bool) // after each picture, and when it left one out

	mu   sync.Mutex
	over bool
	warm bool // it has made one
}

const h264 = 0x61766331 // avc1

var (
	encoders  sync.Map // by number, for a callback gets no Go pointer
	encoderID atomic.Uintptr
	encoded   = sync.OnceValue(func() uintptr { return purego.NewCallback(fromEncoder) })
	shots     sync.Map // when the pictures on their way through an encoder were taken
	shotID    atomic.Uintptr
)

func newEncoder(w, h, fps, rate int, out func(picture), idle func(made bool)) (*encoder, error) {
	if err := load(); err != nil {
		return nil, err
	}
	e := &encoder{w: w, h: h, out: out, idle: idle, rate: rate, fps: fps}
	n := encoderID.Add(1)
	var status int32
	pooled(func() {
		spec := dict(
			named("VideoToolbox", "kVTVideoEncoderSpecification_EnableLowLatencyRateControl"), uintptr(number(true)),
			named("VideoToolbox", "kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder"), uintptr(number(true)),
		)
		encoders.Store(n, e)
		status = mac.vtCreate(0, int32(w), int32(h), h264, uintptr(spec), 0, 0, encoded(), n, &e.session)
		if status != 0 {
			return
		}
		set := func(key string, value uintptr) { mac.vtSet(e.session, named("VideoToolbox", key), value) }
		set("kVTCompressionPropertyKey_RealTime", uintptr(number(true)))
		set("kVTCompressionPropertyKey_AllowFrameReordering", uintptr(number(false)))
		set("kVTCompressionPropertyKey_PrioritizeEncodingSpeedOverQuality", uintptr(number(true)))
		set("kVTCompressionPropertyKey_ProfileLevel", named("VideoToolbox", "kVTProfileLevel_H264_High_AutoLevel"))
		set("kVTCompressionPropertyKey_ExpectedFrameRate", uintptr(number(fps)))
		set("kVTCompressionPropertyKey_MaxKeyFrameInterval", uintptr(number(1<<30))) // only when asked for
		set("kVTCompressionPropertyKey_ColorPrimaries", named("CoreVideo", "kCVImageBufferColorPrimaries_ITU_R_709_2"))
		set("kVTCompressionPropertyKey_TransferFunction", named("CoreVideo", "kCVImageBufferTransferFunction_ITU_R_709_2"))
		set("kVTCompressionPropertyKey_YCbCrMatrix", named("CoreVideo", "kCVImageBufferYCbCrMatrix_ITU_R_709_2"))
		set("kVTCompressionPropertyKey_AverageBitRate", uintptr(number(rate)))
		status = mac.vtPrepare(e.session)
	})
	if status != 0 {
		encoders.Delete(n)
		return nil, fmt.Errorf("the encoder said %d", status)
	}
	e.key.Store(true)
	return e, nil
}

// pace changes how many bits a second it may use.
func (e *encoder) pace(rate int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.over || rate == e.rate {
		return
	}
	e.rate = rate
	pooled(func() {
		mac.vtSet(e.session, named("VideoToolbox", "kVTCompressionPropertyKey_AverageBitRate"), uintptr(number(rate)))
	})
}

func (e *encoder) encode(image uintptr, at time.Duration, captured time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.over {
		return nil
	}
	shot := shotID.Add(1)
	shots.Store(shot, [2]time.Time{captured, time.Now()})
	var props id
	var status int32
	pooled(func() {
		if e.key.Swap(false) {
			props = dict(named("VideoToolbox", "kVTEncodeFrameOptionKey_ForceKeyFrame"), uintptr(number(true)))
		}
		t := when{Value: int64(at), Scale: int32(time.Second), Flags: 1}
		status = mac.vtEncode(e.session, image, t, when{}, uintptr(props), shot, nil)
	})
	if status != 0 {
		shots.Delete(shot)
		return fmt.Errorf("the encoder said %d", status)
	}
	return nil
}

func (e *encoder) end() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.over {
		return
	}
	e.over = true
	mac.vtComplete(e.session, when{Flags: 1 | 1<<2, Value: math.MaxInt64, Scale: 1})
	mac.vtEnd(e.session)
	mac.release(e.session)
	encoders.Range(func(n, of any) bool {
		if of == e {
			encoders.Delete(n)
		}
		return true
	})
}

func fromEncoder(ref, shot uintptr, status int32, _ uint32, sample uintptr) uintptr {
	now := time.Now()
	captured, _ := shots.LoadAndDelete(shot)
	of, ok := encoders.Load(ref)
	if !ok {
		return 0
	}
	e, made := of.(*encoder), false
	defer func() { e.idle(made) }()
	if status != 0 || sample == 0 { // it leaves one out now and then to keep to the rate
		return 0
	}
	t := mac.sampleTime(sample) // as encode gave it
	p := picture{encoded: now, w: e.w, h: e.h, at: time.Duration(t.Value)}
	if when, ok := captured.([2]time.Time); ok {
		if p.captured = when[0]; e.warm {
			p.encodedFrom = when[1]
		}
	}
	block := mac.sampleData(sample)
	n := mac.dataLength(block)
	if block == 0 || n == 0 {
		return 0
	}
	raw := make([]byte, n)
	if mac.dataCopy(block, 0, n, unsafe.Pointer(&raw[0])) != 0 {
		return 0
	}
	// Every unit has its length before it. A browser wants a mark there, as long.
	for i := 0; i+4 <= len(raw); {
		long := int(binary.BigEndian.Uint32(raw[i:]))
		if long <= 0 || i+4+long > len(raw) {
			return 0
		}
		copy(raw[i:], []byte{0, 0, 0, 1})
		p.key = p.key || raw[i+4]&31 == 5
		i += 4 + long
	}
	p.data = raw
	if p.key {
		p.data = append(headers(mac.sampleFormat(sample)), raw...)
	}
	e.warm = true // pictures come out one after the other
	e.out(p)
	made = true
	return 0
}

// headers are what a decoder has to know before the first picture.
func headers(format uintptr) []byte {
	var all []byte
	for i := uintptr(0); i < 2; i++ {
		var set unsafe.Pointer
		var n uintptr
		if mac.h264Set(format, i, &set, &n, nil, nil) != 0 || n == 0 {
			return nil
		}
		all = append(append(all, 0, 0, 0, 1), unsafe.Slice((*byte)(set), n)...)
	}
	return all
}
