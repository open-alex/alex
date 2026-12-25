package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/node"
)

// station runs a Hub, and talks to it the way the page does.
type station struct {
	*testing.T
	url  string
	stop func()
}

func start(t *testing.T, run func(context.Context) error) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	return func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func serve(t *testing.T, home string, flags ...string) station {
	t.Helper()
	return serveAt(t, freeLoopbackAddr(t), home, flags...)
}

func serveAt(t *testing.T, addr, home string, flags ...string) station {
	t.Helper()
	s := station{T: t, url: "http://" + addr}
	s.stop = start(t, func(ctx context.Context) error {
		return runHubCmd(ctx, appConfig{Home: home}, append([]string{"serve", "--addr", addr, "--local-harnesses", "fake"}, flags...))
	})
	s.until("the Hub to answer", func() bool { return answers(t.Context(), s.url) })
	return s
}

func (s station) until(what string, ok func() bool) {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			s.Fatal("still waiting for ", what)
		}
	}
}

func (s station) online() bool {
	var status struct {
		Online int `json:"nodes_online"`
	}
	return httpDoJSON(s.Context(), http.MethodGet, s.url+"/api/v1/status", nil, &status) == nil && status.Online > 0
}

// say sends a sentence, maybe with files, and waits for its answer.
func (s station) say(thread domain.ThreadID, text string, files ...string) domain.ThreadID {
	s.Helper()
	s.until("the device", s.online)
	var sent hub.SendResult
	if err := requestJSON(s.Context(), http.MethodPost, s.url+"/api/v1/chat/send", hub.SendRequest{
		Channel: "web", ExternalChatID: "main", ThreadID: thread, Harness: domain.HarnessFake, Prompt: text, AssetIDs: files,
	}, &sent, true); err != nil {
		s.Fatal(err)
	}
	s.until("an answer to "+text, func() bool {
		var detail struct {
			Thread   struct{ Status string }
			Messages []domain.Message `json:"messages"`
		}
		if err := httpDoJSON(s.Context(), http.MethodGet, s.url+"/api/v1/threads/"+string(sent.ThreadID), nil, &detail); err != nil {
			return false
		}
		for _, m := range detail.Messages {
			if m.SenderType != "user" && strings.Contains(m.Content, "ack: "+text) {
				return true
			}
		}
		return false
	})
	return sent.ThreadID
}

func command(t *testing.T, home string, args ...string) {
	t.Helper()
	if err := runHubCmd(t.Context(), appConfig{Home: home}, args); err != nil {
		t.Fatal(err)
	}
}

func TestARestoredHubAnswersInTheSameConversation(t *testing.T) {
	old, moved, bundle := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "backup.zip")
	command(t, old, "init")
	before := serve(t, old)
	thread := before.say("", "换机前第一句")
	before.say(thread, "换机前第二句")
	before.stop()
	command(t, old, "backup", "--out", bundle)

	command(t, moved, "restore", "--from", bundle)
	after := serve(t, moved)
	defer after.stop()
	after.say(thread, "换机后第一句")
}

func TestThisMachineComesBackWithoutItsFiles(t *testing.T) {
	for _, lost := range []string{"token", ""} {
		t.Run("lost "+lost, func(t *testing.T) {
			home := t.TempDir()
			command(t, home, "init")
			first := serve(t, home)
			thread := first.say("", "丢之前")
			first.stop()
			if err := os.RemoveAll(filepath.Join(home, "nodes", "local", lost)); err != nil {
				t.Fatal(err)
			}
			again := serve(t, home)
			defer again.stop()
			again.say(thread, "丢之后")
		})
	}
}

// up runs a device from its home until stopped.
func (s station) up(home string, args ...string) (stop func()) {
	s.Helper()
	return start(s.T, func(ctx context.Context) error {
		return runNodeCmd(ctx, appConfig{Home: home, HubURL: s.url}, append([]string{"up", "--harnesses", "fake"}, args...))
	})
}

