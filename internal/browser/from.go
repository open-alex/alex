package browser

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/open-alex/alex/internal/say"
)

// Source is a browser of the owner on this device that he can take his sign-ins from.
type Source struct {
	ID      string `json:"id"` // which browser and which of its profiles
	Browser string `json:"browser"`
	Profile string `json:"profile,omitempty"` // as he named it
	Blocked bool   `json:"blocked,omitempty"` // the system keeps Alex out of it
}

// Site is one that a browser keeps something of.
type Site struct {
	Name     string    `json:"name"`
	Last     time.Time `json:"last,omitzero"`
	SignedIn bool      `json:"signed_in,omitempty"` // it has cookies, which mostly means that
	Password bool      `json:"password,omitempty"`
}

// Taken is what goes from his browser into that of Alex.
type Taken struct {
	Cookies []map[string]any `json:"cookies,omitempty"`
	History []Place          `json:"history,omitempty"`
	Marks   []Place          `json:"marks,omitempty"`
	Logins  []Login          `json:"logins,omitempty"`
	Without string           `json:"without,omitempty"` // why there are no passwords
	Unread  []string         `json:"unread,omitempty"`  // chosen sites whose cookies did not come out
	None    []string         `json:"none,omitempty"`    // and those that had none
}

// Want is what of it he chose.
type Want struct {
	Source    string   `json:"source"`
	Sites     []string `json:"sites,omitempty"`
	Passwords bool     `json:"passwords,omitempty"` // of these sites
	History   bool     `json:"history,omitempty"`
	Marks     bool     `json:"marks,omitempty"`
}

// errBlocked is when the system does not let Alex read what his browser keeps.
var errBlocked = say.Errorf("系统没有允许 Alex 读这个浏览器的数据")

type his struct{ id, name, data, program string }

// hisBrowsers are those that keep their things as Chrome does, if they are installed.
func hisBrowsers() []his {
	home, _ := os.UserHomeDir()
	var all []his
	if runtime.GOOS == "darwin" {
		for _, b := range [][4]string{
			{"chrome", "Google Chrome", "Google/Chrome", "Google Chrome"}, {"edge", "Microsoft Edge", "Microsoft Edge", "Microsoft Edge"},
			{"brave", "Brave", "BraveSoftware/Brave-Browser", "Brave Browser"}, {"arc", "Arc", "Arc/User Data", "Arc"},
			{"vivaldi", "Vivaldi", "Vivaldi", "Vivaldi"}, {"chromium", "Chromium", "Chromium", "Chromium"},
		} {
			for _, apps := range []string{"/Applications", filepath.Join(home, "Applications")} {
				if program := filepath.Join(apps, b[3]+".app/Contents/MacOS", b[3]); isFile(program) {
					all = append(all, his{b[0], b[1], filepath.Join(home, "Library/Application Support", b[2]), program})
					break
				}
			}
		}
		return all
	}
	for _, b := range [][4]string{{"chrome", "Google Chrome", "google-chrome", "/opt/google/chrome/chrome"}, {"edge", "Microsoft Edge", "microsoft-edge", "/opt/microsoft/msedge/msedge"},
		{"brave", "Brave", "BraveSoftware/Brave-Browser", "/opt/brave.com/brave/brave"}, {"chromium", "Chromium", "chromium", "/usr/lib/chromium/chromium"}} {
		if isFile(b[3]) {
			all = append(all, his{b[0], b[1], filepath.Join(home, ".config", b[2]), b[3]})
		}
	}
	return all
}

