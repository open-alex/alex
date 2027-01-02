package larkarchive

import (
	"encoding/json"
	"net"
	"os"
	"runtime"
	"testing"
)

func TestLarkAgentXGrants(t *testing.T) {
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
			if in.Decode(&req) != nil || req["Op"] != "manifest" || req["Protocol"] != lxProtocol {
				done <- false
				return
			}
			if out.Encode(lxManifest{Protocol: lxProtocol, Name: "x", Tenant: "t", Account: account, Chats: []string{"room"}}) != nil {
				done <- false
				return
			}
			if in.Decode(&req) != nil {
				done <- !wantRead
				return
			}
			done <- wantRead && req["Op"] == "events_next" && out.Encode(lxBatch{Epoch: "first"}) == nil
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

func TestLarkAgentXReplayAndGaps(t *testing.T) {
	src := Config{Binding: Binding{Account: "me", Chats: []string{"room"}}}
	var batch lxBatch
	if err := json.Unmarshal([]byte(`{"Epoch":"a","Head":4,"Items":[
		{"ID":"1","SenderType":"user","Chat":"room","Sender":"me","At":1},
		{"ID":"2","SenderType":"unknown","Chat":"room","Sender":"other","At":2},
		{"ID":"3","SenderType":"user","Chat":"room","Sender":"peer","At":3,"Thread":"topic","Parent":"parent"}]}`), &batch); err != nil {
		t.Fatal(err)
	}
	q := Request{Cursor: "a.0"}
	p, e := batch.page(&src, q)
	if e != nil || p.Gap || !p.More || p.Next != "a.3" || len(p.Records) != 3 || p.Records[0].Incoming || p.Records[1].Incoming || !p.Records[2].Live || p.Records[2].Thread != "topic" {
		t.Fatal(p, e)
	}
	if p.Records[0].Fresh || !p.Records[1].Fresh || !p.Records[2].Fresh { // a bot speaks as well
		t.Fatal(p)
	}
	q.Recover = true
	if p, e = batch.page(&src, q); e != nil || p.Records[2].Live || p.Records[1].Fresh {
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

func TestLarkAgentXNamesOnlyWhatWasAsked(t *testing.T) {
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
		return lxNamed(json.NewEncoder(a), json.NewDecoder(a), &Config{Binding: Binding{Exclude: []string{"secret"}}}, q)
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
	if p, e = ask(Request{Chats: []string{"room"}}, `{"Chats":{"room":{"Name":"a","Open":"javascript:"}}}`); e != nil || len(p.Names) != 0 {
		t.Fatal("took a number that is none of Feishu's", p, e)
	}
	if _, e = lxNamed(nil, nil, &Config{Binding: Binding{Exclude: []string{"secret"}}}, Request{Chats: []string{"secret"}}); e == nil {
		t.Fatal("asked about an excluded conversation")
	}
}