func (s station) connected(name string) bool {
	var list struct{ Nodes []domain.Node }
	_ = httpDoJSON(s.Context(), http.MethodGet, s.url+"/api/v1/nodes", nil, &list)
	return slices.ContainsFunc(list.Nodes, func(n domain.Node) bool { return n.Name == name && n.Status == domain.NodeOnline })
}

// record is what the database in this home knows about a device, and about codes to pair one.
func record(t *testing.T, home, name string) (key string, codes int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(home, "alex.db")+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.QueryRow(`SELECT auth_token_hash, (SELECT count(*) FROM pairing_tokens) FROM nodes WHERE name=?`, name).Scan(&key, &codes); err != nil {
		t.Fatal(err)
	}
	return key, codes
}

// refuses starts a device that has no token. It has to be told to pair again, and nothing may change.
func (s station) refuses(why, home, name string, args ...string) {
	s.Helper()
	dir := filepath.Join(home, "nodes", name)
	_, missing := os.Stat(dir)
	key, codes := record(s.T, home, name)
	ctx, cancel := context.WithTimeout(s.Context(), 5*time.Second)
	defer cancel()
	err := runNodeCmd(ctx, appConfig{Home: home, HubURL: s.url}, append([]string{"up", "--harnesses", "fake", "--name", name, "--hub-url", s.url}, args...))
	if err == nil || !strings.Contains(err.Error(), "配对设备") {
		s.Errorf("%s: %v", why, err)
	}
	if now, left := record(s.T, home, name); now != key || left != codes {
		s.Errorf("%s: the credentials of the device were replaced, or a code was left behind", why)
	}
	if _, err := os.Stat(dir); (err == nil) != (missing == nil) {
		s.Errorf("%s: left a directory behind", why)
	}
}

// The device of this machine may also run on its own, next to the Hub.
func TestADeviceNextToTheHubComesBackWithoutItsToken(t *testing.T) {
	home := t.TempDir()
	command(t, home, "init")
	if err := runNodeCmd(t.Context(), appConfig{Home: home}, []string{"pair", "--name", "desk"}); err != nil {
		t.Fatal(err)
	}
	s := serve(t, home, "--local-node=false")
	defer func() { s.stop() }()
	token := filepath.Join(home, "nodes", "desk", "token")
	stop := s.up(home, "--name", "desk")
	thread := s.say("", "凭据还在")
	if err := os.Remove(token); err != nil {
		t.Fatal(err)
	}
	s.refuses("still connected", home, "desk")
	stop()
	s.until("the device to go", func() bool { return !s.connected("desk") })

	stop = s.up(home, "--name", "desk")
	s.say(thread, "凭据丢过一次")
	stop()
	s.until("the device to go", func() bool { return !s.connected("desk") })

	// The Hub moved to another computer. What the old one still has is history.
	command(t, home, "backup", "--out", filepath.Join(home, "backup.zip"))
	moved := t.TempDir()
	command(t, moved, "restore", "--from", filepath.Join(home, "backup.zip"))
	if err := os.Remove(token); err != nil {
		t.Fatal(err)
	}
	after := serve(t, moved, "--local-node=false")
	defer after.stop()
	key, _ := record(t, moved, "desk")
	after.refuses("the old Hub still runs", home, "desk")
	s.stop()
	s.stop = func() {}
	after.refuses("an old database is left", home, "desk")
	if now, _ := record(t, moved, "desk"); now != key {
		t.Error("the new Hub gave the credentials away")
	}
}

