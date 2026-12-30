package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/version"
)

// kept is what "alex node install" has set up for a device. It is next to its credentials.
type kept struct {
	Kind        string `json:"kind"`
	AllowUpdate bool   `json:"allow_update,omitempty"`
	Harnesses   string `json:"harnesses,omitempty"`
	Labels      string `json:"labels,omitempty"`
}

func readKept(nodeDir string) (k kept) {
	raw, _ := os.ReadFile(filepath.Join(nodeDir, "service.json"))
	_ = json.Unmarshal(raw, &k)
	return k
}

var shellPlain = regexp.MustCompile(`^[\w@%+=:,./-]+$`)

func shellWord(s string) string {
	if shellPlain.MatchString(s) {
		return s
	}
	return node.ShellQuote(s)
}

// folderOf finds the folder of a device by the ID it has at the Hub, which is all the page knows.
func folderOf(home, id string) string {
	id = strings.TrimSpace(id)
	if id == "" || readLine(filepath.Join(home, "nodes", id), "token") != "" {
		return id
	}
	devices, _ := os.ReadDir(filepath.Join(home, "nodes"))
	for _, d := range devices {
		if dir := filepath.Join(home, "nodes", d.Name()); readLine(dir, "node_id") == id && readLine(dir, "token") != "" {
			return d.Name()
		}
	}
	return id
}

func specOf(cfg appConfig, nodeDir, name string, k kept) (serviceSpec, error) {
	exe, err := os.Executable()
	if err != nil {
		return serviceSpec{}, err
	}
	home, err := filepath.Abs(cfg.Home)
	if err != nil {
		return serviceSpec{}, err
	}
	s := serviceSpec{unit: unitName(nodeDir), name: name, nodeDir: nodeDir, exe: exe, args: []string{"node", "up", "--node-id", filepath.Base(nodeDir)}}
	if k.AllowUpdate {
		s.args = append(s.args, "--allow-update")
	}
	if k.Harnesses != "" {
		s.args = append(s.args, "--harnesses", k.Harnesses)
	}
	if k.Labels != "" {
		s.args = append(s.args, "--labels", k.Labels)
	}
	s.env = [][2]string{{"ALEX_HOME", home}, {serviceEnv, k.Kind}}
	// A service begins with next to nothing. These say where things are, and none is a secret.
	for _, key := range []string{"PATH", "LANG", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "PI_CODING_AGENT_DIR", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
		"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "ALL_PROXY", "https_proxy", "http_proxy", "no_proxy", "all_proxy"} {
		if v := os.Getenv(key); v != "" && !withPassword(key, v) {
			s.env = append(s.env, [2]string{key, v})
		}
	}
	for _, kv := range s.env {
		if err := oneLine(kv[1]); err != nil {
			return s, err
		}
	}
	return s, oneLine(append([]string{exe, name, nodeDir}, s.args...)...)
}

func withPassword(key, value string) bool {
	return strings.HasSuffix(strings.ToLower(key), "_proxy") && strings.Contains(value, "@")
}

// notCarried names the variables of this terminal that an executor might need and that are
// not written into a file.
func notCarried() (names []string) {
	for _, kv := range os.Environ() {
		key, value, _ := strings.Cut(kv, "=")
		for _, prefix := range []string{"ANTHROPIC_", "OPENAI_", "GOOGLE_", "GEMINI_"} {
			if strings.HasPrefix(key, prefix) {
				names = append(names, key)
			}
		}
		if withPassword(key, value) {
			names = append(names, key)
		}
	}
	slices.Sort(names)
	return names
}

// serviceFlags are shared by the three commands about the service of a device.
func serviceFlags(name string) (fs *flag.FlagSet, nodeID, nodeName *string) {
	fs = flag.NewFlagSet(name, flag.ContinueOnError)
	return fs, fs.String("node-id", "", "which device, if there are several here: its folder or its ID at the Hub"), fs.String("name", "", "human-readable node name")
}

