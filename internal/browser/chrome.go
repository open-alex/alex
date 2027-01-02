package browser

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// message is one of the DevTools protocol, in either direction.
type message struct {
	ID      int64           `json:"id,omitempty"`
	Session string          `json:"sessionId,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

// chrome is the running browser. It is spoken to over a pipe, so no port is open that
// another program of this computer could drive it through.
type chrome struct {
	cmd  *exec.Cmd
	gone chan struct{}

	mu   sync.Mutex
	in   *os.File
	last int64
	wait map[int64]func(message)
}

var errBrowserGone = errors.New("the browser is gone")

// startChrome runs the browser. hear gets every event, in order, and must not wait for
// an answer of the browser.
func startChrome(program, profile string, hear func(message)) (*chrome, error) {
	args := append(append([]string{}, profileFlags...), "--headless=new", "--remote-debugging-pipe", "--no-startup-window",
		"--user-data-dir="+profile, "--window-size=1280,800", "--hide-crash-restore-bubble", "--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding", "--disable-background-timer-throttling", "--mute-audio")
	if agent := userAgent(program); agent != "" {
		args = append(args, "--user-agent="+agent)
	}
	return runChrome(program, args, hear)
}

// runChrome starts it with just these flags.
func runChrome(program string, args []string, hear func(message)) (*chrome, error) {
	if os.Geteuid() == 0 { // Chrome does not start for root otherwise
		args = append(args, "--no-sandbox")
	}
	toRead, toWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	fromRead, fromWrite, err := os.Pipe()
	if err != nil {
		return nil, errors.Join(err, toRead.Close(), toWrite.Close())
	}
	cmd := exec.Command(program, args...) // #nosec G204 -- the browser of this device
	cmd.ExtraFiles = []*os.File{toRead, fromWrite}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	_, _ = toRead.Close(), fromWrite.Close()
	if err != nil {
		return nil, errors.Join(err, toWrite.Close(), fromRead.Close())
	}
	c := &chrome{cmd: cmd, in: toWrite, gone: make(chan struct{}), wait: map[int64]func(message){}}
	go c.read(fromRead, hear)
	return c, nil
}

// userAgent is that of the browser itself, as it would be in a window, and with a mark.
func userAgent(program string) string {
	out, err := exec.Command(program, "--version").Output() // #nosec G204 -- the browser of this device
	if err != nil {
		return ""
	}
	number := regexp.MustCompile(`\d+`).FindString(string(out))
	system := "X11; Linux x86_64"
	if runtime.GOOS == "darwin" {
		system = "Macintosh; Intel Mac OS X 10_15_7"
	}
	return "Mozilla/5.0 (" + system + ") AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + number + ".0.0.0 Safari/537.36 " + protocol.BrowserMark
}

func (c *chrome) read(from *os.File, hear func(message)) {
	defer func() {
		_ = from.Close()
		_ = c.cmd.Wait()
		c.mu.Lock()
		waiting := c.wait
		c.wait = nil
		_ = c.in.Close()
		c.mu.Unlock()
		for _, done := range waiting {
			done(message{Error: json.RawMessage(`{"message":"the browser is gone"}`)})
		}
		close(c.gone)
	}()
	lines := bufio.NewReaderSize(from, 1<<20)
	for {
		raw, err := lines.ReadBytes(0)
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(bytes.TrimSuffix(raw, []byte{0}), &m) != nil {
			continue
		}
		if m.ID == 0 {
			hear(m)
			continue
		}
		c.mu.Lock()
		done := c.wait[m.ID]
		delete(c.wait, m.ID)
		c.mu.Unlock()
		if done != nil {
			done(m)
		}
	}
}

// send asks for something. done is called in order with the events, or never waited for
// if it is nil.
func (c *chrome) send(session, method string, params any, done func(message)) {
	raw, _ := json.Marshal(params)
	if params == nil {
		raw = []byte("{}")
	}
	c.mu.Lock()
	if c.wait == nil {
		c.mu.Unlock()
		if done != nil {
			go done(message{Error: json.RawMessage(`{"message":"the browser is gone"}`)})
		}
		return
	}
	c.last++
	if done != nil {
		c.wait[c.last] = done
	}
	line, _ := json.Marshal(message{ID: c.last, Session: session, Method: method, Params: raw})
	_, _ = c.in.Write(append(line, 0)) // if it is gone, read says so to all who wait
	c.mu.Unlock()
}

// ask waits for the answer. Never from what hears the events.
func (c *chrome) ask(session, method string, params, into any) error {
	got := make(chan message, 1)
	c.send(session, method, params, func(m message) { got <- m })
	select {
	case m := <-got:
		if m.Error != nil {
			var said struct {
				Message string `json:"message"`
			}
			_ = json.Unmarshal(m.Error, &said)
			return errors.New(method + ": " + said.Message)
		}
		if into == nil {
			return nil
		}
		return json.Unmarshal(m.Result, into)
	case <-time.After(20 * time.Second):
		return errors.New(method + ": no answer")
	}
}

// quit lets the browser write down what it knows, and ends it if it does not.
func (c *chrome) quit() {
	c.send("", "Browser.close", nil, nil)
	select {
	case <-c.gone:
	case <-time.After(10 * time.Second):
		_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
		<-c.gone
	}
}