// Sources lists his browsers on this device. It reads only what they call their profiles.
func Sources() []Source {
	all := []Source{}
	for _, b := range hisBrowsers() {
		raw, err := os.ReadFile(filepath.Join(b.data, "Local State"))
		if errors.Is(err, fs.ErrPermission) {
			all = append(all, Source{ID: b.id, Browser: b.name, Blocked: true})
			continue
		}
		var state struct {
			Profile struct {
				Info map[string]struct {
					Name string `json:"name"`
				} `json:"info_cache"`
			} `json:"profile"`
		}
		if err != nil || json.Unmarshal(raw, &state) != nil {
			continue // it was never used
		}
		for _, dir := range slices.Sorted(maps.Keys(state.Profile.Info)) {
			if filepath.Base(dir) == dir && isDir(filepath.Join(b.data, dir)) {
				all = append(all, Source{ID: b.id + "/" + dir, Browser: b.name, Profile: state.Profile.Info[dir].Name})
			}
		}
	}
	return all
}

// find is for an ID that Sources gave.
func find(id string) (b his, profile string, err error) {
	name, dir, _ := strings.Cut(id, "/")
	for _, s := range Sources() {
		if s.ID != id {
			continue
		}
		if s.Blocked {
			return b, "", errBlocked
		}
		for _, b := range hisBrowsers() {
			if b.id == name {
				return b, filepath.Join(b.data, dir), nil
			}
		}
	}
	return b, "", say.Errorf("这台设备上没有这个浏览器了")
}

func cookiesOf(profile string) string {
	if path := filepath.Join(profile, "Network", "Cookies"); isFile(path) {
		return path
	}
	return filepath.Join(profile, "Cookies")
}

// snapshot copies a database that his browser may be writing to.
func snapshot(ctx context.Context, from, to string) error {
	if _, err := os.Stat(from); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: from}).String()+"?mode=ro&_pragma=busy_timeout(2000)")
	if err == nil {
		_, err = db.ExecContext(ctx, "VACUUM INTO ?", to)
		_ = db.Close()
	}
	if err == nil {
		return os.Chmod(to, 0o600)
	}
	// It holds the database for itself alone. The files as they are do then.
	_ = os.Remove(to)
	for _, end := range []string{"", "-journal", "-wal"} {
		raw, err := os.ReadFile(from + end)
		if end != "" && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err = os.WriteFile(to+end, raw, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// reading opens a copy of a database of his profile, and has it gone in the end.
func reading(ctx context.Context, from string, with func(db *sql.DB) error) error {
	tmp, err := os.MkdirTemp("", "alex-import-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	to := filepath.Join(tmp, "db")
	if err = snapshot(ctx, from, to); err != nil {
		return hisError(err)
	}
	db, err := sql.Open("sqlite", to)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	return with(db)
}

func hisError(err error) error {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return errBlocked
	case errors.Is(err, fs.ErrNotExist):
		return nil
	}
	return err
}

func siteOf(host string) string {
	host = strings.TrimPrefix(host, ".")
	if site, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return site
	}
	return host // an address, or a name of the house
}

// chromeTime is how Chrome writes a time: microseconds since 1601.
func chromeTime(t int64) time.Time { return time.UnixMicro(t - 11644473600_000000) }

// Sites lists of whom a browser keeps something, the latest used first. It reads neither
// cookies nor passwords.
func Sites(ctx context.Context, source string) ([]Site, error) {
	_, profile, err := find(source)
	if err != nil {
		return nil, err
	}
	all := map[string]Site{}
	each := func(path, query string, put func(s *Site, at int64)) error {
		return reading(ctx, path, func(db *sql.DB) error {
			rows, err := db.QueryContext(ctx, query)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var host string
				var at int64
				if err = rows.Scan(&host, &at); err != nil {
					return err
				}
				if strings.Contains(host, "://") {
					host = hostOf(host)
				}
				s := all[siteOf(host)]
				s.Name = siteOf(host)
				put(&s, at)
				all[s.Name] = s
			}
			return rows.Err()
		})
	}
	err = each(cookiesOf(profile), "SELECT host_key, MAX(last_access_utc) FROM cookies GROUP BY host_key", func(s *Site, at int64) {
		s.SignedIn = true
		if t := chromeTime(at); t.After(s.Last) {
			s.Last = t
		}
	})
	if err != nil {
		return nil, err
	}
	for _, path := range loginsOf(profile) { // without them there is still something to choose from
		_ = each(path, "SELECT origin_url, 0 FROM logins WHERE blacklisted_by_user = 0 AND origin_url LIKE 'http%'", func(s *Site, _ int64) { s.Password = true })
	}
	return slices.SortedFunc(maps.Values(all), func(a, b Site) int { return cmp.Or(b.Last.Compare(a.Last), cmp.Compare(a.Name, b.Name)) }), nil
}