// installNode pairs a device if it has to, and has it run in the background from now on. It
// can be repeated: what is in place stays, and one that runs in a terminal is taken over
// with the credentials it has.
func installNode(ctx context.Context, cfg appConfig, args []string) error {
	fs, nodeID, name := serviceFlags("node install")
	hubURL := fs.String("hub-url", "", "Hub base URL (e.g. https://alex.example.org)")
	allowUpdate := fs.Bool("allow-update", false, "let the owner replace this program with the Hub's from the page (kept from the last install if not given)")
	harnesses := fs.String("harnesses", "", "enabled harnesses (auto or comma-separated; kept from the last install if not given)")
	labels := fs.String("labels", "", "extra labels k=v (kept from the last install if not given)")
	now := fs.Bool("now", false, "also while the device is at work: its turns are cut off")
	if slices.ContainsFunc(args, func(a string) bool {
		return strings.HasPrefix(strings.TrimLeft(a, "-"), "pair-token") && strings.HasPrefix(a, "-")
	}) {
		return say.Errorf("配对令牌不要写在参数里，别的用户用 ps 看得到。写在命令前面：ALEX_PAIR_TOKEN=… alex node install …")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	code := strings.TrimSpace(os.Getenv("ALEX_PAIR_TOKEN"))
	_ = os.Unsetenv("ALEX_PAIR_TOKEN") // nothing that is started from here gets to see it
	login, err := signInAs(ctx, cfg, loginFlags{nodeID: folderOf(cfg.Home, *nodeID), name: *name, hubURL: *hubURL, pairToken: code, keep: true})
	if err != nil {
		return err
	}

	before := readKept(login.dir)
	next := before
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "allow-update":
			next.AllowUpdate = *allowUpdate
		case "harnesses":
			next.Harnesses = *harnesses
		case "labels":
			next.Labels = *labels
		}
	})
	kind, why := pickKeeper(ctx)
	next.Kind = kind
	spec, err := specOf(cfg, login.dir, login.name, next)
	if err != nil {
		return err
	}
	k := keeperOf(next.Kind, spec)
	same := before == next
	if k.file() != "" {
		on, err := os.ReadFile(k.file())
		same = same && string(on) == k.text()
		switch {
		case err == nil && !strings.Contains(string(on), `Written by "alex node install"`):
			return say.Errorf("%s 不是 alex node install 写的，没有动它。要换成这条命令来管，先停用并移走它，再运行一次", k.file())
		case err == nil && before.Kind == "": // ours all the same
			before.Kind = kind
		}
	}
	state, up := running(login.dir)
	same = same && state.Version == version.Version && state.Commit == version.Commit // or a newer one was put in its place
	if same && k.pid(ctx) != 0 && up && state.Connected {
		return tellInstalled(ctx, cfg, k, login, next, why, say.T("「%s」已经在后台运行，也连着总台，没有动它。", login.name))
	}

	// Whatever runs it now has to make room, wherever it was started.
	old := keeperOf(before.Kind, spec)
	var strangers []process
	for _, p := range runnersOf(login.dir) {
		if p.inHub() {
			return say.Errorf("「%s」由这里的总台自己带着，不用另外装成服务", login.name)
		}
		if old != nil && slices.Contains([]int{p.pid, p.parent}, old.pid(ctx)) {
			continue
		}
		if by := keptBy(ctx, p); by != "" {
			return say.Errorf("「%s」已经由 %s 管着在后台运行，没有动它。要换成这条命令来管，先停用那个服务，再运行一次", login.name, by)
		}
		strangers = append(strangers, p)
	}
	if err := idle(ctx, login, *now); err != nil {
		return err
	}
	for _, p := range strangers {
		if left := p.flagsLeft(next); left != "" {
			fmt.Fprintln(os.Stderr, say.T("原来在前台跑的那个带着 %s，这次没有带过来。要保留就把它们加在 alex node install 后面再运行一次。", left))
		}
		if err := p.end(); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, say.T("已停下原来在前台跑的进程 %d，用它的凭据接管，没有重新配对。", p.pid))
	}
	if old != nil && old.kind() != k.kind() {
		if err := removeKeeper(ctx, old); err != nil {
			return err
		}
	}
	if k.file() != "" {
		if err := os.MkdirAll(filepath.Dir(k.file()), 0o755); err != nil { // #nosec G301 -- shared with other services
			return err
		}
		if err := os.WriteFile(k.file(), []byte(k.text()), 0o600); err != nil {
			return err
		}
	}
	raw, _ := json.Marshal(next)
	if err := os.WriteFile(filepath.Join(login.dir, "service.json"), raw, 0o600); err != nil {
		return err
	}
	if err := k.start(ctx); err != nil {
		return say.Errorf("服务没有启动起来，设备现在没有在运行：%w", err)
	}
	if err := comesUp(ctx, login, k, state.Pid); err != nil {
		return err
	}
	return tellInstalled(ctx, cfg, k, login, next, why, say.T("「%s」已装成后台服务，并连上了总台 %s。", login.name, login.hubURL))
}

