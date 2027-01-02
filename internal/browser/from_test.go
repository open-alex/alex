package browser

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// hisChrome is a home in which Chrome was used: signed in to two sites, one of them only
// until it is closed, with a page visited and another one marked.
func hisChrome(t *testing.T) (data string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	i := slices.IndexFunc(hisBrowsers(), func(b his) bool { return b.id == "chrome" })
	if testing.Short() || i < 0 {
		t.Skip("needs Google Chrome")
	}
	b := hisBrowsers()[i]
	if err := os.MkdirAll(filepath.Join(b.data, "Default"), 0o700); err != nil {
		t.Fatal(err)
	}
	c, err := startPlain(b.program, b.data)
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour).Unix()
	cookies := []any{
		map[string]any{"name": "sess", "value": "S1", "domain": "127.0.0.1", "path": "/", "httpOnly": true},
		map[string]any{"name": "kept", "value": "K1", "domain": "127.0.0.1", "path": "/", "expires": later},
		map[string]any{"name": "other", "value": "O1", "domain": "localhost", "path": "/", "expires": later},
		map[string]any{"name": "sub", "value": "B1", "domain": ".mail.shop.co.uk", "path": "/", "expires": later, "secure": true},
	}
	if err = c.ask("", "Storage.setCookies", map[string]any{"cookies": cookies}, nil); err != nil {
		t.Fatal(err)
	}
	shuts := &keeper{chrome: c, making: 1, talks: map[string]*talk{}}
	if _, err = shuts.putLogins([]Login{{"http://127.0.0.1/form", "him", "P1"}, {"https://else.example/", "him", "P2"}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // it writes them a little later
	c.quit()
	db, err := sql.Open("sqlite", filepath.Join(b.data, "Default", "History"))
	if err == nil {
		_, err = db.Exec(`CREATE TABLE IF NOT EXISTS urls(id INTEGER PRIMARY KEY, url LONGVARCHAR, title LONGVARCHAR, visit_count INTEGER DEFAULT 0 NOT NULL, typed_count INTEGER DEFAULT 0 NOT NULL, last_visit_time INTEGER NOT NULL, hidden INTEGER DEFAULT 0 NOT NULL);
INSERT INTO urls(url, title, visit_count, last_visit_time) VALUES('https://news.example/a', '早报', 3, ?1), ('https://old.example/', 'old', 9, 1), ('chrome://settings/', 's', 9, ?1)`,
			time.Now().UnixMicro()+11644473600_000000)
		_ = db.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"Local State":       `{"profile":{"last_used":"Profile 3","last_active_profiles":["Profile 3"],"info_cache":{"Default":{"name":"工作"},"Gone":{"name":"x"}}}}`,
		"Default/Bookmarks": `{"roots":{"bookmark_bar":{"type":"folder","name":"bar","children":[{"type":"folder","name":"看","children":[{"type":"url","name":"周刊","url":"https://weekly.example/"}]},{"type":"url","name":"js","url":"javascript:1"}]}}}`,
	} {
		if err = os.WriteFile(filepath.Join(b.data, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return b.data
}

// stillIn is 1 if the browser kept the sign-in that lasts until it is closed. On some
// systems it drops such ones as it quits, and then there is nothing to bring along.
func stillIn(t *testing.T, data string) (n int) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(data, "Default", "Cookies"))
	if err == nil {
		err = db.QueryRow("SELECT count(*) FROM cookies WHERE name = 'sess'").Scan(&n)
		_ = db.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// He brings along the sites that he chose, shut on the way, and no other.
func TestWhatHeChoseIsTaken(t *testing.T) {
	brief := stillIn(t, hisChrome(t))
	ctx := t.Context()
	if got, _ := json.Marshal(Sources()); string(got) != `[{"id":"chrome/Default","browser":"Google Chrome","profile":"工作"}]` {
		t.Fatalf("sources %s", got)
	}
	sites, err := Sites(ctx, "chrome/Default")
	var names []string
	for _, s := range sites {
		names = append(names, s.Name)
	}
	if slices.Sort(names); err != nil || strings.Join(names, " ") != "127.0.0.1 else.example localhost shop.co.uk" {
		t.Fatal(names, err)
	}
	if _, err = Sites(ctx, "chrome/../../x"); err == nil {
		t.Fatal("took a profile that is not listed")
	}
	got, err := Take(ctx, Want{Source: "chrome/Default", Sites: []string{"127.0.0.1", "else.example", "shop.co.uk"}, Passwords: true, History: true, Marks: true})
	if err != nil || len(got.Cookies) != 2+brief || len(got.History) != 1 || len(got.Marks) != 1 || strings.Join(got.None, " ") != "else.example" || len(got.Unread) > 0 {
		t.Fatalf("%d cookies, %+v, %v", len(got.Cookies), got, err)
	}
	// Reading passwords back works only where the browser keeps them in the classic way.
	// Where it does not, there are no passwords and a reason, never a wrong claim.
	classic := got.Without == ""
	if classic && (len(got.Logins) != 2 || !slices.ContainsFunc(got.Logins, func(l Login) bool { return l.Password == "P1" })) {
		t.Fatalf("logins %+v", got.Logins)
	}
	if !classic && len(got.Logins) > 0 {
		t.Fatalf("said %q yet brought %+v", got.Without, got.Logins)
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "alex-import-*")); len(left) > 0 {
		t.Error("left behind", left)
	}

	var boxes Boxes
	key, err := boxes.Key()
	if err != nil {
		t.Fatal(err)
	}
	shut, err := Seal(key, got)
	if err != nil || strings.Contains(string(shut), "K1") {
		t.Fatal("it is open to who passes it on", err)
	}
	var there Taken
	if err = boxes.Open(key, shut, &there); err != nil {
		t.Fatal(err)
	}
	if boxes.Open(key, shut, &there) == nil {
		t.Error("it opens twice")
	}

	d, url := newDevice(t), site(t)
	for range 2 { // once more changes nothing
		brought, err := d.keeper().Import(ctx, there)
		if err != nil || strings.Join(brought.Sites, " ") != "127.0.0.1 shop.co.uk" || len(brought.Failed) > 0 || brought.History != 1 || brought.Marks != 1 || brought.Logins != len(there.Logins) {
			t.Fatalf("%+v %v", brought, err)
		}
	}
	a, w := d.executor("a"), d.watch("a")
	a.do("browser_navigate", map[string]any{"url": url + "/who"})
	signedIn := []string{"kept=K1", "sess=S1"}
	has(t, a.do("browser_snapshot", nil), signedIn[:1+brief]...)
	a.do("browser_navigate", map[string]any{"url": strings.Replace(url, "127.0.0.1", "localhost", 1) + "/who"})
	has(t, a.do("browser_snapshot", nil), "!other=O1")

	// The page that keeps passwords is not open to an agent, whatever was brought.
	has(t, a.do("browser_navigate", map[string]any{"url": "chrome://password-manager/passwords"}), "not open to you")
	has(t, a.do("browser_tabs", map[string]any{"action": "list"}), "!password-manager")
	if len(there.Logins) > 0 { // and where one was, the browser fills it in for him
		a.do("browser_navigate", map[string]any{"url": url + "/form"})
		w.until("the form", hasTitle("form"))
		w.do(said{Do: "mouse", Type: "mousePressed", X: 300, Y: 300, Button: "left", Down: 1, Clicks: 1})
		w.do(said{Do: "mouse", Type: "mouseReleased", X: 300, Y: 300, Button: "left", Clicks: 1})
		w.do(said{Do: "give"})
		has(t, a.do("browser_evaluate", map[string]any{"function": "async () => { for (let i = 0; i < 100 && !document.forms[0].p.value; i++) await new Promise(r => setTimeout(r, 50)); return document.forms[0].u.value + ' ' + document.forms[0].p.value }"}), "him P1")
	}

	told := func(s said) string {
		w.do(s)
		var all []string
		for _, p := range <-w.told {
			all = append(all, p.Title+" "+p.Folder)
		}
		return strings.Join(all, ", ")
	}
	if got := told(said{Do: "find", Text: "example"}); got != "周刊 看, 早报 " {
		t.Errorf("found %q", got)
	}
	if got := told(said{Do: "marks"}); got != "周刊 看" {
		t.Errorf("marked %q", got)
	}
	if got := told(said{Do: "find", Text: "/who"}); got != "who , who " {
		t.Errorf("what was opened here: %q", got)
	}
}

// Where the system keeps Alex out he is told so, and not that there is nothing.
func TestABrowserThatIsKeptFromAlex(t *testing.T) {
	data := hisChrome(t)
	path := filepath.Join(data, "Local State")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if got := Sources(); len(got) != 1 || !got[0].Blocked {
		t.Fatalf("%+v", got)
	}
	if _, err := Sites(t.Context(), "chrome"); err != errBlocked {
		t.Fatal(err)
	}
	_ = os.Chmod(path, 0o600)
	_ = os.Chmod(filepath.Join(data, "Default", "Cookies"), 0)
	if _, err := Sites(t.Context(), "chrome/Default"); err != errBlocked {
		t.Fatal(err)
	}
}

// He is not asked at the device to allow what will not come out anyway.
func TestPasswordsThatCannotBeReadAreNotAskedFor(t *testing.T) {
	brief := stillIn(t, hisChrome(t))
	got, err := Take(t.Context(), Want{Source: "chrome/Default", Sites: []string{"127.0.0.1"}, Passwords: true})
	if err != nil || len(got.Cookies) != 1+brief || (got.Without == "") != (len(got.Logins) == 1) || got.Without == errNotAllowed.Error() {
		t.Fatalf("%d cookies, %d passwords, %q, %v", len(got.Cookies), len(got.Logins), got.Without, err)
	}
}

// Some cookies are for one host alone, and a browser takes them in no other way.
func TestCookiesOfOneHostAreTaken(t *testing.T) {
	d := newDevice(t)
	in := Taken{Cookies: []map[string]any{
		{"name": "__Host-who", "value": "a", "domain": "app.shop.test", "path": "/", "secure": true, "sourceScheme": "Secure", "sourcePort": 443.0},
		{"name": "__Secure-all", "value": "b", "domain": ".shop.test", "path": "/", "secure": true, "sourceScheme": "Secure", "sourcePort": 443.0},
		{"name": "plain", "value": "c", "domain": "old.test", "path": "/x", "sourceScheme": "NonSecure", "sourcePort": 80.0},
	}, Logins: []Login{{"http://127.0.0.1/form", "him", "P1"}, {"http://", "bad", "P2"}}}
	got, err := d.keeper().Import(t.Context(), in)
	if err != nil || strings.Join(got.Sites, " ") != "old.test shop.test" || len(got.Failed) > 0 || got.Logins != 1 || got.Without == "" {
		t.Fatalf("%+v %v", got, err)
	}
}