func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// Take reads what he chose. His browser can stay open and notices nothing.
func Take(ctx context.Context, want Want) (t Taken, err error) {
	b, profile, err := find(want.Source)
	if err != nil {
		return t, err
	}
	if len(want.Sites) > 0 {
		var had map[string]bool
		if t.Cookies, had, err = takeCookies(ctx, b, profile, want.Sites); err != nil {
			return t, err
		}
		for _, site := range want.Sites {
			switch {
			case slices.ContainsFunc(t.Cookies, func(c map[string]any) bool { return siteOf(fmt.Sprint(c["domain"])) == site }):
			case had[site]:
				t.Unread = append(t.Unread, site)
			default:
				t.None = append(t.None, site)
			}
		}
		if want.Passwords {
			// He may not be at that device to allow it. The rest is worth having then.
			logins, err := takeLogins(ctx, b, profile, func(host string) bool { return slices.Contains(want.Sites, siteOf(host)) })
			if t.Logins = logins; err != nil {
				t.Without = err.Error()
			}
		}
	}
	if want.History {
		if t.History, err = takeHistory(ctx, profile); err != nil {
			return t, err
		}
	}
	if want.Marks {
		t.Marks, err = takeMarks(profile)
	}
	return t, err
}

// takeCookies has his own browser read them, for only that can: it runs once more, unseen
// and without a network, on a copy that has nothing but the cookies of the chosen sites.
func takeCookies(ctx context.Context, b his, profile string, sites []string) (all []map[string]any, had map[string]bool, err error) {
	tmp, err := os.MkdirTemp("", "alex-import-")
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err = os.MkdirAll(filepath.Join(tmp, "Default"), 0o700); err != nil {
		return nil, nil, err
	}
	copied := filepath.Join(tmp, "Default", "Cookies")
	if err = snapshot(ctx, cookiesOf(profile), copied); err != nil {
		return nil, nil, hisError(err)
	}
	if err = keysOnly(filepath.Join(b.data, "Local State"), filepath.Join(tmp, "Local State")); err != nil {
		return nil, nil, hisError(err)
	}
	brief, had, err := onlyOf(ctx, copied, sites)
	if err != nil {
		return nil, nil, err
	}
	c, err := startPlain(b.program, tmp)
	if err != nil {
		return nil, nil, err
	}
	defer c.quit()
	var got struct {
		Cookies []map[string]any `json:"cookies"`
	}
	if err = c.ask("", "Storage.getCookies", nil, &got); err != nil {
		return nil, nil, err
	}
	for _, one := range got.Cookies {
		one["session"] = brief[cookieName(one["domain"], one["path"], one["name"])]
		settable(one)
	}
	return got.Cookies, had, nil
}

// keysOnly copies what the browser needs to read its own things on some systems. The rest
// says which of his profiles to open, and the copy has one only.
func keysOnly(from, to string) error {
	raw, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	var state map[string]json.RawMessage
	if err = json.Unmarshal(raw, &state); err != nil {
		return err
	}
	maps.DeleteFunc(state, func(name string, _ json.RawMessage) bool { return name != "os_crypt" })
	if raw, err = json.Marshal(state); err != nil {
		return err
	}
	return os.WriteFile(to, raw, 0o600)
}

func cookieName(domain, path, name any) string { return fmt.Sprint(domain, "\n", path, "\n", name) }