var installWait = 45 * time.Second // for the first connection

// comesUp waits for the new program to say that the Hub has let it in.
func comesUp(ctx context.Context, login nodeLogin, k keeper, before int) error {
	last := ""
	for end := time.Now().Add(installWait); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		now, ok := running(login.dir)
		if ok && now.Pid != before && now.Connected {
			return nil
		}
		if ok && now.Error != "" {
			last = now.Error
		}
	}
	return say.Errorf("服务装好了，但 %d 秒内没有连上总台 %s。它会一直重试。看日志：%s。最后的原因：%s", int(installWait.Seconds()), login.hubURL, k.logs(), orUnknown(last))
}

func orUnknown(s string) string {
	if s == "" {
		return say.T("程序没有说")
	}
	return s
}

func tellInstalled(ctx context.Context, cfg appConfig, k keeper, login nodeLogin, set kept, why, first string) error {
	reboot := k.reboot(ctx)
	if cfg.JSONOut {
		printJSON(map[string]any{"name": login.name, "service": k.kind(), "file": k.file(), "allow_update": set.AllowUpdate, "connected": true, "note": reboot})
		return nil
	}
	fmt.Println(first)
	if why != "" {
		fmt.Println(say.T("%s，所以用 Alex 自带的后台进程守着。", why))
	}
	fmt.Println(reboot)
	if set.AllowUpdate && !safeForUpdates(login.hubWS) {
		fmt.Println(say.T("允许远程升级：开了但不起作用，因为总台地址 %s 不是 HTTPS。换成 HTTPS 地址再运行一次就行。", login.hubURL))
	} else if set.AllowUpdate {
		fmt.Println(say.T("允许远程升级：开。你可以在网页上把这里的 alex 换成总台的那一版。关掉：alex node install --allow-update=false"))
	} else {
		fmt.Println(say.T("允许远程升级：关。要开就加上 --allow-update 再运行一次。"))
	}
	if left := notCarried(); len(left) > 0 && k.kind() != protocol.ServiceGuard {
		fmt.Println(say.T("这个终端里的 %s 可能带着密钥，没有写进服务文件。执行器要用的话，请登录执行器，或写进它自己的设置。", strings.Join(left, ", ")))
	}
	fmt.Println(say.T("看情况：alex node status　看日志：%s　卸载：alex node uninstall", k.logs()))
	return nil
}

// idle refuses to cut off what the device is at, unless he said so.
func idle(ctx context.Context, login nodeLogin, now bool) error {
	if now {
		return nil
	}
	for _, p := range runnersOf(login.dir) {
		since := p.started
		if now, ok := running(login.dir); ok && now.Pid == p.pid { // it may have restarted itself in the same process
			since = now.Started
		}
		n, err := node.Working(ctx, login.dir, since)
		if err != nil {
			return say.Errorf("看不出「%s」现在有没有在跑任务，没有动它：%w。确定要继续就加上 --now", login.name, err)
		}
		if n > 0 {
			return say.Errorf("「%s」有 %d 件在跑，没有动它。等它做完再运行，或者加上 --now 现在就打断（能接着做的，连上后自动接着做）", login.name, n)
		}
	}
	return nil
}

// safeForUpdates is what the device program itself asks for before it takes a new one.
func safeForUpdates(hubWS string) bool {
	u, err := url.Parse(hubWS)
	return err == nil && (u.Scheme == "wss" || net.ParseIP(u.Hostname()).IsLoopback())
}

