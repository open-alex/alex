package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// oldBot is an additional bot of the release before profiles. It was written by
// hand into feishu-bots.json, and nothing connects those any more.
type oldBot struct {
	Name  string `json:"name"`
	AppID string `json:"app_id"`
}

const oldBotSettled = "old-bot-settled:"

// oldBots are the ones the owner has neither scanned again nor said no to. The
// file itself is only ever read.
func oldBots(ctx context.Context, h *Hub) ([]oldBot, error) {
	left := []oldBot{}
	if !filepath.IsAbs(h.cfg.HomeDir) {
		return left, nil
	}
	data, err := os.ReadFile(filepath.Join(h.cfg.HomeDir, "feishu-bots.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return left, nil
	}
	var listed []oldBot
	if err == nil {
		err = json.Unmarshal(data, &listed)
	}
	if err != nil {
		// The release before ran none of them either with a file like this.
		feishuLog("读不出以前手写的机器人清单 feishu-bots.json: %v", err)
		return left, nil
	}
	profiles, err := h.store.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{"": true, h.GetFeishuConfig(ctx).AppID: true}
	for _, p := range profiles {
		known[p.Bot.AppID] = true
	}
	for _, b := range listed {
		if b.AppID = strings.TrimSpace(b.AppID); known[b.AppID] {
			continue
		}
		known[b.AppID] = true
		_, err := h.store.GetSystemState(ctx, oldBotSettled+b.AppID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err != nil {
			name := []rune(cmp.Or(strings.TrimSpace(b.Name), b.AppID))
			left = append(left, oldBot{strings.TrimSpace(string(name[:min(len(name), maxProfileName)])), b.AppID})
		}
	}
	return left, nil
}

// settleOldBot keeps one of them from being brought up again.
func settleOldBot(ctx context.Context, h *Hub, left []oldBot, which func(oldBot) bool) error {
	i := slices.IndexFunc(left, which)
	if i < 0 {
		return nil
	}
	return h.store.SetSystemState(ctx, oldBotSettled+left[i].AppID, "1")
}

func dismissOldBot(ctx context.Context, h *Hub, app string) error {
	left, err := oldBots(ctx, h)
	if err != nil {
		return err
	}
	return settleOldBot(ctx, h, left, func(b oldBot) bool { return b.AppID == app })
}

// replaceOldBot notes which of them the bot a profile just got stands in for:
// the same application, or else the one of that name.
func replaceOldBot(ctx context.Context, h *Hub, left []oldBot, app, name string) {
	same := func(b oldBot) bool { return b.AppID == app }
	if !slices.ContainsFunc(left, same) {
		same = func(b oldBot) bool { return b.Name == name }
	}
	if err := settleOldBot(ctx, h, left, same); err != nil {
		feishuLog("「%s」已经扫好码，但没能记下来，机器人页面还会提示一次: %v", name, err)
	}
}

// logOldBots says at the start what did not come along.
func logOldBots(ctx context.Context, h *Hub) {
	left, err := oldBots(ctx, h)
	if err != nil {
		feishuLog("没能核对以前手写的机器人: %v", err)
	}
	for _, b := range left {
		feishuLog("以前手写在 feishu-bots.json 里的「%s」没有连接，升级后要在机器人页面重新扫码才能接着用", b.Name)
	}
}
