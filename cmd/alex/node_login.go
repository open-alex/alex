package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/version"
)

// loginFlags is what the owner said of the device to start.
type loginFlags struct {
	nodeID, name, hubURL, hubWS, token, pairToken string
	// keep leaves a pairing code alone if the credentials on disk still open the same Hub,
	// and writes nothing before the Hub has taken them.
	keep bool
}

// nodeLogin is what a device needs to connect. All of it is on disk as well by now.
type nodeLogin struct {
	dir, id      string
	others       []string // see node.DaemonConfig.OtherIDs
	name         string
	hubURL       string
	hubWS, token string
}

// signInAs finds out which device is meant and gets its credentials: from the flags, for a
// pairing code or from its folder.
func signInAs(ctx context.Context, cfg appConfig, ask loginFlags) (login nodeLogin, err error) {
	hn, _ := os.Hostname()
	nodeID, nodeName := strings.TrimSpace(ask.nodeID), strings.TrimSpace(ask.name)
	tok, pairTok := strings.TrimSpace(ask.token), ask.pairToken
	// Without a name it is the one called like this computer, unless only another
	// has run here. New credentials say nothing about whose folder they go into.
	if nodeName == "" && (tok != "" || pairTok != "" || readLine(filepath.Join(cfg.Home, "nodes", hn), "token") != "") {
		nodeID = cmp.Or(nodeID, hn)
	}
	if nodeID == "" {
		var fits []string
		for _, id := range startedBefore(cfg.Home) {
			if nodeName == "" || nodeName == cmp.Or(readLine(filepath.Join(cfg.Home, "nodes", id), "node_name"), id) {
				fits = append(fits, id)
			}
		}
		if len(fits) == 1 {
			nodeID = fits[0]
		} else if nodeName == "" && len(fits) > 1 {
			return login, say.Errorf("这里有几台设备的凭据：%s。加上 --node-id 指明启动哪一台", strings.Join(fits, say.T("、")))
		}
	}
	nodeID = cmp.Or(nodeID, nodeName, hn)
	if nodeID == "" {
		return login, fmt.Errorf("--node-id or --name required")
	}
	nodeDir := filepath.Join(cfg.Home, "nodes", nodeID)
	hubWS := strings.TrimSpace(ask.hubWS)
	asked := cmp.Or(strings.TrimRight(strings.TrimSpace(ask.hubURL), "/"), wsToHTTPBase(hubWS))
	saved := strings.TrimRight(readLine(nodeDir, "hub_url"), "/")
	hubBaseURL := cmp.Or(asked, saved, strings.TrimRight(cfg.HubURL, "/"))
	if hubWS == "" {
		hubWS = httpToWSBase(hubBaseURL) + "/ws/node"
	}
	// The credentials are only shown to the Hub they are from.
	if ask.keep && pairTok != "" && saved == hubBaseURL && readLine(nodeDir, "token") != "" {
		known, err := letsIn(ctx, hubBaseURL, nodeDir)
		if err != nil {
			return login, err
		}
		if known {
			pairTok = ""
		}
	}
	var otherIDs []string
	if tok == "" && pairTok == "" {
		nodeID, otherIDs = knownToHub(nodeDir)
	}
	nodeName = cmp.Or(nodeName, nodeID)

	files := map[string]string{}
	if asked != "" {
		files["hub_url"] = asked
	}
	switch {
	case tok != "":
		files["hub_url"], files["node_name"], files["node_id"] = hubBaseURL, nodeName, nodeID
	case pairTok != "":
		exch, err := exchangePairingTokenHTTP(ctx, hubBaseURL, pairTok, nodeID, nodeName)
		if err != nil {
			return login, fmt.Errorf("pair exchange failed: %w", err)
		}
		tok = exch.NodeToken
		nodeID, nodeName = cmp.Or(exch.NodeID, nodeID), cmp.Or(exch.NodeName, nodeName)
		files["hub_url"], files["node_name"], files["node_id"] = hubBaseURL, nodeName, nodeID
		node.Log.Printf("%q paired (id=%s)", nodeName, nodeID)
	default:
		if strings.TrimSpace(ask.name) == "" {
			nodeName = cmp.Or(readLine(nodeDir, "node_name"), nodeName)
		}
		if tok = readLine(nodeDir, "token"); tok == "" {
			var err error
			if tok, err = replaceLostToken(ctx, cfg, hubBaseURL, nodeName, nodeDir); tok == "" {
				if _, known := os.Stat(nodeDir); known == nil && err == nil && !answers(ctx, hubBaseURL) {
					return login, say.Errorf("这里没有「%s」的凭据，要向 Hub 补，但 %s 没有回应。先启动 Hub，再运行这条命令", nodeName, hubBaseURL)
				}
				return login, errors.Join(say.Errorf("这里没有「%s」的凭据，启动不了。在网页「设备」页点「配对设备」填同一个名字，再到这里运行给出的命令", nodeName), err)
			}
			nodeID, otherIDs = knownToHub(nodeDir)
		}
	}
	files["token"] = tok
	if ask.keep && ask.token == "" && pairTok == "" {
		if known, err := letsIn(ctx, hubBaseURL, nodeDir); err != nil {
			return login, err
		} else if !known {
			return login, say.Errorf("总台不认「%s」在这里的凭据，什么都没有改。在网页「设备」页点「配对设备」，填同一个名字并勾上「替换」，再运行给出的命令", nodeName)
		}
	}
	if ask.keep {
		files["hub_url"], files["node_name"] = hubBaseURL, nodeName
	}
	if err := keepLogin(nodeDir, files); err != nil {
		return login, err
	}
	return nodeLogin{dir: nodeDir, id: nodeID, others: otherIDs, name: nodeName, hubURL: hubBaseURL, hubWS: hubWS, token: tok}, nil
}