func removeKeeper(ctx context.Context, k keeper) error {
	if k.file() != "" {
		if _, err := os.Stat(k.file()); os.IsNotExist(err) {
			return nil
		}
	}
	if err := k.stop(ctx); err != nil {
		return err
	}
	if k.file() == "" {
		return nil
	}
	if err := os.Remove(k.file()); err != nil && !os.IsNotExist(err) {
		return err
	}
	if k.kind() == protocol.ServiceSystemd {
		_, _ = tool(ctx, "systemctl", "--user", "daemon-reload")
	}
	return nil
}

// localDevice is the one a command is about, by what is on disk alone.
func localDevice(cfg appConfig, nodeID, name string) (nodeLogin, error) {
	folder := folderOf(cfg.Home, nodeID)
	if folder == "" {
		var fits []string
		devices, _ := os.ReadDir(filepath.Join(cfg.Home, "nodes"))
		for _, d := range devices {
			dir := filepath.Join(cfg.Home, "nodes", d.Name())
			if readLine(dir, "token") != "" && (readLine(dir, "hub_url") != "" || readKept(dir).Kind != "") &&
				(name == "" || name == d.Name() || name == readLine(dir, "node_name")) {
				fits = append(fits, d.Name())
			}
		}
		if len(fits) > 1 {
			return nodeLogin{}, say.Errorf("这里有几台设备的凭据：%s。加上 --node-id 指明是哪一台", strings.Join(fits, say.T("、")))
		}
		if len(fits) == 1 {
			folder = fits[0]
		}
	}
	dir := filepath.Join(cfg.Home, "nodes", folder)
	if folder == "" || readLine(dir, "token") == "" {
		return nodeLogin{}, say.Errorf("这里没有接入过设备。在网页「设备」页点「配对设备」，到这里运行给出的命令")
	}
	login := nodeLogin{dir: dir, name: readLine(dir, "node_name"), hubURL: readLine(dir, "hub_url")}
	if login.name == "" {
		login.name = folder
	}
	return login, nil
}

func uninstallNode(ctx context.Context, cfg appConfig, args []string) error {
	fs, nodeID, name := serviceFlags("node uninstall")
	now := fs.Bool("now", false, "also while the device is at work: its turns are cut off")
	if err := fs.Parse(args); err != nil {
		return err
	}
	login, err := localDevice(cfg, *nodeID, *name)
	if err != nil {
		return err
	}
	set := readKept(login.dir)
	spec, err := specOf(cfg, login.dir, login.name, set)
	if err != nil {
		return err
	}
	k := keeperOf(set.Kind, spec)
	if k == nil {
		fmt.Println(say.T("「%s」没有用 alex node install 装过后台服务，没有要卸的。", login.name))
		return nil
	}
	if k.pid(ctx) != 0 {
		if err := idle(ctx, login, *now); err != nil {
			return err
		}
	}
	if err := removeKeeper(ctx, k); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(login.dir, "service.json")); err != nil && !os.IsNotExist(err) {
		return err
	}
	fmt.Println(say.T("「%s」的后台服务已停下并卸掉。凭据和记录还在 %s，再运行 alex node install 就能装回来，不用重新配对。", login.name, login.dir))
	return nil
}

