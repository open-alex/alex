package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/say"
)

const startsIn = 30 * time.Second

// Keeper is how the others on this device speak to who has the browser.
type Keeper struct {
	socket string
	client *http.Client
}

func at(socket string) *Keeper {
	return &Keeper{socket: socket, client: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socket)
		},
	}}}
}

func running(ctx context.Context, dir string) (*Keeper, about, bool) {
	raw, err := os.ReadFile(socketPath(dir))
	if err != nil {
		return nil, about{}, false
	}
	k := at(string(raw))
	var a about
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return k, a, k.call(ctx, http.MethodGet, "/about", nil, &a) == nil && a.Build != ""
}

// Reach finds the keeper of this device and starts it if there is none. One of another
// version makes room as soon as nobody uses it.
func Reach(ctx context.Context, dir string) (*Keeper, error) {
	k, a, ok := running(ctx, dir)
	if ok && (a.Build == build() || a.Busy) {
		return k, nil
	}
	if ok {
		_ = k.call(ctx, http.MethodPost, "/quit", nil, nil)
	}
	began, tried := time.Now(), time.Time{}
	for ; time.Since(began) < startsIn; time.Sleep(50 * time.Millisecond) {
		if k, a, ok := running(ctx, dir); ok && a.Build == build() {
			return k, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// The one before may still be on its way out, and the new one leaves then.
		if time.Since(tried) > 3*time.Second {
			if err := launch(ctx, dir); err != nil {
				return nil, err
			}
			tried = time.Now()
		}
	}
	return nil, errors.New("the browser did not start")
}

// launch starts the keeper outside of what ends with this program. It leaves the one
// that started it by itself, see Stay.
func launch(ctx context.Context, dir string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	run := []string{exe, "browser", "keep", "--dir", dir}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// A systemd unit takes everything along that was ever started in it.
	if runtime.GOOS == "linux" {
		if home := "/run/user/" + strconv.Itoa(os.Getuid()); isDir(home) {
			cmd := exec.CommandContext(ctx, "systemd-run", append([]string{"--user", "--scope", "--collect", "--quiet", "--"}, run...)...)
			cmd.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+home)
			if cmd.Run() == nil {
				return nil
			}
		}
	}
	return exec.CommandContext(ctx, run[0], run[1:]...).Run() // #nosec G204 -- this program itself
}

// KeeperLog is where the keeper writes what goes wrong.
func KeeperLog(dir string) string { return filepath.Join(dir, "browser", "keep.log") }

func (k *Keeper) call(ctx context.Context, method, path string, what, into any) error {
	raw, _ := json.Marshal(what)
	req, err := http.NewRequestWithContext(ctx, method, "http://browser"+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	res, err := k.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return errors.New(res.Status)
	}
	if into == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(into)
}

// Step tells what the agent of a conversation does now, or with no name that it is done.
// It says whether the owner has the browser himself.
func (k *Keeper) Step(ctx context.Context, talk string, s Step) (held bool, err error) {
	var got struct {
		Held bool `json:"held"`
	}
	err = k.call(ctx, http.MethodPost, "/step/"+url.PathEscape(talk), s, &got)
	return got.Held, err
}

// Ask has the owner do something in the browser.
func (k *Keeper) Ask(ctx context.Context, talk, what string) error {
	return k.call(ctx, http.MethodPost, "/asks/"+url.PathEscape(talk), Step{Target: what}, nil)
}

// Import puts in what was taken from a browser of the owner.
func (k *Keeper) Import(ctx context.Context, t Taken) (got Brought, err error) {
	var a about
	if err = k.call(ctx, http.MethodGet, "/about", nil, &a); err == nil && a.Build != build() {
		return got, say.Errorf("这台设备的浏览器正在用，还是更新前的版本。等它空下来再导入")
	}
	err = k.call(ctx, http.MethodPost, "/import", t, &got)
	return got, err
}

// View shows the browser of a conversation.
func (k *Keeper) View(ctx context.Context, talk string) (*websocket.Conn, error) {
	ws, _, err := websocket.Dial(ctx, "ws://browser/view/"+url.PathEscape(talk), &websocket.DialOptions{HTTPClient: k.client}) //nolint:bodyclose // the library closes it
	if err == nil {
		ws.SetReadLimit(longest)
	}
	return ws, err
}

// endpoint is where the program that drives pages finds those of a conversation.
func (k *Keeper) endpoint(talk string) string {
	return "ws+unix:" + k.socket + ":/agent/" + url.PathEscape(talk)
}
