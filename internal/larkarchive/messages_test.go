package larkarchive

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

var feishuLike = App{ID: "feishu", Name: "飞书", Open: "https://applink.feishu.cn/client/chat/open?openChatId={chat}", Marks: []string{MarkToMe, MarkPrivate}}

func TestMessageSourceGrants(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("private Unix socket")
	}
	t.Chdir(t.TempDir())
	if err := os.Mkdir("node", 0700); err != nil {
		t.Fatal(err)
	}
	const path = "node/lx.sock"
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	src := Config{Binding: Binding{Name: "x", Provider: "larkagentx", Chats: []string{"room"}}, Socket: "lx.sock"}
	save := func() {
		raw, _ := json.Marshal([]Config{src})
		if e := os.WriteFile("node/feishu-sources.json", raw, 0600); e != nil {
			t.Fatal(e)
		}
	}
	save()
	q := Request{Name: "x"}
	call := func(account string, wantRead bool) (Page, error) {
		t.Helper()
		done := make(chan bool, 1)
		go func() {
			c, e := l.Accept()
			if e != nil {
				done <- false
				return
			}
			defer func() { _ = c.Close() }()
			in, out := json.NewDecoder(c), json.NewEncoder(c)
			var req map[string]string
			if in.Decode(&req) != nil || req["Op"] != "manifest" || req["Protocol"] != MessagesProtocol {
				done <- false
				return
			}
			if out.Encode(feedManifest{Protocol: MessagesProtocol, App: feishuLike, Name: "x", Tenant: "t", Account: account, Chats: []string{"room"}}) != nil {
				done <- false
				return
			}
			if in.Decode(&req) != nil {
				done <- !wantRead
				return
			}
			done <- wantRead && req["Op"] == "events_next" && out.Encode(feedBatch{Epoch: "first"}) == nil
		}()
		p, e := Read(t.Context(), "node", q, nil)
		if !<-done {
			t.Fatal("unexpected subscription or handshake")
		}
		return p, e
	}
	p, e := call("me", false)
	if e != nil || p.Binding.Pin == "" || !p.Binding.LiveOnly || p.Next != "" {
		t.Fatal(p, e)
	}
	q.Pin = p.Binding.Pin
	p, e = call("me", true)
	if e != nil || p.Next != "first.0" || p.Part != Changes {
		t.Fatal(p, e)
	}
	if _, e = call("changed", false); e == nil {
		t.Fatal("changed account")
	}
	src.Chats = nil
	save()
	if _, e = call("me", false); e == nil {
		t.Fatal("filter mismatch")
	}
	src.HistoryDays = 7
	save()
	if _, e = Read(t.Context(), "node", q, nil); e == nil {
		t.Fatal("unsupported history")
	}
}

func TestMessageSourceReplayAndGaps(t *testing.T) {
	src := Config{Binding: Binding{Account: "me", Chats: []string{"room"}}}
	var batch feedBatch
	if err := json.Unmarshal([]byte(`{"Epoch":"a","Head":4,"Items":[
		{"ID":"1","SenderType":"user","Chat":"room","Sender":"me","At":1},
		{"ID":"2","SenderType":"unknown","Chat":"room","Sender":"other","At":2},
		{"ID":"3","SenderType":"user","Chat":"room","Sender":"peer","At":3,"ToMe":true,"Thread":"topic","Parent":"parent"}]}`), &batch); err != nil {
		t.Fatal(err)
	}
	q := Request{Cursor: "a.0"}
	p, e := batch.page(&src, q)
	if e != nil || p.Gap || !p.More || p.Next != "a.3" || len(p.Records) != 3 || p.Records[0].Incoming || p.Records[1].Incoming || !p.Records[2].Live || p.Records[2].Thread != "topic" || !p.Records[2].ToMe || p.Records[2].Private {
		t.Fatal(p, e)
	}
	q.Recover = true
	if p, e = batch.page(&src, q); e != nil || p.Records[2].Live {
		t.Fatal("replayed live", p, e)
	}
	q.Recover = false
	batch.Epoch = "b"
	if p, e = batch.page(&src, q); e != nil || !p.Gap || p.Records[2].Live {
		t.Fatal("missed restart")
	}
	batch.Epoch = "a"
	batch.Start = 1
	if p, e = batch.page(&src, q); e != nil || !p.Gap || p.Records[2].Live {
		t.Fatal("missed overflow")
	}
	batch.Items[1].Chat = "excluded"
	if _, e = batch.page(&src, q); e == nil {
		t.Fatal("crossed chat scope")
	}
}