func nodeStatus(ctx context.Context, cfg appConfig, args []string) error {
	fs, nodeID, name := serviceFlags("node status")
	if err := fs.Parse(args); err != nil {
		return err
	}
	login, err := localDevice(cfg, *nodeID, *name)
	if err != nil {
		return err
	}
	set := readKept(login.dir)
	spec, err := specOf(cfg, login.dir, login.name, set)
	if err != nil {
		return err
	}
	k := keeperOf(set.Kind, spec)
	state, up := running(login.dir)
	if cfg.JSONOut {
		out := map[string]any{"name": login.name, "hub_url": login.hubURL, "installed": k != nil, "service": set.Kind, "allow_update": set.AllowUpdate, "running": up, "connected": state.Connected, "state": state}
		if k != nil {
			out["file"], out["logs"] = k.file(), k.logs()
		}
		printJSON(out)
	} else {
		switch {
		case up && state.Connected:
			fmt.Println(say.T("「%s」在运行（进程 %d），连着总台 %s，从 %s 起没有断过。", login.name, state.Pid, login.hubURL, state.Since.Local().Format("2006-01-02 15:04:05")))
		case up:
			fmt.Println(say.T("「%s」在运行（进程 %d），但没有连上总台 %s：%s", login.name, state.Pid, login.hubURL, orUnknown(state.Error)))
		case len(runnersOf(login.dir)) > 0:
			fmt.Println(say.T("「%s」在运行，但那是旧版程序，不报告有没有连上。", login.name))
		default:
			fmt.Println(say.T("「%s」没有在运行。启动：alex node install", login.name))
		}
		switch {
		case k != nil:
			if k.file() != "" {
				fmt.Println(say.T("后台服务：%s，%s", k.kind(), k.file()))
			} else {
				fmt.Println(say.T("后台服务：Alex 自带的守护进程，重启机器后不会自己起来。"))
			}
			fmt.Println(say.T("看日志：%s", k.logs()))
		case up && state.Service != protocol.ServiceNone:
			fmt.Println(say.T("由你自己配的 %s 服务管着，不是 alex node install 装的。", state.Service))
		default:
			fmt.Println(say.T("没有装成后台服务，关掉终端就停。装上：alex node install"))
		}
	}
	if !up || !state.Connected {
		return errSilentExit
	}
	return nil
}

// guardNode keeps a device program running where nothing else does. It is started by
// "alex node install" and not meant to be typed.
func guardNode(ctx context.Context, _ appConfig, args []string) error {
	fs := flag.NewFlagSet("node guard", flag.ContinueOnError)
	dir := fs.String("dir", "", "the folder of the device")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || fs.NArg() == 0 {
		return fmt.Errorf("started by: alex node install")
	}
	f, err := os.OpenFile(filepath.Join(*dir, guardLock), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { // #nosec G115 -- a small number
		return fmt.Errorf("another one guards this device: %w", err)
	}
	if err := errors.Join(f.Truncate(0), func() error { _, err := f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0); return err }()); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stop()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	pause := time.Second
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, exe, fs.Args()...) // #nosec G204 -- this program itself
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = 30 * time.Second
		began := time.Now()
		err := cmd.Run()
		if ctx.Err() != nil {
			break
		}
		if time.Since(began) > time.Minute {
			pause = time.Second
		}
		node.Log.Printf("ended (%v), starting it again in %s", err, pause)
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
		pause = min(2*pause, 30*time.Second)
	}
	return nil
}

// ---- the processes on this computer ----

type process struct {
	pid, parent int
	args        string // with a space at the end
	started     time.Time
}

func (p process) inHub() bool { return strings.Contains(p.args, " hub serve ") }

// runnersOf finds the programs that have the journal of a device open: also older ones, and
// whatever they were started with. Commands that only read it for a moment do not count.
func runnersOf(nodeDir string) (found []process) {
	journal, err := filepath.EvalSymlinks(filepath.Join(nodeDir, "journal.db"))
	if err != nil {
		return nil
	}
	var pids []int
	if open, _ := filepath.Glob("/proc/[0-9]*/fd/*"); len(open) > 0 {
		for _, fd := range open {
			if to, _ := os.Readlink(fd); to == journal {
				pid, _ := strconv.Atoi(strings.Split(fd, "/")[2])
				pids = append(pids, pid)
			}
		}
	} else {
		lsof, err := exec.LookPath("lsof")
		if err != nil {
			lsof = "/usr/sbin/lsof"
		}
		out, _ := exec.Command(lsof, "-nP", "-t", "--", journal).Output() // #nosec G204 -- it fails if nobody has it open
		for _, line := range strings.Fields(string(out)) {
			pid, _ := strconv.Atoi(line)
			pids = append(pids, pid)
		}
	}
	slices.Sort(pids)
	for _, pid := range slices.Compact(pids) {
		if p, ok := lookAt(pid); ok && pid != os.Getpid() && (p.inHub() || strings.Contains(p.args, " node up ")) {
			found = append(found, p)
		}
	}
	return found
}