func TestADeviceOfAnotherComputerKeepsItsPlace(t *testing.T) {
	home, away := t.TempDir(), t.TempDir()
	command(t, home, "init")
	s := serve(t, home)
	defer s.stop()
	s.until("the Hub", s.online)
	var paired struct{ Token string }
	if err := requestJSON(t.Context(), http.MethodPost, s.url+"/api/v1/nodes/pair", map[string]string{"name": "laptop"}, &paired, true); err != nil {
		t.Fatal(err)
	}
	stop := s.up(away, "--name", "laptop", "--hub-url", s.url, "--token", paired.Token)
	s.until("the laptop", func() bool { return s.connected("laptop") })
	s.refuses("the laptop is connected", home, "laptop")
	key, _ := record(t, home, "laptop")
	pair := func(why string, args ...string) {
		t.Helper()
		err := runNodeCmd(t.Context(), appConfig{Home: home}, append([]string{"pair", "--name", "laptop"}, args...))
		if now, _ := record(t, home, "laptop"); err == nil || now != key {
			t.Errorf("paired over a device %s: %v", why, err)
		}
	}
	pair("nobody asked to replace")
	pair("that is connected", "--replace")
	if !s.connected("laptop") {
		t.Error("the laptop was pushed out")
	}
	stop()
	s.until("the laptop to go", func() bool { return !s.connected("laptop") })
	s.refuses("the laptop is away", home, "laptop")
	pair("nobody asked to replace")
	if err := os.MkdirAll(filepath.Join(home, "nodes", "spare"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "nodes", "spare", "journal.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.refuses("the directory belongs to another device", home, "laptop", "--node-id", "spare")
}

// printed is what a command says to the owner.
func printed(t *testing.T, run func() error) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = file
	err = run()
	os.Stdout = stdout
	body, readErr := os.ReadFile(file.Name())
	if err = errors.Join(err, readErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestTheCommandsPrintedAfterAMoveBringEveryDeviceBack(t *testing.T) {
	old, moved, bundle := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "backup.zip")
	command(t, old, "init")
	before := serve(t, old, "--local-node=false")
	before.until("the Hub", func() bool { return httpDoJSON(t.Context(), http.MethodGet, before.url+"/healthz", nil, nil) == nil })
	// The page puts a device into a folder that need not be called like the device.
	folders := map[string]string{"书房电脑": "device", "Lee's Mac": "Lee's Mac"}
	homes, threads := map[string]string{}, map[string]domain.ThreadID{}
	for name, folder := range folders {
		var made struct {
			Code  string `json:"pairing_token"`
			Token string `json:"token"`
		}
		path, key := "/tokens", "--pair-token"
		body := map[string]string{"node_name": name, "node_id": folder}
		if folder == name {
			path, key, body = "", "--token", map[string]string{"name": name}
		}
		if err := requestJSON(t.Context(), http.MethodPost, before.url+"/api/v1/nodes/pair"+path, body, &made, true); err != nil {
			t.Fatal(err)
		}
		homes[name] = t.TempDir()
		stop := before.up(homes[name], "--node-id", folder, "--name", name, "--hub-url", before.url, key, made.Code+made.Token)
		threads[name] = before.say("", "搬家前 "+folder)
		stop()
		before.until(name+" to go", func() bool { return !before.connected(name) })
	}
	before.stop()
	command(t, old, "backup", "--out", bundle)

	addr := freeLoopbackAddr(t)
	out := printed(t, func() error {
		return runHubCmd(t.Context(), appConfig{Home: moved}, []string{"restore", "--from", bundle, "--hub-url", "http://" + addr})
	})
	after := serveAt(t, addr, moved, "--local-node=false")
	defer after.stop()
	commands := map[string][]string{}
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "alex node up") {
			continue
		}
		raw, err := exec.Command("sh", "-c", `alex() { printf '%s\n' "$@"; }; `+line).Output()
		if err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		words := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if at := slices.Index(words, "--name"); at > 0 && at+1 < len(words) {
			commands[words[at+1]] = words[2:]
		}
	}
	for name, home := range homes {
		if commands[name] == nil {
			t.Fatalf("no command for %s in:\n%s", name, out)
		}
		// Where the device went before is gone, and is all it knows without the command.
		run := func(args ...string) func() {
			return start(t, func(ctx context.Context) error {
				return runNodeCmd(ctx, appConfig{Home: home, HubURL: before.url}, append(append([]string{"up"}, args...), "--harnesses", "fake"))
			})
		}
		stop := run(commands[name]...)
		after.until(name, func() bool { return after.connected(name) })
		stop()
		after.until(name+" to go", func() bool { return !after.connected(name) })
		stop = run()
		after.until(name+" to come back", func() bool { return after.connected(name) })
		after.say(threads[name], "搬家后")
		stop()
		after.until(name+" to go", func() bool { return !after.connected(name) })
		stop = run("--name", name) // as the page calls it
		after.until(name+" by its name", func() bool { return after.connected(name) })
		stop()
	}
}