func TestMessageSourceNamesOnlyWhatWasAsked(t *testing.T) {
	ask := func(q Request, answer string) (Page, error) {
		t.Helper()
		a, b := net.Pipe()
		defer func() { _ = a.Close() }()
		go func() {
			defer func() { _ = b.Close() }()
			var req struct {
				Op            string
				Chats, People []string
				Apps          []string
			}
			if json.NewDecoder(b).Decode(&req) != nil || req.Op != Names || req.Chats == nil || req.People == nil {
				return
			}
			_, _ = b.Write([]byte(answer))
		}()
		return feedNames(json.NewEncoder(a), json.NewDecoder(a), &Config{Binding: Binding{Exclude: []string{"secret"}}}, q)
	}
	answer := `{"Chats":{"room":{"Name":"彩排群","Open":"oc_1","Direct":false},"secret":{"Name":"x"}},"People":{"peer":"小周","else":"y"}}`
	p, e := ask(Request{Chats: []string{"room"}, People: []string{"peer", "quiet"}}, answer)
	if e != nil || len(p.Names) != 2 || p.Names[0].Open != "oc_1" || p.Names[1].Name != "小周" {
		t.Fatal(p, e)
	}
	// A plugin of before says nothing of who is a bot. One of now may not make a bot pass with an address.
	if p.Names[1].Is != "" || p.Names[1].Mail != "" {
		t.Fatal(p)
	}
	p, e = ask(Request{People: []string{"peer", "helper", "odd"}, Apps: []string{"77", "78"}},
		`{"People":{"peer":"小周","helper":"小数","odd":"z"},"Kinds":{"peer":"user","helper":"agent","odd":"root"},"Mail":{"peer":"zhouyi.x","helper":"x"},"Apps":{"77":"日报助手","79":"y"}}`)
	if e != nil || len(p.Names) != 4 || p.Names[0].Is != "user" || p.Names[0].Mail != "zhouyi.x" || p.Names[1].Is != "agent" || p.Names[1].Mail != "" ||
		p.Names[2].Is != "" || p.Names[3] != (Name{Kind: NameApp, ID: "77", Name: "日报助手"}) {
		t.Fatal(p, e)
	}
	if p, e = ask(Request{Chats: []string{"room"}}, `{"Chats":{"room":{"Name":"a","Open":"oc_1&to=x y"}}}`); e != nil || len(p.Names) != 0 {
		t.Fatal("took a number that is more than one", p, e)
	}
	if _, e = feedNames(nil, nil, &Config{Binding: Binding{Exclude: []string{"secret"}}}, Request{Chats: []string{"secret"}}); e == nil {
		t.Fatal("asked about an excluded conversation")
	}
}

func TestAnAppLeadsToOneSiteOnly(t *testing.T) {
	for _, bad := range []App{
		{ID: "Slack", Name: "x"}, {ID: "slack"}, {ID: "slack", Name: " x"}, {ID: "slack", Name: "a\nb"}, {ID: "slack", Name: "x", Marks: []string{"admin"}},
		{ID: "slack", Name: "x", Open: "http://slack.test/{chat}"}, {ID: "slack", Name: "x", Open: "javascript:alert('{chat}')"}, {ID: "slack", Name: "x", Open: "https://slack.test/"},
		{ID: "slack", Name: "x", Open: "https://{chat}.test/"}, {ID: "slack", Name: "x", Open: "https://slack{chat}"}, {ID: "slack", Name: "x", Open: "https://me@slack.test/{chat}"}, {ID: "slack", Name: "x", Open: "https://slack.test/{chat}/{chat}"},
	} {
		if bad.sound() {
			t.Errorf("took %+v", bad)
		}
	}
	if !feishuLike.sound() || feishuLike.Link("oc_1") != "https://applink.feishu.cn/client/chat/open?openChatId=oc_1" || feishuLike.Link("") != "" || feishuLike.Link("a&b") != "" {
		t.Fatal(feishuLike.Link("oc_1"))
	}
}

// What others start from has to speak as it is written.
func TestTheExampleSource(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil || exec.Command(python, "-c", "import asyncio; asyncio.timeout").Run() != nil {
		t.Skip("needs Python 3.11")
	}
	program, err := filepath.Abs("../../plugins/messages-example/source.py")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err = os.Mkdir("node", 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string, flag int) {
		t.Helper()
		f, err := os.OpenFile("node/"+name, flag|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, err = f.WriteString(text)
			err = errors.Join(err, f.Close())
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	write("feishu-sources.json", `[{"Name":"team","Provider":"messages","Socket":"team.sock","Exclude":["secret"]}]`, 0)
	write("team.example.json", `{"App":{"ID":"slack","Name":"Slack","Open":"https://slack.test/c/{chat}","Marks":["to_me","private"]},"Chats":{"c1":"general"},"People":{"mia":"Mia"}}`, 0)
	write("team.jsonl", `{"ID":"0","Chat":"c1","Sender":"mia","Text":"from before"}`+"\n", 0)
	cmd := exec.CommandContext(t.Context(), python, "-B", program, "--node-dir", "node", "--name", "team")
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	q := Request{Name: "team"}
	var p Page
	for range 100 {
		if p, err = Read(t.Context(), "node", q, nil); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil || p.App.ID != "slack" || p.App.Link("c1") != "https://slack.test/c/c1" || !p.Binding.LiveOnly || p.Next != "" {
		t.Fatal(p, err)
	}
	q.Pin = p.Binding.Pin
	if p, err = Read(t.Context(), "node", q, nil); err != nil || len(p.Records) != 0 || p.Next == "" {
		t.Fatal("handed over what came before", p, err)
	}
	write("team.jsonl", `{"ID":"1","Chat":"secret","Sender":"mia","Text":"not for him"}`+"\n"+`{"ID":"2","Chat":"c1","Sender":"mia","Text":"are you there","ToMe":true}`+"\n", os.O_APPEND)
	q.Cursor = p.Next
	if p, err = Read(t.Context(), "node", q, nil); err != nil || len(p.Records) != 1 || p.Records[0].ID != "2" || !p.Records[0].ToMe || !p.Records[0].Live || p.Gap {
		t.Fatal(p, err)
	}
	q.Cursor = p.Next
	if p, err = Read(t.Context(), "node", q, nil); err != nil || len(p.Records) != 0 || p.Next != q.Cursor {
		t.Fatal("said it twice", p, err)
	}
	if p, err = Read(t.Context(), "node", Request{Name: "team", Pin: q.Pin, Part: Names, Chats: []string{"c1"}, People: []string{"mia", "who"}}, nil); err != nil || len(p.Names) != 2 || p.Names[0].Name != "general" || p.Names[1].Name != "Mia" {
		t.Fatal(p, err)
	}
}
