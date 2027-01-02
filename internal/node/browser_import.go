package node

import (
	"context"
	"encoding/json"

	"github.com/open-alex/alex/internal/browser"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// browserReady is the same for every method here: only a device that has a browser open
// takes part in an import.
func (d *Daemon) browserReady() error {
	if d.browserAccess() != protocol.BrowserOpen {
		return say.Errorf("这台设备没有开放浏览器")
	}
	return nil
}

func (d *Daemon) browserSources(_ struct{}) (any, error) {
	if err := d.browserReady(); err != nil {
		return nil, err
	}
	return browser.Sources(), nil
}

func (d *Daemon) browserSites(ctx context.Context) func(protocol.BrowserSitesParams) (any, error) {
	return func(p protocol.BrowserSitesParams) (any, error) {
		if err := d.browserReady(); err != nil {
			return nil, err
		}
		return browser.Sites(ctx, p.Source)
	}
}

// browserKey makes a box on this, the receiving device, and gives out its public key.
func (d *Daemon) browserKey(_ struct{}) (any, error) {
	if err := d.browserReady(); err != nil {
		return nil, err
	}
	key, err := d.boxes.Key()
	if err != nil {
		return nil, err
	}
	return protocol.BrowserTakeResult{Sealed: key}, nil
}

// browserTake runs on the giving device: it reads what he chose and shuts it for the
// receiving device, which alone can open it.
func (d *Daemon) browserTake(ctx context.Context) func(protocol.BrowserTakeParams) (any, error) {
	return func(p protocol.BrowserTakeParams) (any, error) {
		if err := d.browserReady(); err != nil {
			return nil, err
		}
		var want browser.Want
		if err := json.Unmarshal(p.Want, &want); err != nil {
			return nil, err
		}
		taken, err := browser.Take(ctx, want)
		if err != nil {
			return nil, err
		}
		sealed, err := browser.Seal(p.To, taken)
		if err != nil {
			return nil, err
		}
		return protocol.BrowserTakeResult{Sealed: sealed}, nil
	}
}

// browserBring runs on the receiving device: it opens the box and puts it into the browser.
func (d *Daemon) browserBring(ctx context.Context) func(protocol.BrowserBringParams) (any, error) {
	return func(p protocol.BrowserBringParams) (any, error) {
		if err := d.browserReady(); err != nil {
			return nil, err
		}
		var taken browser.Taken
		if err := d.boxes.Open(p.Key, p.Sealed, &taken); err != nil {
			return nil, say.Errorf("这次导入的数据打不开了，请重试")
		}
		k, err := browser.Reach(ctx, d.cfg.NodeDir)
		if err != nil {
			return nil, err
		}
		return k.Import(ctx, taken)
	}
}