func TestStartingWithoutADeviceLeavesNothingBehind(t *testing.T) {
	home := t.TempDir()
	up := func(args ...string) error {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		return runNodeCmd(ctx, appConfig{Home: home, HubURL: "http://" + freeLoopbackAddr(t)}, append([]string{"up", "--harnesses", "fake"}, args...))
	}
	for _, args := range [][]string{nil, {"--name", "laptop"}, {"--name", "laptop", "--pair-token", "alex_pair_x"}} {
		if err := up(args...); err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%v: started without credentials: %v", args, err)
		} else if len(args) < 3 && (!strings.Contains(err.Error(), "配对设备") || strings.Contains(err.Error(), "先启动 Hub")) {
			t.Errorf("%v: nothing here says that a Hub ever knew this computer: %v", args, err)
		}
	}
	if left, err := os.ReadDir(home); err != nil || len(left) != 0 {
		t.Errorf("left behind: %v %v", left, err)
	}
	for _, name := range []string{"laptop", "studio"} {
		if err := keepLogin(filepath.Join(home, "nodes", name), map[string]string{"token": "x", "hub_url": "http://hub.invalid"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := up(); err == nil || !strings.Contains(err.Error(), "laptop") || !strings.Contains(err.Error(), "studio") {
		t.Errorf("does not say which devices there are: %v", err)
	}
}

// paired makes a device known to the Hub and returns its token.
func (s station) paired(name string) string {
	s.Helper()
	var made struct{ Token string }
	if err := requestJSON(s.Context(), http.MethodPost, s.url+"/api/v1/nodes/pair", map[string]string{"name": name}, &made, true); err != nil {
		s.Fatal(err)
	}
	return made.Token
}

// The service of a device may have been set up without its name.
func TestADeviceStartedWithoutANameIsTheOneCalledLikeThisComputer(t *testing.T) {
	here, err := os.Hostname()
	if err != nil || here == "" {
		t.Skip("this computer has no name")
	}
	home := t.TempDir()
	command(t, home, "init")
	s := serve(t, home, "--local-node=false")
	defer s.stop()
	s.until("the Hub", func() bool { return httpDoJSON(t.Context(), http.MethodGet, s.url+"/healthz", nil, nil) == nil })
	login := func(home, name string, files map[string]string) string {
		t.Helper()
		if err := keepLogin(filepath.Join(home, "nodes", name), files); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(home, "nodes", name, "token")
	}
	mine, laptop := s.paired(here), s.paired("laptop")
	for why, files := range map[string]map[string]string{
		"two devices in one home":           {"token": mine, "hub_url": s.url},
		"paired by a program of before now": {"token": mine},
	} {
		away := t.TempDir()
		login(away, here, files)
		login(away, "laptop", map[string]string{"token": laptop, "hub_url": s.url})
		if why == "two devices in one home" {
			login(away, "studio", map[string]string{"token": "x", "hub_url": s.url})
		}
		stop := s.up(away)
		s.until(why, func() bool { return s.connected(here) })
		stop()
		s.until("it to go", func() bool { return !s.connected(here) })
	}

	away := t.TempDir()
	token := login(away, "laptop", map[string]string{"token": laptop, "hub_url": s.url})
	stop := s.up(away, "--token", mine)
	s.until("the token given to it", func() bool { return s.connected(here) })
	stop()
	if left := readLine(filepath.Dir(token), "token"); left != laptop {
		t.Error("the credentials of the laptop were overwritten")
	}
}

// A computer was renamed, or paired by a name typed in another case. Most disks
// find the folder all the same, and the Hub does not find the device.
func TestADeviceWhoseFolderIsSpelledAnotherWayComesBack(t *testing.T) {
	here, _ := os.Hostname()
	spelled := strings.Map(func(r rune) rune {
		if unicode.IsUpper(r) {
			return unicode.ToLower(r)
		}
		return unicode.ToUpper(r)
	}, here)
	if spelled == here {
		t.Skip("the name of this computer has only one spelling")
	}
	home, away := t.TempDir(), t.TempDir()
	command(t, home, "init")
	s := serve(t, home, "--local-node=false")
	defer s.stop()
	if err := keepLogin(filepath.Join(away, "nodes", spelled), map[string]string{"token": s.paired(spelled), "hub_url": s.url}); err != nil {
		t.Fatal(err)
	}
	stop := s.up(away)
	s.until("the device", func() bool { return s.connected(spelled) })
	stop()

	// Paired once more by the other spelling, it is a second device in the same folder.
	other := t.TempDir()
	for _, name := range []string{spelled + "-2", here + "-2"} {
		var code struct {
			Token string `json:"pairing_token"`
		}
		if err := requestJSON(t.Context(), http.MethodPost, s.url+"/api/v1/nodes/pair/tokens", map[string]string{"node_name": name}, &code, true); err != nil {
			t.Fatal(err)
		}
		stop := s.up(other, "--name", name, "--pair-token", code.Token)
		s.until(name, func() bool { return s.connected(name) })
		stop()
		s.until(name+" to go", func() bool { return !s.connected(name) })
	}
	stop = s.up(other, "--name", here+"-2")
	s.until("the device paired last", func() bool { return s.connected(here + "-2") })
	stop()

	// Its ID and its name differ in their case only, and it is renamed later on.
	third := t.TempDir()
	var code struct {
		Token string `json:"pairing_token"`
	}
	if err := requestJSON(t.Context(), http.MethodPost, s.url+"/api/v1/nodes/pair/tokens", map[string]string{"node_name": spelled + "-3", "node_id": here + "-3"}, &code, true); err != nil {
		t.Fatal(err)
	}
	stop = s.up(third, "--node-id", here+"-3", "--name", spelled+"-3", "--pair-token", code.Token)
	s.until("the third device", func() bool { return s.connected(spelled + "-3") })
	if err := requestJSON(t.Context(), http.MethodPatch, s.url+"/api/v1/nodes/"+url.PathEscape(here+"-3"), map[string]string{"name": "客厅电脑"}, nil, true); err != nil {
		t.Fatal(err)
	}
	asked := [][]string{nil}
	if _, err := os.Stat(filepath.Join(third, "nodes", spelled+"-3")); err == nil { // as on a Mac, where both spellings are one folder
		asked = append(asked, []string{"--node-id", spelled + "-3"})
	}
	for _, args := range asked {
		stop()
		s.until("the third device to go", func() bool { return !s.connected("客厅电脑") })
		stop = s.up(third, args...)
		s.until("the third device under its new name", func() bool { return s.connected("客厅电脑") })
	}
	stop()
	s.until("the third device to go", func() bool { return !s.connected("客厅电脑") })
	// Computers paired before have no ID on file.
	if err := os.Remove(filepath.Join(third, "nodes", here+"-3", "node_id")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	defer s.up(third)()
	s.until("the third device without its ID on file", func() bool { return s.connected("客厅电脑") })
}

// pairs has the page make a code for a device, and runs the command it gives.
func (s station) pairs(home, id, name string) (goes func()) {
	s.Helper()
	var code struct {
		Token string `json:"pairing_token"`
	}
	if err := requestJSON(s.Context(), http.MethodPost, s.url+"/api/v1/nodes/pair/tokens", map[string]string{"node_name": name, "node_id": id}, &code, true); err != nil {
		s.Fatal(err)
	}
	stop := s.up(home, "--node-id", id, "--name", name, "--pair-token", code.Token)
	s.until(name, func() bool { return s.connected(name) })
	return func() {
		stop()
		s.until(name+" to go", func() bool { return !s.connected(name) })
	}
}

// suspected tells whether the page says of a device that somebody came in its name.
func (s station) suspected(id string) bool {
	s.Helper()
	var shown struct {
		Node struct{ Refused *struct{ Why string } }
	}
	if err := httpDoJSON(s.Context(), http.MethodGet, s.url+"/api/v1/nodes/"+url.PathEscape(id), nil, &shown); err != nil {
		s.Fatal(err)
	}
	return shown.Node.Refused != nil
}

// The program before did not keep the ID. Paired again by another spelling, the folder
// is called like the first device and has the credentials of the second.
func TestADevicePairedAgainBeforeItsIDWasKeptComesBack(t *testing.T) {
	home := t.TempDir()
	command(t, home, "init")
	s := serve(t, home, "--local-node=false")
	defer s.stop()
	var file struct{ ID string }
	if err := requestJSON(t.Context(), http.MethodPost, s.url+"/api/v1/assets", "一份文件", &file, true); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ first, second, name string }{{"Studio-2", "studio-2", "studio-2"}, {"Den-3", "den-3", "书房电脑"}} {
		t.Run(tc.name, func(t *testing.T) {
			s, first, second, name := s, tc.first, tc.second, tc.name
			s.T = t
			known := name == second // whoever knows its name knows its ID
			away := t.TempDir()
			folder := filepath.Join(away, "nodes", second)
			s.pairs(away, first, first)()
			s.pairs(away, second, name)()
			starts := [][]string{{"--node-id", second, "--name", name}}
			if folders, _ := os.ReadDir(filepath.Dir(folder)); len(folders) == 1 && known {
				starts = append(starts, nil, []string{"--name", first})
			}
			for _, args := range starts {
				if err := os.Remove(filepath.Join(folder, "node_id")); err != nil {
					t.Fatal(err)
				}
				stop := s.up(away, args...)
				s.until(name+" to come back", func() bool { return s.connected(name) })
				s.say("", "看看这份文件", file.ID)
				stop()
				s.until(name+" to go", func() bool { return !s.connected(name) })
				if id := readLine(folder, "node_id"); id != second {
					t.Errorf("%v: keeps %q as its ID", args, id)
				}
				if known && s.suspected(first) {
					t.Errorf("%v: the page warns of the device paired first", args)
				}
			}
		})
	}
}

// The ID of a renamed device is the name of the one that came after it.
func TestADeviceIsNotTakenForTheOneThatHadItsNameBefore(t *testing.T) {
	home := t.TempDir()
	command(t, home, "init")
	s := serve(t, home, "--local-node=false")
	defer s.stop()
	s.pairs(t.TempDir(), "desk", "desk")()
	if err := requestJSON(t.Context(), http.MethodPatch, s.url+"/api/v1/nodes/desk", map[string]string{"name": "书房电脑"}, nil, true); err != nil {
		t.Fatal(err)
	}
	comes := func(why string) {
		t.Helper()
		stop := s.up(home, "--name", "desk")
		s.until("the new desk, "+why, func() bool { return s.connected("desk") })
		stop()
		s.until("it to go", func() bool { return !s.connected("desk") })
		if s.suspected("desk") {
			t.Errorf("%s: the page warns of the renamed device", why)
		}
	}
	if err := runNodeCmd(t.Context(), appConfig{Home: home}, []string{"pair", "--name", "desk"}); err != nil {
		t.Fatal(err)
	}
	comes("just paired")
	for _, lost := range []string{"token", "node_id"} {
		if err := os.Remove(filepath.Join(home, "nodes", "desk", lost)); err != nil {
			t.Fatal(err)
		}
	}
	comes("with new credentials")
}

func TestADeviceTheHubNoLongerKnowsSaysHowToPairItAgain(t *testing.T) {
	home, away := t.TempDir(), t.TempDir()
	command(t, home, "init")
	s := serve(t, home, "--local-node=false")
	defer s.stop()
	s.pairs(away, "laptop", "laptop")()
	if err := requestJSON(t.Context(), http.MethodDelete, s.url+"/api/v1/nodes/laptop", nil, nil, true); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	node.Log.SetOutput(log)
	defer func() { node.Log.SetOutput(os.Stderr); _ = log.Close() }()
	said := func() string {
		text, _ := os.ReadFile(log.Name())
		return string(text)
	}
	stop := s.up(away)
	s.until("it to say so", func() bool { return strings.Contains(said(), "不认这台设备的凭据") })
	time.Sleep(time.Second) // it tries again meanwhile
	stop()
	if text := said(); strings.Count(text, "配对设备") != 1 || !strings.Contains(text, "停掉这里的 Alex") || strings.Contains(text, "401") {
		t.Errorf("what to do about it:\n%s", text)
	}
	s.pairs(away, "laptop", "laptop")()
}

func TestALostTokenWithTheHubStoppedAsksToStartTheHub(t *testing.T) {
	home := t.TempDir()
	command(t, home, "init")
	first := serve(t, home)
	first.say("", "丢之前")
	first.stop()
	if err := os.Remove(filepath.Join(home, "nodes", "local", "token")); err != nil {
		t.Fatal(err)
	}
	// In this process some of the Hub's work may outlive it for a moment. The
	// database changes its mode once nobody else has it open.
	database := filepath.Join(home, "alex.db")
	db, err := sql.Open("sqlite", "file:"+database)
	if err != nil {
		t.Fatal(err)
	}
	first.until("the records to be closed", func() bool {
		var mode string
		return db.QueryRow("PRAGMA journal_mode=DELETE").Scan(&mode) == nil && mode == "delete"
	})
	_ = db.Close()
	before, err := os.ReadFile(database)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err = runNodeCmd(ctx, appConfig{Home: home, HubURL: first.url}, []string{"up", "--harnesses", "fake", "--name", "local"})
	if err == nil || !strings.Contains(err.Error(), "先启动 Hub") || strings.Contains(err.Error(), "配对") {
		t.Errorf("what to do about it: %v", err)
	}
	// Nobody but the Hub that runs from this home may write there.
	if after, err := os.ReadFile(database); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the database of the stopped Hub was written to: %v", err)
	}
}

// The disk of a device was put back to an earlier day.
func TestADeviceWithOlderRecordsGoesOn(t *testing.T) {
	home := t.TempDir()
	command(t, home, "init")
	first := serve(t, home)
	thread := first.say("", "第一天")
	status := func(s station) string {
		var detail struct{ Session struct{ Status string } }
		if err := httpDoJSON(t.Context(), http.MethodGet, s.url+"/api/v1/threads/"+string(thread), nil, &detail); err != nil {
			t.Fatal(err)
		}
		return detail.Session.Status
	}
	first.until("the turn to end, which comes after its answer", func() bool { return status(first) == "completed" })
	first.stop()
	// The records as they were just before that turn ended, when the Hub had
	// confirmed none of them yet.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(home, "nodes", "local", "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`DELETE FROM outbound_events WHERE event_type='session.completed'; UPDATE outbound_events SET hub_acked=0; UPDATE sqlite_sequence SET seq=(SELECT max(node_event_seq) FROM outbound_events)`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	again := serve(t, home)
	defer again.stop()
	again.until("the device", again.online)
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if now := status(again); now != "completed" {
			t.Fatalf("the finished conversation is %q now", now)
		}
	}
	again.say(thread, "第二天")
}
