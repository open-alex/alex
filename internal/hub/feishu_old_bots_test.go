package hub

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The release before profiles read its additional bots from a list by hand. What
// is on it stops with the upgrade, so the page has to say which ones.
func TestBotsOfTheListByHandAreNamedUntilDealtWith(t *testing.T) {
	p := newProfilePage(t, nil)
	file := filepath.Join(p.h.cfg.HomeDir, "feishu-bots.json")
	left := func(want ...string) {
		t.Helper()
		w := p.call("GET", "/old-bots", nil)
		var rows []map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &rows); w.Code != 200 || err != nil {
			t.Fatalf("%d %s %v", w.Code, w.Body, err)
		}
		var got []string
		for _, row := range rows {
			if len(row) != 2 {
				t.Fatalf("more than the page needs got out: %v", row)
			}
			got = append(got, row["name"]+" "+row["app_id"])
		}
		if !slices.Equal(got, want) {
			t.Fatalf("named %q, want %q", got, want)
		}
	}
	left() // nobody had such a list
	taken := p.scan(p.create("先扫好的"))
	long := strings.Repeat("长", 40)
	row := func(name, app string) map[string]any {
		return map[string]any{"name": name, "app_id": app, "owner_open_id": "ou_me", "persona": "chief-of-staff", "allowed_chat_ids": []string{"oc_x"}}
	}
	body, err := json.Marshal([]map[string]any{
		row("支付答疑", "cli_pay"), row("支付答疑", "cli_pay2"), row(long, "cli_long"), row("值班", "cli_duty"), row("用旧应用", "cli_kept"),
		row("主机器人", p.h.GetFeishuConfig(t.Context()).AppID), row("没写应用", ""), row("以前叫别的", taken), row("写了两遍", "cli_duty"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = p.h.StartFeishu(t.Context()); err != nil {
		t.Fatal(err)
	}
	short := strings.Repeat("长", 32) // as long as the name of a profile may be
	left("支付答疑 cli_pay", "支付答疑 cli_pay2", short+" cli_long", "值班 cli_duty", "用旧应用 cli_kept")

	// He does not want this one, and is not asked again.
	p.do("DELETE", "/old-bots/cli_duty", nil, nil)
	left("支付答疑 cli_pay", "支付答疑 cli_pay2", short+" cli_long", "用旧应用 cli_kept")
	// A profile alone answers nobody. A scan takes the place of one of the two.
	id := p.create("支付答疑")
	left("支付答疑 cli_pay", "支付答疑 cli_pay2", short+" cli_long", "用旧应用 cli_kept")
	p.scan(id)
	left("支付答疑 cli_pay2", short+" cli_long", "用旧应用 cli_kept")
	p.scan(p.create(short))
	left("支付答疑 cli_pay2", "用旧应用 cli_kept")
	// Under another name, but with the very application of the list.
	p.town.again = "kept"
	other := p.create("改了名字")
	var start FeishuRegistrationStartView
	p.do("POST", "/"+other+"/bot", nil, &start)
	p.town.mu.Lock()
	p.town.waiting[fmt.Sprint("dev", p.town.scans)] = false
	p.town.mu.Unlock()
	p.do("GET", "/"+other+"/bot/"+start.SessionID, nil, nil)
	p.town.again = ""
	left("支付答疑 cli_pay2")
	// What was dealt with does not come back with the end of its profile.
	p.do("DELETE", "/"+other, nil, nil)
	p.do("DELETE", "/"+id, nil, nil)
	if err = p.h.StartFeishu(t.Context()); err != nil {
		t.Fatal(err)
	}
	left("支付答疑 cli_pay2")
	if now, err := os.ReadFile(file); err != nil || string(now) != string(body) {
		t.Fatalf("the list by hand was touched: %s %v", now, err)
	}

	// With a file like this the release before connected none of them.
	if err = os.WriteFile(file, []byte(`[{"name":`), 0o600); err != nil {
		t.Fatal(err)
	}
	left()
}