func lookAt(pid int) (p process, ok bool) {
	p.pid = pid
	if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil {
		p.args = string(bytes.ReplaceAll(raw, []byte{0}, []byte(" ")))
		stat, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if i := bytes.LastIndexByte(stat, ')'); i > 0 {
			var state string
			_, _ = fmt.Sscan(string(stat[i+1:]), &state, &p.parent)
			p.started = startedAt(strings.Fields(string(stat[i+1:])))
		}
		return p, p.args != ""
	}
	out, err := exec.Command("ps", "-ww", "-o", "ppid=,etime=,args=", "-p", strconv.Itoa(pid)).Output() // #nosec G204 -- a number
	f := strings.Fields(string(out))
	if err != nil || len(f) < 3 {
		return p, false
	}
	p.parent, _ = strconv.Atoi(f[0])
	p.started = time.Now().Add(-elapsed(f[1]) - time.Second)
	p.args = strings.Join(f[2:], " ") + " "
	return p, true
}

// startedAt reads the time a process was started from its line in /proc, which counts
// hundredths of a second since the computer was.
func startedAt(stat []string) time.Time {
	kernel, _ := os.ReadFile("/proc/stat")
	_, boot, _ := strings.Cut(string(kernel), "\nbtime ")
	boot, _, _ = strings.Cut(boot, "\n")
	since, err := strconv.ParseInt(boot, 10, 64)
	if err != nil || len(stat) < 20 {
		return time.Time{}
	}
	ticks, _ := strconv.ParseInt(stat[19], 10, 64)
	return time.Unix(since+ticks/100, 0)
}

// elapsed reads [[days-]hours:]minutes:seconds.
func elapsed(s string) (d time.Duration) {
	days, rest, ok := strings.Cut(s, "-")
	if !ok {
		days, rest = "0", s
	}
	for _, part := range strings.Split(rest, ":") {
		n, _ := strconv.Atoi(part)
		d = d*60 + time.Duration(n)*time.Second
	}
	n, _ := strconv.Atoi(days)
	return d + time.Duration(n)*24*time.Hour
}

// flagsLeft names what a program in a terminal was started with and the service is not.
func (p process) flagsLeft(k kept) string {
	var left []string
	for flag, set := range map[string]bool{"allow-update": k.AllowUpdate, "harnesses": k.Harnesses != "", "labels": k.Labels != ""} {
		if !set && regexp.MustCompile(` --?`+flag+`[ =]`).MatchString(p.args) {
			left = append(left, "--"+flag)
		}
	}
	slices.Sort(left)
	return strings.Join(left, " ")
}

// end asks it to end cleanly, as Ctrl-C does, and waits until it has.
func (p process) end() error {
	if err := syscall.Kill(p.pid, syscall.SIGTERM); err != nil {
		return say.Errorf("停不下正在跑这台设备的进程 %d：%w", p.pid, err)
	}
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if now, ok := lookAt(p.pid); !ok || !strings.Contains(now.args, " node up ") {
			return nil
		}
	}
	return say.Errorf("进程 %d 没有在 30 秒内停下。停掉它，再运行一次", p.pid)
}

// keptBy names the service that keeps a program which somebody else has set up. Ending such
// a program is no use, and it is not ours to change.
func keptBy(ctx context.Context, p process) string {
	if serviceOS == "darwin" {
		out, _ := tool(ctx, "launchctl", "list")
		for line := range strings.Lines(out) {
			f := strings.Fields(line)
			if len(f) == 3 && p.under(f[0]) && !strings.HasPrefix(f[2], "application.") {
				return f[2]
			}
		}
		return ""
	}
	raw, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", p.pid))
	for line := range strings.Lines(string(raw)) {
		unit := filepath.Base(strings.TrimSpace(line))
		if !strings.HasSuffix(unit, ".service") {
			continue
		}
		for _, scope := range [][]string{{"--user"}, nil} {
			out, _ := tool(ctx, "systemctl", append(scope, "show", "-p", "MainPID", "--value", unit)...)
			if p.under(strings.TrimSpace(out)) {
				return unit
			}
		}
	}
	return ""
}

func (p process) under(pid string) bool {
	n, _ := strconv.Atoi(pid)
	return n > 1 && (n == p.pid || n == p.parent)
}