// onlyOf drops all other sites. A browser forgets cookies without an end as it starts, so
// they get one here. It says which they were,
// and of which sites there are any.
func onlyOf(ctx context.Context, path string, sites []string) (brief, had map[string]bool, err error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	brief, had = map[string]bool{}, map[string]bool{}
	var others []string
	err = func() error {
		rows, err := db.QueryContext(ctx, "SELECT host_key, path, name, is_persistent FROM cookies")
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var host, at, name string
			var stays bool
			if err = rows.Scan(&host, &at, &name, &stays); err != nil {
				return err
			}
			if !slices.Contains(sites, siteOf(host)) {
				others = append(others, host)
				continue
			}
			had[siteOf(host)] = true
			if !stays {
				brief[cookieName(host, at, name)] = true
			}
		}
		return rows.Err()
	}()
	if err != nil {
		return nil, nil, err
	}
	slices.Sort(others)
	for _, host := range slices.Compact(others) {
		if _, err = db.ExecContext(ctx, "DELETE FROM cookies WHERE host_key = ?", host); err != nil {
			return nil, nil, err
		}
	}
	_, err = db.ExecContext(ctx, "UPDATE cookies SET is_persistent = 1, has_expires = 1, expires_utc = ? WHERE is_persistent = 0",
		time.Now().Add(24*time.Hour).UnixMicro()+11644473600_000000)
	return brief, had, err
}

// startPlain runs a browser of his on a copy, cut off from everything else.
func startPlain(program, data string) (*chrome, error) {
	args := []string{"--no-first-run", "--no-default-browser-check", "--headless=new", "--remote-debugging-pipe", "--no-startup-window", "--user-data-dir=" + data, "--profile-directory=Default",
		"--host-resolver-rules=MAP * ~NOTFOUND", "--disable-background-networking", "--disable-sync", "--disable-extensions", "--disable-component-update"}
	// Away from his own home, as in a trial, there is no keychain of his to ask.
	if !atHome() {
		args = append(args, "--use-mock-keychain", "--password-store=basic")
	}
	return runChrome(program, args, func(message) {})
}

const (
	pastOf  = 90 * 24 * time.Hour
	mostOld = 5000
)

func takeHistory(ctx context.Context, profile string) (all []Place, err error) {
	err = reading(ctx, filepath.Join(profile, "History"), func(db *sql.DB) error {
		rows, err := db.QueryContext(ctx, "SELECT url, title, visit_count, last_visit_time FROM urls WHERE hidden = 0 AND last_visit_time > ? AND url LIKE 'http%' ORDER BY last_visit_time DESC LIMIT ?",
			time.Now().Add(-pastOf).UnixMicro()+11644473600_000000, mostOld)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var p Place
			var at int64
			if err = rows.Scan(&p.URL, &p.Title, &p.Count, &at); err != nil {
				return err
			}
			p.Last = chromeTime(at)
			all = append(all, p)
		}
		return rows.Err()
	})
	return all, err
}

func takeMarks(profile string) ([]Place, error) {
	type node struct {
		Type     string `json:"type"`
		Name     string `json:"name"`
		URL      string `json:"url"`
		Children []node `json:"children"`
	}
	var file struct {
		Roots map[string]json.RawMessage `json:"roots"`
	}
	raw, err := os.ReadFile(filepath.Join(profile, "Bookmarks"))
	if err != nil {
		return nil, hisError(err)
	}
	if err = json.Unmarshal(raw, &file); err != nil {
		return nil, err
	}
	var all []Place
	var walk func(n node, in string)
	walk = func(n node, in string) {
		if n.Type == "url" && strings.HasPrefix(n.URL, "http") {
			all = append(all, Place{URL: n.URL, Title: n.Name, Folder: in})
		}
		for _, c := range n.Children {
			at := in
			if c.Type == "folder" {
				at = strings.TrimPrefix(in+" / "+c.Name, " / ")
			}
			walk(c, at)
		}
	}
	for _, root := range []string{"bookmark_bar", "other", "synced"} {
		var n node
		if json.Unmarshal(file.Roots[root], &n) == nil {
			walk(n, "")
		}
	}
	return all, nil
}
