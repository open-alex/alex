package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/klauspost/compress/zstd"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
)

// A real socket, no download server. Lose the first receipt, reconnect,
// report only the prefix actually written and require a separate commit.
func TestUpgradeBinaryReconnect(t *testing.T) {
	h := newTestHub(t)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	id := domain.NodeID("nod_stream")
	if err := h.store.UpsertNode(ctx, domain.Node{ID: id, Name: "stream", AuthTokenHash: store.HashToken("test-stream")}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	defer srv.Close()
	var c *websocket.Conn
	send := func(msg protocol.WireMessage) {
		b, _ := json.Marshal(msg)
		if err := c.Write(ctx, websocket.MessageText, b); err != nil {
			t.Fatal(err)
		}
	}
	read := func(kind websocket.MessageType) []byte {
		typ, b, err := c.Read(ctx)
		if err != nil || typ != kind {
			t.Fatalf("expected %d: %d %v", kind, typ, err)
		}
		return b
	}
	receive := func() protocol.WireMessage {
		var msg protocol.WireMessage
		if err := json.Unmarshal(read(websocket.MessageText), &msg); err != nil {
			t.Fatal(err)
		}
		return msg
	}
	started := time.Now()
	connect := func() {
		sock, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer test-stream"}, "X-Alex-Node-Id": {string(id)}}, CompressionMode: websocket.CompressionNoContextTakeover})
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
		sock.SetReadLimit(protocol.MaxWSFrameBytes)
		t.Cleanup(func() { _ = sock.CloseNow() })
		c = sock
		reg, _ := json.Marshal(protocol.NodeRegisterParams{NodeName: "stream", Version: "3.0.1", Commit: upgradeOld, ProtocolVersion: version.ProtocolVersion, UpdatePlatform: "linux/amd64", UpdateStream: true, StartedAt: started})
		send(protocol.WireMessage{ID: "register", Method: protocol.MethodNodeRegister, Params: reg})
		if msg := receive(); msg.Error != nil || msg.ID != "register" {
			t.Fatal(msg)
		}
	}
	connect()
	data := make([]byte, 2<<20)
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range data[:1<<20] {
		data[i] = byte(rng.Uint32())
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "test")
	// The receiver will decline this adjacent base and demand a full image.
	previous := buildStreamBase(t, ctx, path+".previous")
	data = append(previous, data...)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	target := domain.BootstrapTarget{GOOS: "linux", GOARCH: "amd64", Version: "3.0.2", Commit: upgradeNew, SizeBytes: int64(len(data)), SHA256: streamDigest(data)}
	if !h.startUpgrade(ctx, id, h.nodes.conn(id), target, upgradeOld, f, nil, upgradeKept{}) {
		t.Fatal("start")
	}
	var received []byte
	var offer protocol.StageProgram
	delta := receive()
	var first protocol.StageProgram
	if delta.Method != protocol.MethodStageProgram || json.Unmarshal(delta.Params, &first) != nil || first.Base != streamDigest(previous) {
		t.Fatal("no delta offer", first)
	}
	send(protocol.WireMessage{ID: delta.ID, Error: &protocol.WireError{Code: protocol.CodeNeedFull}})
	for i := range 2 {
		msg := receive()
		var q protocol.StageProgram
		if msg.Method != protocol.MethodStageProgram || json.Unmarshal(msg.Params, &q) != nil || q.Base != "" || q.Target != target || i > 0 && q != offer {
			t.Fatal("wrong offer", q)
		}
		offer = q
		ack, _ := json.Marshal(protocol.StageReply{OK: true, Offset: int64(len(received))})
		send(protocol.WireMessage{ID: msg.ID, Result: ack})
		for int64(len(received)) < offer.Size {
			rpc, off, b := protocol.ReadProgramFrame(read(websocket.MessageBinary))
			if rpc == "" || off != int64(len(received)) {
				t.Fatalf("offset %d, want %d", off, len(received))
			}
			received = append(received, b...)
			if i == 0 {
				_ = c.CloseNow()
				waitForCondition(t, 3*time.Second, func() bool { return !h.nodes.IsOnline(id) }, "lost connection")
				connect()
				break
			}
			send(protocol.WireMessage{ID: rpc, Result: json.RawMessage(`{"ok":true}`)})
		}
	}
	final := receive()
	var q protocol.DeviceUpdate
	if final.Method != protocol.MethodDeviceUpdate || json.Unmarshal(final.Params, &q) != nil || q.Target != target || q.Offset != target.SizeBytes || len(q.Block) != 0 || q.Cancel {
		t.Fatal("wrong commit", q)
	}
	send(protocol.WireMessage{ID: final.ID, Result: json.RawMessage(`{"ok":true}`)})
	select {
	case <-h.upgrades.of(id).done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	dec, err := zstd.NewReader(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	plain, err := dec.DecodeAll(received, nil)
	if err != nil || !bytes.Equal(plain, data) || streamDigest(received) != offer.SHA256 {
		t.Fatal("stream changed", err)
	}
	if got := h.upgradeOf(t.Context(), id); got.Step != domain.UpgradeRestart || got.Sent != offer.Size || got.Size != offer.Size {
		t.Fatal(got)
	}
}

func TestUpgradeStreamCannotResumeAfterSwitchOrNewKey(t *testing.T) {
	old := &nodeConn{key: "first", updateStream: true}
	next := &nodeConn{key: "second", registered: true, updateStream: true, commit: upgradeOld}
	nh := &NodeHub{conns: map[domain.NodeID]*nodeConn{"id": next}}
	r := &upgradeRun{old: old, view: domain.NodeUpgrade{Step: domain.UpgradeDownload}}
	if r.reconnected(t.Context(), nh, "id", upgradeOld) != nil {
		t.Fatal("different device")
	}
	next.key = old.key
	r.view.Step = domain.UpgradeInstall
	if r.reconnected(t.Context(), nh, "id", upgradeOld) != nil {
		t.Fatal("already installing")
	}
}

func buildStreamBase(t *testing.T, ctx context.Context, path string) []byte {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "cmd", "alex"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"go.mod": "module github.com/open-alex/alex\n\ngo 1.23\n", "cmd/alex/main.go": "package main\nfunc main(){}\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	flags := "-X github.com/open-alex/alex/internal/version.Version=3.0.1 -X github.com/open-alex/alex/internal/version.Commit=" + upgradeOld
	build := exec.CommandContext(ctx, "go", "build", "-ldflags", flags, "-o", path, "./cmd/alex")
	build.Dir = dir
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	previous, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return previous
}

func TestUpgradeCrossVersionBase(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "releases")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "alex-linux-amd64")
	write := func(t *testing.T, name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(t, path, []byte("current"))
	write(t, path+".previous", []byte("unrelated intermediate build"))
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	q := protocol.DeviceUpdate{FromCommit: upgradeOld, Target: domain.BootstrapTarget{GOOS: "linux", GOARCH: "amd64", Version: "3.0.9", Commit: upgradeNew}}
	cache := path + ".base-" + upgradeOld
	previous := buildStreamBase(t, t.Context(), cache)
	if !bytes.Equal(programBase(home, f, &q), previous) {
		t.Fatal("missed the device's build after intermediate releases")
	}
	for _, name := range []string{"wrong commit", "wrong arch", "symlink", "corrupt", "absent"} {
		t.Run(name, func(t *testing.T) {
			other := t.TempDir()
			dir := filepath.Join(other, "releases")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			bad := q
			file := filepath.Join(dir, filepath.Base(cache))
			switch name {
			case "wrong commit":
				bad.FromCommit = strings.Repeat("c", 40)
				write(t, filepath.Join(dir, "alex-linux-amd64.base-"+bad.FromCommit), previous)
			case "wrong arch":
				bad.Target.GOARCH = "arm64"
				write(t, filepath.Join(dir, "alex-linux-arm64.base-"+upgradeOld), previous)
			case "symlink":
				if err := os.Symlink(cache, file); err != nil {
					t.Fatal(err)
				}
			case "corrupt":
				write(t, file, []byte("not a Go program"))
			}
			if programBase(other, f, &bad) != nil {
				t.Fatal("unsafe base used")
			}
		})
	}
	write(t, cache, []byte("broken cache"))
	write(t, path+".previous", previous)
	if !bytes.Equal(programBase(home, f, &q), previous) {
		t.Fatal("lost the previous release from before the cache existed")
	}
}
