package node

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/open-alex/alex/internal/desktop"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// A Mac lets a program do some things only after somebody in front of it has said so. That is
// best done while he sets the device up: later he may be far away from it.

func consentsHere() string {
	if runtime.GOOS == "darwin" || os.Getenv(PretendDesktop) != "" {
		return protocol.WayOpen
	}
	return protocol.WayNone
}

// The page of the system settings on which each of them is given.
var consentPage = map[string]string{
	protocol.ConsentFiles:   "Privacy_AllFiles",
	protocol.ConsentScreen:  "Privacy_ScreenCapture",
	protocol.ConsentHands:   "Privacy_Accessibility",
	protocol.ConsentControl: "Privacy_Accessibility",
}

func (d *Daemon) consents(ctx context.Context) func(protocol.ConsentsParams) (any, error) {
	return func(p protocol.ConsentsParams) (any, error) {
		if consentsHere() != protocol.WayOpen {
			return protocol.Consents{}, nil
		}
		if p.Ask != "" {
			if err := d.askConsent(ctx, p.Ask); err != nil {
				return nil, err
			}
		}
		return d.consentsNow(ctx)
	}
}

// consentsNow only looks. Nothing of it shows on the device, and it leaves nothing there.
func (d *Daemon) consentsNow(ctx context.Context) (all protocol.Consents, err error) {
	exe, err := os.Executable()
	if err != nil {
		return all, err
	}
	// A program that this one starts is taken for it, and sees what was allowed since.
	look, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(look, exe, "desktop", "allowed").Output() // #nosec G204 -- this program itself
	var own desktop.Allowance
	if err == nil {
		err = json.Unmarshal(raw, &own)
	}
	if err != nil {
		return all, err
	}
	all.System = macVersion(ctx)
	add := func(name, program, state string) {
		all.Consents = append(all.Consents, protocol.Consent{Name: name, State: state, Program: program})
	}
	given := func(yes bool) string {
		if yes {
			return protocol.ConsentGiven
		}
		return protocol.ConsentMissing
	}
	add(protocol.ConsentFiles, exe, own.Files)
	if d.mayOpen() {
		// The program for the screen is not made before he asks for it.
		program, h := d.desktopPath(), desktop.Standing{}
		if _, missing := os.Stat(program); missing == nil || os.Getenv(PretendDesktop) != "" {
			if _, h, err = d.desktopState(ctx); err != nil {
				return all, err
			}
			if d.desktopOn() {
				all.Desktop = wayOf(h.State)
			}
		}
		add(protocol.ConsentScreen, program, given(h.Sees))
		add(protocol.ConsentHands, program, given(h.Types))
	}
	add(protocol.ConsentControl, exe, given(own.Control))
	return all, nil
}

// askConsent has the system put the question on the screen of this device and opens the page
// of its settings where the answer goes.
func (d *Daemon) askConsent(ctx context.Context, name string) error {
	page, ok := consentPage[name]
	if !ok {
		return say.Errorf("没有「%s」这项系统授权", name)
	}
	program, err := os.Executable()
	verb := "allow"
	if name == protocol.ConsentScreen || name == protocol.ConsentHands {
		if !d.mayOpen() {
			return say.Errorf("这台设备限定了工作目录，不能打开远程桌面")
		}
		program, err = d.desktopProgram(ctx)
		verb = "ask"
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, program, "desktop", verb, name).CombinedOutput(); err != nil { // #nosec G204 -- this program itself
		Log.Printf("%q could not have its system ask for %s: %v %s", d.cfg.NodeName, name, err, out)
	}
	if os.Getenv(PretendDesktop) != "" {
		return nil
	}
	if out, err := exec.CommandContext(ctx, "open", "x-apple.systempreferences:com.apple.preference.security?"+page).CombinedOutput(); err != nil { // #nosec G204 -- one of four pages
		Log.Printf("%q could not open its system settings: %v %s", d.cfg.NodeName, err, out)
		return say.Errorf("没能在那台设备上打开系统设置，请到它的「系统设置 → 隐私与安全性」里点")
	}
	return nil
}
