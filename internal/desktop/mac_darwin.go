package desktop

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The frameworks of the system are called without cgo, so that the program is still built
// for every platform from any of them, and the Mac knows one program with one signature.

type (
	id   = objc.ID
	rect struct{ X, Y, W, H float64 }
	pt   struct{ X, Y float64 }
	when struct { // CMTime
		Value int64
		Scale int32
		Flags uint32
		Epoch int64
	}
)

const frameworks = "/System/Library/Frameworks/"

var mac struct {
	once sync.Once
	err  error

	release     func(ref uintptr)
	retain      func(ref uintptr) uintptr
	poolPush    func() uintptr
	poolPop     func(pool uintptr)
	queueCreate func(label string, attr uintptr) uintptr

	// CoreMedia, CoreVideo
	sampleImage  func(sample uintptr) uintptr
	sampleTime   func(sample uintptr) when
	sampleFormat func(sample uintptr) uintptr
	sampleData   func(sample uintptr) uintptr
	sampleNotes  func(sample uintptr, create bool) uintptr
	dataLength   func(block uintptr) uintptr
	dataCopy     func(block, from, n uintptr, into unsafe.Pointer) int32
	h264Set      func(format, at uintptr, set *unsafe.Pointer, n, count *uintptr, head *int32) int32
	imageWidth   func(image uintptr) uintptr
	imageHeight  func(image uintptr) uintptr

	// VideoToolbox
	vtCreate   func(alloc uintptr, w, h int32, codec uint32, spec, image, dataAlloc, back, ref uintptr, out *uintptr) int32
	vtSet      func(session, key, value uintptr) int32
	vtPrepare  func(session uintptr) int32
	vtEncode   func(session, image uintptr, at, long when, props, ref uintptr, flags *uint32) int32
	vtEnd      func(session uintptr)
	vtComplete func(session uintptr, until when) int32

	// CoreGraphics, ApplicationServices
	mayCapture   func() bool
	askCapture   func() bool
	mayPost      func() bool
	askPost      func() bool
	trusted      func() bool
	trustedAsk   func(options uintptr) bool
	displays     func(most uint32, ids *uint32, n *uint32) int32
	attached     func(most uint32, ids *uint32, n *uint32) int32 // those that sleep among them
	bounds       func(display uint32) rect
	mainDisplay  func() uint32
	isBuiltin    func(display uint32) uint32
	isAsleep     func(display uint32) uint32
	modeOf       func(display uint32) uintptr
	modeWide     func(mode uintptr) uintptr
	modeHigh     func(mode uintptr) uintptr
	sourceCreate func(state int32) uintptr
	mouseEvent   func(source uintptr, kind uint32, at pt, button uint32) uintptr
	scrollEvent  func(source uintptr, unit uint32, wheels uint32, a, b, c int32) uintptr
	keyEvent     func(source uintptr, key uint16, down bool) uintptr
	setString    func(event, n uintptr, text *uint16)
	setFlags     func(event uintptr, flags uint64)
	setInt       func(event uintptr, field uint32, value int64)
	post         func(tap uint32, event uintptr)
	session      func() uintptr
	assertNamed  func(kind, level uintptr, why uintptr, id *uint32) int32
	assertEnd    func(id uint32) int32
	userActive   func(why uintptr, kind uint32, id *uint32) int32

	syms map[string]uintptr // the libraries, by name
}

