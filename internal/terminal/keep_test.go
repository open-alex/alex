package terminal

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

type device struct {
	*testing.T
	net.Conn
	out    bytes.Buffer
	viewer string
	ended  *Note
}

func start(t *testing.T, script string) (string, chan error) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "alex-term") // a socket has a short name
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock, over := filepath.Join(dir, "s"), make(chan error, 1)
	go func() {
		over <- Keep(t.Context(), Spec{Socket: sock, Dir: dir, Args: []string{"/bin/sh", "-c", script}, Cols: 80, Rows: 24})
	}()
	return sock, over
}

func meet(t *testing.T, sock string) *device {
	t.Helper()
	for range 200 {
		if c, err := net.Dial("unix", sock); err == nil {
			t.Cleanup(func() { _ = c.Close() })
			return &device{T: t, Conn: c}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("nobody at the socket")
	return nil
}

func (d *device) attach(viewer string) {
	if err := Tell(d, Attach, Note{Viewer: viewer, Cols: 80, Rows: 24}); err != nil {
		d.Fatal(err)
	}
}

// until reads on, and says how much it has drawn if ack is set.
func (d *device) until(what string, ack bool, done func() bool) {
	d.Helper()
	_ = d.SetReadDeadline(time.Now().Add(10 * time.Second))
	for !done() {
		kind, body, err := Read(d)
		if err != nil {
			d.Fatalf("%s: %v, after %q", what, err, tail(d.out.String()))
		}
		var n Note
		switch kind {
		case Started:
			_ = json.Unmarshal(body, &n)
			d.viewer = n.Viewer
		case Output:
			d.out.Write(body)
			if ack {
				_ = Tell(d, Ack, Note{N: int64(len(body))})
			}
		case Ended:
			_ = json.Unmarshal(body, &n)
			d.ended = &n
		}
	}
}

func tail(s string) string { return s[max(0, len(s)-200):] }

func (d *device) sees(words string) {
	d.Helper()
	d.until(words, true, func() bool { return strings.Contains(d.out.String(), words) })
}

func TestTerminalOutlivesWhoServesIt(t *testing.T) {
	sock, over := start(t, `stty -echo; n=0; echo ready; while read x; do n=$((n+1)); echo "$x $n"; [ "$x" = leave ] && exit 3; done`)
	one := meet(t, sock)
	one.attach("a")
	one.sees("ready")
	_ = Write(one, Input, []byte("first\n"))
	one.sees("first 1")
	_ = one.Close() // the device program is replaced

	two := meet(t, sock)
	two.attach("b")
	two.sees("first 1") // as it was
	if two.viewer != "b" {
		t.Fatalf("serves %q", two.viewer)
	}
	_ = Write(two, Input, []byte("second\n"))
	two.sees("second 2")
	_ = Write(two, Input, []byte("leave\n"))
	two.until("end", true, func() bool { return two.ended != nil })
	if two.ended.Code != 3 || two.ended.Cut {
		t.Fatalf("%+v", *two.ended)
	}
	_ = two.Close() // before it was on record

	three := meet(t, sock)
	three.until("end once more", true, func() bool { return three.ended != nil })
	_ = Tell(three, Bye, Note{})
	select {
	case err := <-over:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stays although the end is on record")
	}
}

func TestProgramWaitsForThePage(t *testing.T) {
	sock, _ := start(t, `i=0; while [ $i -lt 40000 ]; do echo "line $i ................................"; i=$((i+1)); done; echo done; read x`)
	d := meet(t, sock)
	d.attach("a")
	d.until("a full window", false, func() bool { return d.out.Len() >= protocol.TerminalWindow })
	_ = d.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, body, err := Read(d); err == nil {
		t.Fatalf("%d bytes more than anybody has drawn", len(body))
	}
	_ = Tell(d, Ack, Note{N: int64(d.out.Len())})
	d.sees("\ndone")
	for _, line := range []string{"line 0 ", "line 20000 ", "line 39999 "} {
		if !strings.Contains(d.out.String(), line) {
			t.Errorf("%q is missing", line)
		}
	}
	_ = Tell(d, End, Note{})
	d.until("end", true, func() bool { return d.ended != nil })
	if !d.ended.Cut {
		t.Errorf("%+v", *d.ended)
	}
}

func TestProgramGoesOnWithoutAPage(t *testing.T) {
	sock, _ := start(t, `i=0; while [ $i -lt 90000 ]; do echo "line $i ................................"; i=$((i+1)); done; echo done; read x`)
	time.Sleep(time.Second)
	d := meet(t, sock)
	d.attach("late")
	d.sees("\ndone")
	if first, _, _ := strings.Cut(d.out.String(), "\r"); !strings.HasPrefix(first, "line ") {
		t.Errorf("begins in the middle: %q", first)
	}
}