// letsIn asks the Hub whether it still takes the credentials in this folder. It is no
// connection of the device, so one that runs already is left alone.
func letsIn(ctx context.Context, hubURL, nodeDir string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	id, others := knownToHub(nodeDir)
	for _, id := range append([]string{id}, others...) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, hubURL+"/ws/node", nil)
		if err != nil {
			return false, err
		}
		req.Header.Set("Authorization", "Bearer "+readLine(nodeDir, "token"))
		req.Header.Set("X-Alex-Node-ID", id)
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			return false, say.Errorf("总台 %s 没有回应，什么都没有改：%w", hubURL, err)
		}
		_ = resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusUpgradeRequired: // past the check, and only then it misses the upgrade
			return true, nil
		case http.StatusUnauthorized:
		default:
			return false, say.Errorf("总台 %s 没有照常回应（HTTP %d），什么都没有改。核对地址，再运行一次", hubURL, resp.StatusCode)
		}
	}
	return false, nil
}

// upState is what a running device program leaves in its folder for "alex node status".
type upState struct {
	Pid       int       `json:"pid"`
	Started   time.Time `json:"started"`
	Connected bool      `json:"connected"`
	Since     time.Time `json:"since,omitzero"` // connected without a break
	Error     string    `json:"error,omitempty"`
	Version   string    `json:"version,omitempty"`
	Commit    string    `json:"commit,omitempty"`
	Service   string    `json:"service,omitempty"`
}

// deviceHold is held by the one program that runs a device from its folder.
type deviceHold struct {
	mu   sync.Mutex
	lock *os.File
	path string
	now  upState
}

const upLock = "up.lock"

// holdDevice refuses a second program for a device: the two would throw each other out for
// ever. The one before may still be on its way out.
func holdDevice(nodeDir string) (*deviceHold, error) {
	f, err := os.OpenFile(filepath.Join(nodeDir, upLock), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for end := time.Now().Add(5 * time.Second); syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil; time.Sleep(50 * time.Millisecond) { // #nosec G115 -- a small number
		if time.Now().After(end) {
			_ = f.Close()
			return nil, say.Errorf("这台设备已经在这里跑着了，不再起第二个。用 alex node status 看它的情况")
		}
	}
	h := &deviceHold{lock: f, path: filepath.Join(nodeDir, "state.json"), now: upState{Pid: os.Getpid(), Started: time.Now(), Version: version.Version, Commit: version.Commit, Service: keptRunningBy()}}
	h.write()
	return h, nil
}

func (h *deviceHold) write() {
	raw, _ := json.Marshal(h.now)
	if tmp := h.path + ".new"; os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, h.path)
	}
}

func (h *deviceHold) note(connected bool, why error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if connected && !h.now.Connected {
		h.now.Since = time.Now()
	} else if !connected {
		h.now.Since = time.Time{}
	}
	h.now.Connected, h.now.Error = connected, ""
	if why != nil {
		h.now.Error = why.Error()
	}
	h.write()
}

func (h *deviceHold) release() {
	_ = os.Remove(h.path)
	_ = h.lock.Close()
}

// held tells whether somebody has a lock file. Whoever is gone has none.
func held(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK) // #nosec G115 -- a small number
}

// running is the state of the program that runs this device now, if one does that says so.
func running(nodeDir string) (now upState, ok bool) {
	raw, err := os.ReadFile(filepath.Join(nodeDir, "state.json"))
	if err != nil || json.Unmarshal(raw, &now) != nil || !held(filepath.Join(nodeDir, upLock)) {
		return upState{}, false
	}
	return now, true
}

const serviceEnv = "ALEX_NODE_SERVICE" // in the services Alex writes

// keptRunningBy tells what will start this very process again, also where the owner has
// written the service himself.
func keptRunningBy() string {
	label := os.Getenv("XPC_SERVICE_NAME") // "0" in a terminal, "application.…" below a program with a window
	switch {
	case os.Getenv(serviceEnv) != "":
		return os.Getenv(serviceEnv)
	case os.Getenv("SYSTEMD_EXEC_PID") == strconv.Itoa(os.Getpid()):
		return protocol.ServiceSystemd
	case label != "" && label != "0" && !strings.HasPrefix(label, "application."):
		return protocol.ServiceLaunchd
	}
	return protocol.ServiceNone
}

// startedAnew has launchd end this process and start its service again. macOS goes on taking
// a process for the file it was started from, also once it runs a newer program in place, and
// asks the owner about the same folders after every upgrade. It is false where launchd does
// not run this very process or does not do it: the program then goes on in place, as elsewhere.
func startedAnew(ctx context.Context) bool {
	if keptRunningBy() != protocol.ServiceLaunchd || os.Getenv("ALEX_PAIR_TOKEN") != "" ||
		slices.ContainsFunc(os.Args, func(arg string) bool { return strings.HasPrefix(strings.TrimLeft(arg, "-"), "pair-token") }) { // used up
		return false
	}
	// The label is handed down to whatever a service starts, this program perhaps among it.
	service := launchDomain() + "/" + os.Getenv("XPC_SERVICE_NAME")
	out, err := tool(ctx, "launchctl", "print", service)
	if m := launchPid.FindStringSubmatch(out); err != nil || m == nil || m[1] != strconv.Itoa(os.Getpid()) {
		return false
	}
	_, err = tool(ctx, "launchctl", "kickstart", "-k", service)
	return err == nil
}

// startsAt tells whether the program in a file runs here at all.
func startsAt(ctx context.Context, exe string) bool {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, exe, "version").Run() == nil // #nosec G204 -- this program itself
}