// load binds what is used of the system, once.
func load() error {
	mac.once.Do(func() {
		defer func() {
			if r := recover(); r != nil { // purego panics for a function that is not there
				mac.err = fmt.Errorf("this macOS lacks %v", r)
			}
		}()
		mac.syms = map[string]uintptr{}
		lib := func(name, path string) uintptr {
			h, err := purego.Dlopen(path, purego.RTLD_LAZY|purego.RTLD_GLOBAL)
			if err != nil {
				panic(name)
			}
			mac.syms[name] = h
			return h
		}
		f := func(name string) uintptr { return lib(name, frameworks+name+".framework/"+name) }
		lib("objc", "/usr/lib/libobjc.A.dylib")
		sys := lib("System", "/usr/lib/libSystem.B.dylib")
		cf, cm, cv := f("CoreFoundation"), f("CoreMedia"), f("CoreVideo")
		vt, cg, as := f("VideoToolbox"), f("CoreGraphics"), f("ApplicationServices")
		io := f("IOKit")
		f("Foundation")
		f("AppKit")
		f("ScreenCaptureKit")
		bind := purego.RegisterLibFunc
		bind(&mac.release, cf, "CFRelease")
		bind(&mac.retain, cf, "CFRetain")
		bind(&mac.poolPush, mac.syms["objc"], "objc_autoreleasePoolPush")
		bind(&mac.poolPop, mac.syms["objc"], "objc_autoreleasePoolPop")
		bind(&mac.queueCreate, sys, "dispatch_queue_create")

		bind(&mac.sampleImage, cm, "CMSampleBufferGetImageBuffer")
		bind(&mac.sampleTime, cm, "CMSampleBufferGetPresentationTimeStamp")
		bind(&mac.sampleFormat, cm, "CMSampleBufferGetFormatDescription")
		bind(&mac.sampleData, cm, "CMSampleBufferGetDataBuffer")
		bind(&mac.sampleNotes, cm, "CMSampleBufferGetSampleAttachmentsArray")
		bind(&mac.dataLength, cm, "CMBlockBufferGetDataLength")
		bind(&mac.dataCopy, cm, "CMBlockBufferCopyDataBytes")
		bind(&mac.h264Set, cm, "CMVideoFormatDescriptionGetH264ParameterSetAtIndex")
		bind(&mac.imageWidth, cv, "CVPixelBufferGetWidth")
		bind(&mac.imageHeight, cv, "CVPixelBufferGetHeight")

		bind(&mac.vtCreate, vt, "VTCompressionSessionCreate")
		bind(&mac.vtSet, vt, "VTSessionSetProperty")
		bind(&mac.vtPrepare, vt, "VTCompressionSessionPrepareToEncodeFrames")
		bind(&mac.vtEncode, vt, "VTCompressionSessionEncodeFrame")
		bind(&mac.vtEnd, vt, "VTCompressionSessionInvalidate")
		bind(&mac.vtComplete, vt, "VTCompressionSessionCompleteFrames")

		bind(&mac.mayCapture, cg, "CGPreflightScreenCaptureAccess")
		bind(&mac.askCapture, cg, "CGRequestScreenCaptureAccess")
		bind(&mac.mayPost, cg, "CGPreflightPostEventAccess")
		bind(&mac.askPost, cg, "CGRequestPostEventAccess")
		bind(&mac.trusted, as, "AXIsProcessTrusted")
		bind(&mac.trustedAsk, as, "AXIsProcessTrustedWithOptions")
		bind(&mac.displays, cg, "CGGetActiveDisplayList")
		bind(&mac.attached, cg, "CGGetOnlineDisplayList")
		bind(&mac.bounds, cg, "CGDisplayBounds")
		bind(&mac.mainDisplay, cg, "CGMainDisplayID")
		bind(&mac.isBuiltin, cg, "CGDisplayIsBuiltin")
		bind(&mac.isAsleep, cg, "CGDisplayIsAsleep")
		bind(&mac.modeOf, cg, "CGDisplayCopyDisplayMode")
		bind(&mac.modeWide, cg, "CGDisplayModeGetPixelWidth")
		bind(&mac.modeHigh, cg, "CGDisplayModeGetPixelHeight")
		bind(&mac.sourceCreate, cg, "CGEventSourceCreate")
		bind(&mac.mouseEvent, cg, "CGEventCreateMouseEvent")
		bind(&mac.scrollEvent, cg, "CGEventCreateScrollWheelEvent2")
		bind(&mac.keyEvent, cg, "CGEventCreateKeyboardEvent")
		bind(&mac.setString, cg, "CGEventKeyboardSetUnicodeString")
		bind(&mac.setFlags, cg, "CGEventSetFlags")
		bind(&mac.setInt, cg, "CGEventSetIntegerValueField")
		bind(&mac.post, cg, "CGEventPost")
		bind(&mac.session, cg, "CGSessionCopyCurrentDictionary")
		bind(&mac.assertNamed, io, "IOPMAssertionCreateWithName")
		bind(&mac.assertEnd, io, "IOPMAssertionRelease")
		bind(&mac.userActive, io, "IOPMAssertionDeclareUserActivity")
	})
	return mac.err
}

var (
	selMu sync.RWMutex
	sels  = map[string]objc.SEL{}
)

func sel(name string) objc.SEL {
	selMu.RLock()
	s, ok := sels[name]
	selMu.RUnlock()
	if !ok {
		s = objc.RegisterName(name)
		selMu.Lock()
		sels[name] = s
		selMu.Unlock()
	}
	return s
}

func class(name string) id { return id(objc.GetClass(name)) }

// at reads what an address of the system points to. The address is not one of Go.
func at[T any](address uintptr) T { return **(**T)(unsafe.Pointer(&address)) }

// named is a constant of a framework that holds an object.
func named(lib, name string) uintptr {
	address, err := purego.Dlsym(mac.syms[lib], name)
	if err != nil || address == 0 {
		return 0
	}
	return at[uintptr](address)
}

func text(s string) id { return class("NSString").Send(sel("stringWithUTF8String:"), s) }

func number[T int | float64 | bool](v T) id {
	switch v := any(v).(type) {
	case int:
		return class("NSNumber").Send(sel("numberWithLongLong:"), int64(v))
	case float64:
		return class("NSNumber").Send(sel("numberWithDouble:"), v)
	default:
		return class("NSNumber").Send(sel("numberWithBool:"), v)
	}
}

func dict(pairs ...uintptr) id {
	d := class("NSMutableDictionary").Send(sel("dictionary"))
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i] != 0 {
			d.Send(sel("setObject:forKey:"), id(pairs[i+1]), id(pairs[i]))
		}
	}
	return d
}

func said(e id) error {
	if e == 0 {
		return nil
	}
	return fmt.Errorf("%s (%d)", objc.Send[string](e.Send(sel("localizedDescription")), sel("UTF8String")), objc.Send[int64](e, sel("code")))
}

// pooled frees what the system lends out while f runs.
func pooled(f func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := mac.poolPush()
	defer mac.poolPop(pool)
	f()
}

var errNoScreen = errors.New("no screen")
