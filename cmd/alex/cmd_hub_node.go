package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

func runHubCmd(ctx context.Context, cfg appConfig, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: alex hub <init|serve|backup|restore>")
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Println("usage: alex hub <init|serve|backup|restore>")
		return nil
	case "init":
		fs := flag.NewFlagSet("hub init", flag.ContinueOnError)
		keyPath := fs.String("recovery-key", cfg.recoveryKeyPath(), "path to export AES-256 recovery key")
		newKey := fs.Bool("new-key", false, "make another key although the secrets saved with the old one can then no longer be opened")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		st, err := store.Open(ctx, cfg.dbPath())
		if err != nil {
			return err
		}
		defer func() { _ = st.Close() }()

		if _, err := os.Stat(*keyPath); err != nil {
			if n, err := unopened(ctx, st, *keyPath); err != nil || n > 0 && !*newKey {
				return errors.Join(err, say.Errorf("有 %d 项加密保存的密钥要用原来的 recovery.key 才能打开，把它放到 %s。确定丢了就加 --new-key 另生成一把，再到网页重新填写这些密钥", n, *keyPath))
			}
			_, encoded, err := store.GenerateRecoveryKey()
			if err != nil {
				return err
			}
			if err := store.WriteRecoveryKeyFile(*keyPath, encoded); err != nil {
				return err
			}
		}
		key, err := store.LoadRecoveryKeyFile(*keyPath)
		if err != nil {
			return err
		}
		vault, err := store.NewVault(st, key)
		if err != nil {
			return err
		}
		h := hub.New(st, vault, hub.Config{})
		ag, per, err := h.EnsureDefaults(ctx)
		if err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(map[string]any{"db_path": cfg.dbPath(), "recovery_key": *keyPath, "agent": ag.Name, "persona": per.Name})
			return nil
		}
		fmt.Printf("Hub initialized.\n  DB: %s\n  Recovery key (0600): %s\n  Default agent/persona: %s / %s\n",
			cfg.dbPath(), *keyPath, ag.Name, per.Name)
		return nil

	case "serve":
		fs := flag.NewFlagSet("hub serve", flag.ContinueOnError)
		addrs := &addrListFlag{addrs: []string{"127.0.0.1:9740"}}
		fs.Var(addrs, "addr", "listen address (loopback recommended); repeat the flag or separate with commas to listen on several addresses")
		keyPath := fs.String("recovery-key", cfg.recoveryKeyPath(), "recovery key path")
		origin := fs.String("owner-origin", "", "require an existing owner's login outside loopback at this HTTPS origin")
		proxy := fs.String("trusted-proxy", "", "exact /32 or /128 HTTPS reverse proxy peers, comma-separated")
		trial := fs.String("continue-trial", "", "opt into bounded continuation using this local System One endpoint")
		model := fs.String("continue-model", "", "exact local classifier model for --continue-trial")
		localNode := fs.Bool("local-node", true, "auto-start a local compute node attached to this hub")
		localNodeName := fs.String("local-node-name", "local", "name of the auto-started local node")
		localHarnesses := fs.String("local-harnesses", "auto", "harnesses for auto-started local node (auto or comma-separated)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := hub.ValidateContinuation(*trial, *model); err != nil {
			return err
		}
		lock, err := lockHubHome(cfg.Home)
		if err != nil {
			return err
		}
		defer func() { _ = lock.Close() }()
		st, err := store.Open(ctx, cfg.dbPath())
		if err != nil {
			return err
		}
		defer func() { _ = st.Close() }()
		var vault *store.Vault
		if key, err := store.LoadRecoveryKeyFile(*keyPath); err == nil {
			vault, _ = store.NewVault(st, key)
		}
		if n, _ := unopened(ctx, st, *keyPath); n > 0 {
			fmt.Fprintf(os.Stderr, "alex hub warning: %d saved secrets cannot be opened with %s (put the original recovery.key there)\n", n, *keyPath)
		}
		lns, err := listenAll(addrs.addrs)
		if err != nil {
			return err
		}
		boundAddrs := make([]string, 0, len(lns))
		for _, ln := range lns {
			boundAddrs = append(boundAddrs, ln.Addr().String())
		}
		wsURL := localHubWSURL(pickLocalHubAddr(boundAddrs))
		if _, err := lock.WriteAt([]byte(wsToHTTPBase(wsURL)+"\n"), 0); err != nil {
			closeListeners(lns)
			return err
		}
		var private *hub.PrivateWeb
		if *origin != "" {
			access, e := store.OpenWebAccess(ctx, cfg.Home)
			if e != nil {
				closeListeners(lns)
				return e
			}
			defer func() { _ = access.Close() }()
			private, e = hub.NewPrivateWeb(access, *origin, *proxy)
			if e != nil {
				closeListeners(lns)
				return e
			}
		} else if *proxy != "" {
			closeListeners(lns)
			return fmt.Errorf("trusted-proxy requires owner-origin")
		} else if _, e := os.Lstat(filepath.Join(cfg.Home, "owner-access.db")); !os.IsNotExist(e) {
			for _, ln := range lns {
				if a, ok := ln.Addr().(*net.TCPAddr); !ok || !a.IP.IsLoopback() {
					closeListeners(lns)
					return fmt.Errorf("a private Hub must set --owner-origin before listening beyond loopback")
				}
			}
		}
		h := hub.New(st, vault, hub.Config{
			ContinueTrial: *trial, ContinueModel: *model,
			PrivateWeb:  private,
			ListenAddr:  boundAddrs[0],
			ListenAddrs: boundAddrs,
			HomeDir:     cfg.Home,
		})
		h.Speak(ctx)
		if _, _, err := h.EnsureDefaults(ctx); err != nil {
			closeListeners(lns)
			return err
		}
		srv := &http.Server{
			Addr:              boundAddrs[0],
			Handler:           h.Handler(),
			ReadHeaderTimeout: 10 * time.Second,
		}
		srv.RegisterOnShutdown(h.Bus().Close)
		sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		if _, err := h.RecoverMissionMailboxes(sigCtx); err != nil {
			closeListeners(lns)
			return fmt.Errorf("recover mission mailboxes: %w", err)
		}
		h.StartBackground(sigCtx)
		// A node may still be executing or replaying receipts. Reconcile at registration.
		_, _ = h.Store().FinalizeOrphanedToolRuns(sigCtx, time.Now().UTC())
		if started, mode, err := h.AutoStartFeishu(sigCtx); err != nil {
			fmt.Fprintf(os.Stderr, "alex feishu connector auto-start warning (mode=%s): %v\n", mode, err)
		} else if started {
			fmt.Fprintf(os.Stderr, "alex feishu connector auto-started (mode=%s)\n", mode)
		}

		// One server, one goroutine per listener. The first listener that fails
		// takes the whole Hub down so it never keeps running half reachable.
		srvErr := make(chan error, len(lns))
		for _, ln := range lns {
			go func(ln net.Listener) {
				if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
					srvErr <- fmt.Errorf("serve %s: %w", ln.Addr().String(), err)
				}
			}(ln)
		}

		var localDaemon *node.Daemon
		if *localNode {
			hsNames := detectLocalHarnesses(*localHarnesses)
			exe, _ := os.Executable()
			adapters, nhs := buildAdaptersAndHarnesses(sigCtx, hsNames, exe)
			if len(adapters) == 0 {
				fmt.Fprintf(os.Stderr, "alex local node skipped: no supported harnesses detected (install codex/claude or pass --local-harnesses)\n")
			} else {
				nodeDir := filepath.Join(cfg.Home, "nodes", *localNodeName)
				tok, labels, tokErr := ensureLocalNodeToken(sigCtx, st, *localNodeName, nodeDir)
				if tokErr != nil {
					fmt.Fprintf(os.Stderr, "alex local node warning: %v\n", tokErr)
				} else {
					d, dErr := node.NewDaemon(sigCtx, node.DaemonConfig{
						NodeName:    *localNodeName,
						NodeDir:     nodeDir,
						HubWSURL:    wsURL,
						BearerToken: tok,
						Labels:      labels,
						Harnesses:   nhs,
						Adapters:    adapters,
						InHub:       true,
						RefreshAdapters: func(rctx context.Context) (map[domain.HarnessKind]protocol.HarnessAdapter, []domain.NodeHarness) {
							return buildAdaptersAndHarnesses(rctx, detectLocalHarnesses(*localHarnesses), exe)
						},
					})
					if dErr != nil {
						fmt.Fprintf(os.Stderr, "alex local node warning: %v\n", dErr)
					} else {
						localDaemon = d
						go func() {
							_ = d.Run(sigCtx)
						}()
						fmt.Fprintf(os.Stderr, "alex local node %q auto-started (harnesses=%s)\n", *localNodeName, strings.Join(hsNames, ","))
					}
				}
			}
		}

		for _, a := range boundAddrs {
			fmt.Fprintf(os.Stderr, "alex hub listening on http://%s (home=%s)\n", a, cfg.Home)
		}
		var serveErr error
		select {
		case err := <-srvErr:
			serveErr = err
		case <-sigCtx.Done():
		}
		stop()
		shCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		h.StopFeishu(shCtx)
		if localDaemon != nil {
			_ = localDaemon.Close(shCtx)
		}
		_ = srv.Shutdown(shCtx)
		return serveErr

	case "backup":
		fs := flag.NewFlagSet("hub backup", flag.ContinueOnError)
		out := fs.String("out", "", "portable Hub backup path (ZIP, excludes recovery.key)")
		dbOnly := fs.Bool("db-only", false, "legacy SQLite-only backup without profile, knowledge or files")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *out == "" {
			return fmt.Errorf("--out required")
		}
		st, err := store.OpenReadOnly(ctx, cfg.dbPath())
		if err != nil {
			return err
		}
		defer func() { _ = st.Close() }()
		if err := checkBackupDestination(cfg, *out); err != nil {
			return err
		}
		if *dbOnly {
			if err := st.Backup(ctx, *out); err != nil {
				return err
			}
			if cfg.JSONOut {
				printJSON(map[string]string{"backup": *out, "format": "sqlite"})
			} else {
				fmt.Printf("SQLite-only snapshot written: %s\n", *out)
			}
			return nil
		}
		if err := backupHub(ctx, cfg, st, *out); err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(map[string]string{"backup": *out})
			return nil
		}
		fmt.Printf("Private Hub bundle written: %s (SQLite, identity, Feishu bots, knowledge Markdown, assets; keep recovery.key and login data separately)\n", *out)
		return nil

	case "restore":
		fs := flag.NewFlagSet("hub restore", flag.ContinueOnError)
		from := fs.String("from", "", "backup file path")
		hubURL := fs.String("hub-url", "", "address at which other devices will reach this Hub (default: this computer, port 9740)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *from == "" {
			return fmt.Errorf("--from required")
		}
		lock, err := lockHubHome(cfg.Home)
		if err != nil {
			return err
		}
		defer func() { _ = lock.Close() }()
		rollback, err := restoreHub(ctx, cfg, *from)
		if err != nil {
			return err
		}
		steps := leftToDo(ctx, cfg, *hubURL)
		if cfg.JSONOut {
			printJSON(map[string]any{"restored_db": cfg.dbPath(), "restore_flag": "1", "rollback_dir": rollback, "left_to_do": steps})
			return nil
		}
		if rollback != "" {
			fmt.Printf("Previous data preserved: %s\n", rollback)
		}
		fmt.Println(say.T("已恢复到 %s。当时还在跑的事和没发出去的消息都标成待核对，不会自动重做。", cfg.dbPath()))
		if len(steps) > 0 {
			fmt.Println(say.T("还要你动手的："))
			for i, step := range steps {
				fmt.Printf("  %d. %s\n", i+1, step)
			}
		}
		return nil

	default:
		return fmt.Errorf("unknown hub subcommand %q", args[0])
	}
}

func runNodeCmd(ctx context.Context, cfg appConfig, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: alex node <pair|up|ls|rm|resume>")
	}
	switch args[0] {
	case "pair":
		fs := flag.NewFlagSet("node pair", flag.ContinueOnError)
		name := fs.String("name", "", "node name (e.g. host-a)")
		labels := fs.String("labels", "", "comma-separated labels key=val")
		tok := fs.String("token", "", "optional explicit token")
		replace := fs.Bool("replace", false, "give a device that is known already new credentials")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *name == "" {
			return fmt.Errorf("--name required")
		}
		token := *tok
		if token == "" {
			b := make([]byte, 24)
			_, _ = rand.Read(b)
			token = "alex_node_" + hex.EncodeToString(b)
		}
		st, err := store.Open(ctx, cfg.dbPath())
		if err != nil {
			return err
		}
		defer func() { _ = st.Close() }()
		known, _ := st.GetNodeByName(ctx, *name)
		if _, err := st.PairingPlace(ctx, *name, "", *replace, func(domain.NodeID) bool {
			return known.Status == domain.NodeOnline && hubRuns(cfg.Home)
		}); err != nil {
			return err
		}
		lblMap := parseKVLabels(*labels)
		n := domain.Node{
			ID:            domain.NodeID(domain.NewID("nod")),
			Name:          *name,
			Labels:        lblMap,
			AuthTokenHash: store.HashToken(token),
			Status:        domain.NodeOffline,
		}
		if err := st.UpsertNode(ctx, n); err != nil {
			return err
		}
		saved, _ := st.GetNodeByName(ctx, *name)
		nodeDir := filepath.Join(cfg.Home, "nodes", *name)
		tokPath := filepath.Join(nodeDir, "token")
		if err := keepLogin(nodeDir, map[string]string{"token": token, "node_id": string(saved.ID)}); err != nil {
			return err
		}
		_ = st.UpdateNodeAuthTokenHash(ctx, saved.ID, n.AuthTokenHash)
		if cfg.JSONOut {
			printJSON(map[string]any{"node": saved, "token_file": tokPath})
			return nil
		}
		fmt.Printf("Paired node %q (id=%s)\n  Token saved (0600): %s\n  Start with: alex node up --name %s\n",
			saved.Name, saved.ID, tokPath, saved.Name)
		return nil

	case "ls":
		var resp struct {
			Nodes []domain.Node `json:"nodes"`
		}
		if err := httpDoJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/nodes", nil, &resp); err != nil {
			// Fallback to direct DB read if hub isn't serving.
			st, sErr := store.OpenReadOnly(ctx, cfg.dbPath())
			if sErr != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			resp.Nodes, err = st.ListNodes(ctx)
			if err != nil {
				return err
			}
		}
		if cfg.JSONOut {
			printJSON(resp)
			return nil
		}
		if len(resp.Nodes) == 0 {
			fmt.Println("No nodes paired yet. Run: alex node pair --name host-a")
			return nil
		}
		for _, n := range resp.Nodes {
			var hs []string
			for _, h := range n.Harnesses {
				hs = append(hs, string(h.Harness))
			}
			fmt.Printf("%-14s %-8s id=%s harnesses=[%s] labels=%v\n",
				n.Name, n.Status, n.ID, strings.Join(hs, ","), n.Labels)
		}
		return nil

	case "resume":
		fs := flag.NewFlagSet("node resume", flag.ContinueOnError)
		now := fs.Bool("now", false, "go on although no end of the last turn is on record")
		ids, err := parseAnywhere(fs, args[1:])
		if err != nil {
			return err
		}
		if len(ids) != 1 {
			return fmt.Errorf("usage: alex node resume [--now] <session_id>")
		}
		t, err := node.FindTakeover(ctx, cfg.Home, domain.SessionID(ids[0]))
		if err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(t)
			return nil
		}
		if t.Running && !*now {
			return say.Errorf("这段对话的上一轮还没结束。先在网页上点「终端接管」停下它，或等它说完，再运行这条命令。确定它已经停了，就加上 --now")
		}
		name := harnessBinaryName(t.Harness)
		program := findBinaryCommon(name)
		if program == "" {
			return say.Errorf("这台设备上没有找到 %s", name)
		}
		for key, value := range t.Env {
			if err := os.Setenv(key, value); err != nil {
				return err
			}
		}
		if err := os.Chdir(t.Dir); err != nil {
			return err
		}
		if err := tellTakenOver(ctx, cfg.Home, t.Device, ids[0]); err == nil {
			fmt.Fprintln(os.Stderr, say.T("网页、飞书和定时任务不会再往这段对话里写。要回去说，先退出这里，再到网页上点「交还给 Alex」。"))
		} else if err = say.Errorf("没能告诉 Hub 这段对话改在终端里进行，网页、飞书和定时任务可能还会往里写：%v", err); *now {
			fmt.Fprintln(os.Stderr, err)
		} else {
			return say.Errorf("%w。等 Hub 能连上再运行这条命令。一定要现在接着用，就加上 --now", err)
		}
		fmt.Fprintln(os.Stderr, say.T("在 %s 里接着用 %s。终端里不受 Alex 的目录授权限制，做的事也不会出现在网页上。", t.Dir, name))
		return syscall.Exec(program, append([]string{name}, t.Args...), os.Environ())

	case "up":
		fs := flag.NewFlagSet("node up", flag.ContinueOnError)
		allowUpdate := fs.Bool("allow-update", false, "let the owner update this standalone node over WSS (stored pairing only); running turns are cut off only if the owner confirms it")
		nodeIDFlag := fs.String("node-id", "", "stable node ID (defaults to --name)")
		nameFlag := fs.String("name", "", "human-readable node name")
		hubURLFlag := fs.String("hub-url", "", "Hub base URL (e.g. http://100.64.0.10:9740)")
		hubWSFlag := fs.String("hub", "", "Hub WSS endpoint (legacy, overrides --hub-url)")
		pairTokFlag := fs.String("pair-token", "", "one-time pairing token (alex_pair_...); prefer ALEX_PAIR_TOKEN env var to keep it out of ps")
		harnesses := fs.String("harnesses", "auto", "enabled harnesses (auto or comma-separated: fake,cc,codex,agy,pi)")
		labelsFlag := fs.String("labels", "", "extra labels k=v")
		tokFlag := fs.String("token", "", "bearer token (or read from node token file)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		hn, _ := os.Hostname()
		nodeID := strings.TrimSpace(*nodeIDFlag)
		nodeName := strings.TrimSpace(*nameFlag)
		tok := strings.TrimSpace(*tokFlag)
		pairTok := cmp.Or(strings.TrimSpace(*pairTokFlag), strings.TrimSpace(os.Getenv("ALEX_PAIR_TOKEN")))
		if *allowUpdate && (tok != "" || pairTok != "") {
			return fmt.Errorf("--allow-update requires stored credentials; start again without --token or --pair-token")
		}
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
				return say.Errorf("这里有几台设备的凭据：%s。加上 --node-id 指明启动哪一台", strings.Join(fits, say.T("、")))
			}
		}
		nodeID = cmp.Or(nodeID, nodeName, hn)
		if nodeID == "" {
			return fmt.Errorf("--node-id or --name required")
		}
		nodeDir := filepath.Join(cfg.Home, "nodes", nodeID)
		var otherIDs []string
		if tok == "" && pairTok == "" {
			nodeID, otherIDs = knownToHub(nodeDir)
		}
		nodeName = cmp.Or(nodeName, nodeID)

		hubWS := strings.TrimSpace(*hubWSFlag)
		asked := cmp.Or(strings.TrimRight(strings.TrimSpace(*hubURLFlag), "/"), wsToHTTPBase(hubWS))
		hubBaseURL := cmp.Or(asked, strings.TrimRight(readLine(nodeDir, "hub_url"), "/"), strings.TrimRight(cfg.HubURL, "/"))
		if hubWS == "" {
			hubWS = httpToWSBase(hubBaseURL) + "/ws/node"
		}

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
				return fmt.Errorf("pair exchange failed: %w", err)
			}
			tok = exch.NodeToken
			nodeID, nodeName = cmp.Or(exch.NodeID, nodeID), cmp.Or(exch.NodeName, nodeName)
			files["hub_url"], files["node_name"], files["node_id"] = hubBaseURL, nodeName, nodeID
			node.Log.Printf("%q paired (id=%s)", nodeName, nodeID)
		default:
			if strings.TrimSpace(*nameFlag) == "" {
				nodeName = cmp.Or(readLine(nodeDir, "node_name"), nodeName)
			}
			if tok = readLine(nodeDir, "token"); tok == "" {
				var err error
				if tok, err = replaceLostToken(ctx, cfg, hubBaseURL, nodeName, nodeDir); tok == "" {
					if _, known := os.Stat(nodeDir); known == nil && err == nil && !answers(ctx, hubBaseURL) {
						return say.Errorf("这里没有「%s」的凭据，要向 Hub 补，但 %s 没有回应。先启动 Hub，再运行这条命令", nodeName, hubBaseURL)
					}
					return errors.Join(say.Errorf("这里没有「%s」的凭据，启动不了。在网页「设备」页点「配对设备」填同一个名字，再到这里运行给出的命令", nodeName), err)
				}
				nodeID, otherIDs = knownToHub(nodeDir)
			}
		}
		files["token"] = tok
		if err := keepLogin(nodeDir, files); err != nil {
			return err
		}

		exe, _ := os.Executable()
		hsNames := detectLocalHarnesses(*harnesses)
		adapters, nhs := buildAdaptersAndHarnesses(ctx, hsNames, exe)
		if len(adapters) == 0 {
			node.Log.Print("found no supported CLI (codex/claude/agy) and connects without one. Install a CLI and click '刷新目录' later.")
		}

		labels := map[string]string{
			"os":   runtime.GOOS,
			"arch": runtime.GOARCH,
		}
		if hn != "" {
			labels["host"] = hn
		}
		for k, v := range parseKVLabels(*labelsFlag) {
			labels[k] = v
		}

		sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()

		d, err := node.NewDaemon(sigCtx, node.DaemonConfig{
			AllowUpdate: *allowUpdate,
			NodeID:      nodeID,
			OtherIDs:    otherIDs,
			NodeName:    nodeName,
			NodeDir:     nodeDir,
			HubWSURL:    hubWS,
			BearerToken: tok,
			Labels:      labels,
			Harnesses:   nhs,
			Adapters:    adapters,
			RefreshAdapters: func(rctx context.Context) (map[domain.HarnessKind]protocol.HarnessAdapter, []domain.NodeHarness) {
				return buildAdaptersAndHarnesses(rctx, detectLocalHarnesses(*harnesses), exe)
			},
			SignedIn: func(id string) {
				if err := keepLogin(nodeDir, map[string]string{"node_id": id}); err != nil {
					node.Log.Printf("%q cannot keep its ID: %v", nodeName, err)
				}
			},
		})
		if err != nil {
			return err
		}
		closeNode := sync.OnceFunc(func() { _ = d.Close(context.WithoutCancel(ctx)) })
		defer closeNode()
		node.Log.Printf("%q starting (id=%s uds=per-session hub=%s harnesses=%s)", nodeName, nodeID, hubWS, strings.Join(hsNames, ","))
		err = d.Run(sigCtx)
		if errors.Is(err, node.ErrProgramUpdated) {
			stop()
			closeNode()
			return node.RestartUpdated(exe)
		}
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err

	case "rm":
		fs := flag.NewFlagSet("node rm", flag.ContinueOnError)
		force := fs.Bool("force", false, "disconnect and remove even if node is online")
		pos, err := parseAnywhere(fs, args[1:])
		if err != nil {
			return err
		}
		if len(pos) == 0 || strings.TrimSpace(pos[0]) == "" {
			return fmt.Errorf("usage: alex node rm <name-or-id> [--force]")
		}
		ref := strings.TrimSpace(pos[0])
		u := fmt.Sprintf("%s/api/v1/nodes/%s", strings.TrimRight(cfg.HubURL, "/"), ref)
		if *force {
			u += "?force=true"
		}
		var out map[string]any
		if err := requestJSON(ctx, http.MethodDelete, u, nil, &out, true); err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(out)
			return nil
		}
		fmt.Printf("Removed node %q\n", ref)
		return nil

	default:
		return fmt.Errorf("unknown node subcommand %q", args[0])
	}
}

// parseAnywhere reads the flags before and after the other arguments, which it returns.
func parseAnywhere(fs *flag.FlagSet, args []string) (rest []string, err error) {
	for {
		if err := fs.Parse(args); err != nil || fs.NArg() == 0 {
			return rest, err
		}
		rest, args = append(rest, fs.Arg(0)), fs.Args()[1:]
	}
}

// tellTakenOver has the Hub stop writing to a session that goes on in a terminal.
// A device that runs on its own knows the address, the one inside the Hub does not.
func tellTakenOver(ctx context.Context, home, nodeDir, sid string) error {
	base := cmp.Or(readLine(nodeDir, "hub_url"), hubAt(home))
	if base == "" {
		return say.Errorf("Hub 没有在运行")
	}
	_, err := postJSON(ctx, strings.TrimRight(base, "/")+"/api/v1/sessions/"+url.PathEscape(sid)+"/detach", readLine(nodeDir, "token"), map[string]string{"reason": "alex node resume"})
	return err
}

type pairExchangeResp struct {
	NodeID    string `json:"node_id"`
	NodeName  string `json:"node_name"`
	NodeToken string `json:"node_token"`
	HubID     string `json:"hub_id"`
}

func httpToWSBase(rawURL string) string {
	u := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if after, ok := strings.CutPrefix(u, "https://"); ok {
		return "wss://" + after
	}
	if after, ok := strings.CutPrefix(u, "http://"); ok {
		return "ws://" + after
	}
	return u
}

// wsToHTTPBase is the address of the Hub behind its endpoint for devices, or empty.
func wsToHTTPBase(endpoint string) string {
	base, ok := strings.CutSuffix(strings.TrimRight(endpoint, "/"), "/ws/node")
	if after, secure := strings.CutPrefix(base, "wss://"); ok && secure {
		return "https://" + after
	}
	if after, plain := strings.CutPrefix(base, "ws://"); ok && plain {
		return "http://" + after
	}
	return ""
}

// postJSON sends what a device has to say to the Hub. The token is its own, if any.
func postJSON(ctx context.Context, to, token string, body any) ([]byte, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ = io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

func exchangePairingTokenHTTP(ctx context.Context, hubBaseURL, pairToken, nodeID, nodeName string) (pairExchangeResp, error) {
	raw, err := postJSON(ctx, strings.TrimRight(hubBaseURL, "/")+"/api/v1/nodes/pair/exchange", "", map[string]string{
		"pairing_token": pairToken,
		"node_id":       nodeID,
		"node_name":     nodeName,
	})
	if err != nil {
		return pairExchangeResp{}, err
	}
	var out pairExchangeResp
	if err := json.Unmarshal(raw, &out); err != nil {
		return pairExchangeResp{}, err
	}
	if out.NodeToken == "" {
		return pairExchangeResp{}, fmt.Errorf("hub returned empty node_token")
	}
	return out, nil
}

func findBinaryCommon(binName string) string {
	if p, err := exec.LookPath(binName); err == nil && p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	var candidates []string
	if home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", binName))
	}
	candidates = append(candidates,
		filepath.Join("/opt/homebrew/bin", binName),
		filepath.Join("/usr/local/bin", binName),
	)
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return c
		}
	}
	return ""
}

func harnessBinaryName(hk domain.HarnessKind) string {
	switch hk {
	case domain.HarnessCC:
		return "claude"
	case domain.HarnessCodex:
		return "codex"
	case domain.HarnessAgy:
		return "agy"
	case adapter.HarnessPi:
		return "pi"
	default:
		return ""
	}
}

func detectLocalHarnesses(spec string) []string {
	s := strings.TrimSpace(spec)
	if s == "" || s == "auto" {
		var found []string
		if findBinaryCommon("codex") != "" {
			found = append(found, string(domain.HarnessCodex))
		}
		if findBinaryCommon("claude") != "" {
			found = append(found, string(domain.HarnessCC))
		}
		if findBinaryCommon("agy") != "" {
			found = append(found, string(domain.HarnessAgy))
		}
		return found
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func buildAdaptersAndHarnesses(ctx context.Context, names []string, exe string) (map[domain.HarnessKind]protocol.HarnessAdapter, []domain.NodeHarness) {
	return buildAdaptersAndHarnessesWithResolver(ctx, names, exe, findBinaryCommon, adapter.ProbeHarnessCatalog)
}

type catalogProbeFn func(ctx context.Context, kind domain.HarnessKind, binPath string) domain.HarnessCatalog

func classifyHarnessStatus(cat domain.HarnessCatalog) (status string, health *domain.HarnessHealth) {
	now := time.Now().UTC()
	if cat.Source == "agy_needs_auth" {
		return "needs_auth", &domain.HarnessHealth{
			State:     domain.HealthNeedsAuth,
			Note:      "sign in required (run agy interactively to authenticate)",
			UpdatedAt: now,
		}
	}
	if cat.Source == adapter.Stuck {
		return adapter.Stuck, &domain.HarnessHealth{State: domain.HealthUnavailable, UpdatedAt: now}
	}
	if strings.HasSuffix(cat.Source, "_fallback") && len(cat.Models) == 0 {
		return "degraded", &domain.HarnessHealth{
			State:     domain.HealthDegraded,
			Note:      fmt.Sprintf("catalog probe fell back (%s) with 0 models", cat.Source),
			UpdatedAt: now,
		}
	}
	return "ready", &domain.HarnessHealth{
		State:     domain.HealthHealthy,
		UpdatedAt: now,
	}
}

func buildAdaptersAndHarnessesWithResolver(
	ctx context.Context,
	names []string,
	exe string,
	resolve func(string) string,
	probe catalogProbeFn,
) (map[domain.HarnessKind]protocol.HarnessAdapter, []domain.NodeHarness) {
	adapters := make(map[domain.HarnessKind]protocol.HarnessAdapter)
	var nhs []domain.NodeHarness
	paths, catalogs := make([]string, len(names)), make([]domain.HarnessCatalog, len(names))
	var probes sync.WaitGroup
	for i, name := range names {
		hk := domain.HarnessKind(name)
		if binName := harnessBinaryName(hk); binName != "" && resolve != nil {
			paths[i] = resolve(binName)
		}
		probes.Go(func() { catalogs[i] = probe(ctx, hk, paths[i]) })
	}
	probes.Wait()
	for i, name := range names {
		hk, binPath, cat := domain.HarnessKind(name), paths[i], catalogs[i]
		caps := adapter.CatalogToCapabilities(cat)
		st, health := classifyHarnessStatus(cat)
		switch hk {
		case domain.HarnessFake:
			adapters[hk] = adapter.NewFakeAdapter(exe)
			nhs = append(nhs, domain.NodeHarness{
				Harness: hk, Version: "0.1-fake", Status: "ready", Capabilities: caps,
				Health: &domain.HarnessHealth{State: domain.HealthHealthy, UpdatedAt: time.Now().UTC()},
			})
		case domain.HarnessCC:
			adapters[hk] = adapter.NewClaudeAdapter(binPath, exe)
			nhs = append(nhs, domain.NodeHarness{Harness: hk, Version: "claude-cli", Status: st, Capabilities: caps, Health: health})
		case domain.HarnessCodex:
			adapters[hk] = adapter.NewCodexAdapter(binPath, exe)
			nhs = append(nhs, domain.NodeHarness{Harness: hk, Version: "codex-app-server", Status: st, Capabilities: caps, Health: health})
		case adapter.HarnessPi:
			// Pi is opt-in. A catalog alone is not proof that the executable exists.
			if binPath == "" {
				continue
			}
			adapters[hk] = adapter.NewPiAdapter(binPath, exe, adapter.PiProviderConfig{}, nil)
			nhs = append(nhs, domain.NodeHarness{Harness: hk, Version: "pi-json", Status: st, Capabilities: caps, Health: health})
		case domain.HarnessAgy:
			adapters[hk] = adapter.NewAgyAdapter(binPath, exe)
			nhs = append(nhs, domain.NodeHarness{Harness: hk, Version: "agy-cli", Status: st, Capabilities: caps, Health: health})
		}
	}
	return adapters, nhs
}

func runWorktreeCmd(ctx context.Context, cfg appConfig, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: alex worktree <ls|diff|merge|clean> [args]")
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Println("usage: alex worktree <ls|diff|merge|clean> [args]")
		return nil
	case "ls":
		fs := flag.NewFlagSet("worktree ls", flag.ContinueOnError)
		nodeFilter := fs.String("node", "", "filter to a single node name")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		records, err := collectWorktrees(ctx, cfg.Home, *nodeFilter)
		if err != nil {
			return err
		}
		for i := range records {
			records[i].Look(ctx)
		}
		if cfg.JSONOut {
			if records == nil {
				records = []node.WorktreeRecord{}
			}
			printJSON(map[string]any{"worktrees": records})
			return nil
		}
		if len(records) == 0 {
			fmt.Println("No active worktrees.")
			return nil
		}
		for _, r := range records {
			state := "missing"
			if r.Exists {
				if r.Dirty {
					state = "dirty"
				} else {
					state = "clean"
				}
			}
			fmt.Printf("%-12s %-18s %-8s ahead=%d repo=%s path=%s\n",
				r.Node, r.SessionID, state, r.AheadCommits, r.RepoRoot, r.WorktreePath)
		}
		return nil

	case "diff":
		fs := flag.NewFlagSet("worktree diff", flag.ContinueOnError)
		nodeFilter := fs.String("node", "", "filter to a single node name")
		rest, pos := splitFlagsAndPositional(args[1:])
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if len(pos) == 0 {
			return fmt.Errorf("usage: alex worktree diff <session-id-or-path> [--node name]")
		}
		rec, err := findWorktreeRecord(ctx, cfg.Home, *nodeFilter, pos[0])
		if err != nil {
			return err
		}
		diff, err := node.DiffWorktree(ctx, rec)
		if err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(diff)
			return nil
		}
		if diff.Diff != "" {
			fmt.Print(diff.Diff)
		}
		if !diff.Dirty {
			fmt.Printf("Everything in worktree %s is in %s already.\n", rec.SessionID, rec.RepoRoot)
			return nil
		}
		if diff.AheadCommits > 0 {
			fmt.Printf("(with %d commit(s), whose content comes back, but not they themselves)\n", diff.AheadCommits)
		}
		for _, name := range diff.Clash {
			fmt.Printf("stays there: %s: %s\n", name, diff.Why[name])
		}
		if len(diff.Less) > 0 {
			fmt.Printf("removes from %s: %s\n", rec.RepoRoot, strings.Join(diff.Less, ", "))
		}
		goes := len(diff.Clash) == 0 && len(diff.Ignored) > 0
		if goes {
			fmt.Printf("goes with the worktree, ignored by Git: %s\n", strings.Join(diff.Ignored, ", "))
		}
		if len(diff.Less) > 0 || goes {
			fmt.Printf("To agree to that: alex worktree merge %s --agree %s\n", rec.SessionID, diff.Key)
		}
		return nil

	case "merge":
		fs := flag.NewFlagSet("worktree merge", flag.ContinueOnError)
		nodeFilter := fs.String("node", "", "filter to a single node name")
		keep := fs.Bool("keep", false, "keep worktree after merging")
		discard := fs.Bool("discard-ignored", false, "remove the files git ignores along with the worktree")
		agree := fs.String("agree", "", "remove what worktree diff has listed; it gives the key for that")
		rest, pos := splitFlagsAndPositional(args[1:])
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if len(pos) == 0 {
			return fmt.Errorf("usage: alex worktree merge <session-id-or-path> [--node name] [--keep] [--discard-ignored] [--agree key]")
		}
		rec, err := findWorktreeRecord(ctx, cfg.Home, *nodeFilter, pos[0])
		if err != nil {
			return err
		}
		agreed := *agree
		if agreed == "" && *discard {
			agreed = node.AnyIgnored
		}
		if rec.Working {
			return errWorking()
		}
		res, err := node.MergeWorktree(ctx, rec, *keep, agreed)
		if err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(res)
			return nil
		}
		fmt.Printf("Merged worktree %s into %s (%d file(s), cleaned=%v)\n", res.SessionID, res.RepoRoot, len(res.Files), res.Cleaned)
		if len(res.Files) > 0 {
			fmt.Println("Put back:", strings.Join(res.Files, ", "))
		}
		if len(res.Less) > 0 {
			fmt.Println("Removed there:", strings.Join(res.Less, ", "))
		}
		if res.Aside != "" {
			fmt.Println("What was there before is in", res.Aside)
		}
		for _, name := range res.Left {
			fmt.Printf("Not put back: %s: %s\n", name, res.Why[name])
		}
		if res.Problem != "" {
			fmt.Println("The directory is still there:", res.Problem)
		}
		return nil

	case "clean":
		fs := flag.NewFlagSet("worktree clean", flag.ContinueOnError)
		nodeFilter := fs.String("node", "", "filter to a single node name")
		all := fs.Bool("all", false, "clean all matching worktrees")
		force := fs.Bool("force", false, "remove even if worktree has uncommitted changes or files git ignores")
		rest, pos := splitFlagsAndPositional(args[1:])
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if !*all && len(pos) == 0 {
			return fmt.Errorf("usage: alex worktree clean <session-id-or-path|--all> [--node name] [--force]")
		}
		var targets []node.WorktreeRecord
		if *all {
			list, err := collectWorktrees(ctx, cfg.Home, *nodeFilter)
			if err != nil {
				return err
			}
			targets = list
		} else {
			rec, err := findWorktreeRecord(ctx, cfg.Home, *nodeFilter, pos[0])
			if err != nil {
				return err
			}
			targets = []node.WorktreeRecord{rec}
		}
		removed := []string{}
		skipped := []map[string]string{}
		agreed := ""
		if *force {
			agreed = node.AnyIgnored
		}
		for _, rec := range targets {
			err := errWorking()
			if !rec.Working {
				err = node.CleanWorktree(ctx, rec, *force, agreed)
			}
			if err != nil {
				if !*all {
					return err
				}
				skipped = append(skipped, map[string]string{"session_id": rec.SessionID, "reason": err.Error()})
				continue
			}
			removed = append(removed, rec.SessionID)
		}
		if cfg.JSONOut {
			printJSON(map[string]any{"removed": removed, "skipped": skipped})
			return nil
		}
		fmt.Printf("Cleaned %d worktree(s)", len(removed))
		if len(skipped) > 0 {
			fmt.Printf(" (%d skipped; pass --force to discard dirty worktrees)", len(skipped))
		}
		fmt.Println(".")
		return nil

	default:
		return fmt.Errorf("unknown worktree subcommand %q (expected ls|diff|merge|clean)", args[0])
	}
}

func runKBCmd(ctx context.Context, cfg appConfig, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("usage: alex kb rebuild [--knowledge-dir DIR] [--db PATH]")
		return nil
	}
	switch args[0] {
	case "rebuild":
		fs := flag.NewFlagSet("kb rebuild", flag.ContinueOnError)
		knowledgeDir := fs.String("knowledge-dir", filepath.Join(cfg.Home, "hub", "knowledge"), "path to Markdown knowledge directory")
		dbPath := fs.String("db", filepath.Join(cfg.Home, "hub", "cache", "sag2.db"), "path to derived SAG2 SQLite cache")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		idx, err := sag2.Open(ctx, *dbPath, *knowledgeDir)
		if err != nil {
			return err
		}
		defer func() { _ = idx.Close() }()
		count, err := idx.Rebuild(ctx)
		if err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(map[string]any{"indexed_docs": count, "knowledge_dir": *knowledgeDir, "db_path": *dbPath})
			return nil
		}
		fmt.Printf("Rebuilt SAG2 index: %d document(s) from %s -> %s\n", count, *knowledgeDir, *dbPath)
		return nil
	default:
		return fmt.Errorf("unknown kb subcommand %q (expected rebuild)", args[0])
	}
}

func splitFlagsAndPositional(args []string) (flags []string, pos []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			// Some of them take the next one along, unless it is in there already.
			if name := strings.TrimLeft(a, "-"); (name == "node" || name == "agree") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return flags, pos
}

func errWorking() error {
	return say.Errorf("这条对话还在做，或者中途断开过。先停下它，再到网页上看一眼它的改动")
}

func collectWorktrees(ctx context.Context, home, nodeFilter string) ([]node.WorktreeRecord, error) {
	nodesDir := filepath.Join(home, "nodes")
	entries, err := os.ReadDir(nodesDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []node.WorktreeRecord
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if nodeFilter != "" && e.Name() != nodeFilter {
			continue
		}
		jPath := filepath.Join(nodesDir, e.Name(), "journal.db")
		if _, sErr := os.Stat(jPath); sErr != nil {
			continue
		}
		recs, err := node.ListJournalWorktrees(ctx, jPath, e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, recs...)
	}
	return out, nil
}

func findWorktreeRecord(ctx context.Context, home, nodeFilter, ref string) (node.WorktreeRecord, error) {
	list, err := collectWorktrees(ctx, home, nodeFilter)
	if err != nil {
		return node.WorktreeRecord{}, err
	}
	refClean := filepath.Clean(ref)
	for _, rec := range list {
		if rec.SessionID == ref || filepath.Clean(rec.WorktreePath) == refClean {
			return rec, nil
		}
	}
	return node.WorktreeRecord{}, fmt.Errorf("worktree %q not found", ref)
}

func defaultLocalLabels() map[string]string {
	return map[string]string{
		"local": "true",
		"os":    runtime.GOOS,
		"arch":  runtime.GOARCH,
	}
}

// ensureLocalNodeToken returns the token of this machine and the labels it goes
// by itself. Those the owner gave it are kept by the Hub alone: a device that
// repeated them would bring back what they have taken away since.
func ensureLocalNodeToken(ctx context.Context, st *store.Store, name, nodeDir string) (string, map[string]string, error) {
	tokPath := filepath.Join(nodeDir, "token")
	labels := defaultLocalLabels()
	existing, err := st.GetNodeByName(ctx, name)
	if err == nil {
		if len(existing.Labels) > 0 {
			for k, v := range existing.Labels {
				labels[k] = v
			}
		}
		if raw, rErr := os.ReadFile(tokPath); rErr == nil {
			tok := strings.TrimSpace(string(raw))
			if tok != "" && store.HashToken(tok) == existing.AuthTokenHash {
				return tok, defaultLocalLabels(), nil
			}
		}
	}
	b := make([]byte, 24)
	if _, rErr := rand.Read(b); rErr != nil {
		return "", nil, rErr
	}
	tok := "alex_node_" + hex.EncodeToString(b)
	n := domain.Node{
		ID:            domain.NodeID(domain.NewID("nod")),
		Name:          name,
		Labels:        labels,
		AuthTokenHash: store.HashToken(tok),
		Status:        domain.NodeOffline,
	}
	if err == nil && existing.ID != "" {
		n.ID = existing.ID
	}
	// A device that is known already keeps its credentials when it is saved again.
	if err := errors.Join(st.UpsertNode(ctx, n), st.UpdateNodeAuthTokenHash(ctx, n.ID, n.AuthTokenHash)); err != nil {
		return "", nil, err
	}
	if err := keepLogin(nodeDir, map[string]string{"token": tok, "node_id": string(n.ID)}); err != nil {
		return "", nil, err
	}
	return tok, defaultLocalLabels(), nil
}

// readLine is the first line of a small file, or empty.
func readLine(dir, name string) string {
	raw, _ := os.ReadFile(filepath.Join(dir, name))
	line, _, _ := strings.Cut(string(raw), "\n")
	return strings.TrimSpace(line)
}

// startedBefore lists the folders of the devices that have run on their own from this
// home. The one inside the Hub has no address on file.
func startedBefore(home string) (ids []string) {
	devices, _ := os.ReadDir(filepath.Join(home, "nodes"))
	for _, d := range devices {
		dir := filepath.Join(home, "nodes", d.Name())
		if readLine(dir, "token") != "" && readLine(dir, "hub_url") != "" {
			ids = append(ids, d.Name())
		}
	}
	return ids
}

// knownToHub is the ID the Hub has given the device in this folder, and what else it
// may be known as there. A device paired by a program that did not keep its ID was
// called like its folder, which most disks find by another spelling as well: the one
// it was paired by last, the one the disk shows or the one asked for now.
func knownToHub(nodeDir string) (id string, others []string) {
	nodes, asked := filepath.Split(nodeDir)
	here, _ := os.Stat(nodeDir)
	ids := []string{readLine(nodeDir, "node_id")}
	try := func(name string) {
		if !slices.Contains(ids, name) {
			ids = append(ids, name)
		}
	}
	spellings := []string{readLine(nodeDir, "node_name")}
	devices, _ := os.ReadDir(nodes)
	for _, d := range devices {
		spellings = append(spellings, d.Name())
	}
	for _, name := range spellings {
		if found, _ := os.Stat(filepath.Join(nodes, name)); os.SameFile(here, found) {
			try(name)
		}
	}
	try(asked)
	if ids[0] == "" {
		ids = ids[1:]
	}
	return ids[0], ids[1:]
}

// keepLogin writes down what a device needs to start by itself the next time.
func keepLogin(nodeDir string, files map[string]string) error {
	if err := os.MkdirAll(nodeDir, 0o700); err != nil {
		return err
	}
	for name, line := range files {
		if readLine(nodeDir, name) == line {
			continue
		}
		if err := os.WriteFile(filepath.Join(nodeDir, name), []byte(line+"\n"), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// replaceLostToken gets new credentials for a device that lost its own and runs in
// the same home as its Hub. The code for it goes into the database here and is used
// at the address the device is to connect to. So only the Hub that serves this very
// database takes it, and that Hub sees whether the device is connected already.
func replaceLostToken(ctx context.Context, cfg appConfig, hubBaseURL, name, nodeDir string) (string, error) {
	db, err := store.OpenReadOnly(ctx, cfg.dbPath())
	if err != nil {
		return "", nil
	}
	known, err := db.GetNodeByName(ctx, name)
	_ = db.Close()
	owner := cmp.Or(readLine(nodeDir, "node_name"), filepath.Base(nodeDir))
	_, noJournal := os.Stat(filepath.Join(nodeDir, "journal.db"))
	if err != nil || !hubRuns(cfg.Home) || owner != known.Name && owner != string(known.ID) || noJournal != nil && known.Labels["local"] != "true" {
		return "", nil
	}
	st, err := store.Open(ctx, cfg.dbPath())
	if err != nil {
		return "", err
	}
	defer func() { _ = st.Close() }()
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	code := "alex_pair_" + hex.EncodeToString(b)
	if err := st.CreatePairingToken(ctx, domain.PairingTokenRecord{
		TokenHash: store.HashToken(code), NodeName: known.Name, NodeIDHint: string(known.ID), Replaces: known.ID, ExpiresAt: time.Now().Add(time.Minute),
	}); err != nil {
		return "", err
	}
	got, err := exchangePairingTokenHTTP(ctx, hubBaseURL, code, string(known.ID), known.Name)
	if err != nil {
		return "", errors.Join(err, st.DeletePairingToken(context.WithoutCancel(ctx), store.HashToken(code)))
	}
	return got.NodeToken, keepLogin(nodeDir, map[string]string{"node_id": string(known.ID)})
}

// answers tells whether a Hub, or a sign-in page in front of it, is at this address.
func answers(ctx context.Context, base string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode < http.StatusInternalServerError
}

// addrListFlag collects --addr values. The flag may be repeated and each value
// may hold several comma-separated addresses. The first explicit value replaces
// the default.
type addrListFlag struct {
	addrs []string
	set   bool
}

func (f *addrListFlag) String() string {
	if f == nil {
		return ""
	}
	return strings.Join(f.addrs, ",")
}

func (f *addrListFlag) Set(v string) error {
	var parsed []string
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(part); err != nil {
			return fmt.Errorf("invalid listen address %q: %w", part, err)
		}
		parsed = append(parsed, part)
	}
	if len(parsed) == 0 {
		return fmt.Errorf("listen address must not be empty")
	}
	if !f.set {
		f.addrs = nil
		f.set = true
	}
	for _, p := range parsed {
		dup := false
		for _, have := range f.addrs {
			if have == p {
				dup = true
				break
			}
		}
		if !dup {
			f.addrs = append(f.addrs, p)
		}
	}
	return nil
}

// listenAll binds every address or none: a failure closes the listeners already
// opened, so the Hub never starts reachable on only part of what was asked.
func listenAll(addrs []string) ([]net.Listener, error) {
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no listen address")
	}
	lns := make([]net.Listener, 0, len(addrs))
	for _, a := range addrs {
		ln, err := net.Listen("tcp", a)
		if err != nil {
			closeListeners(lns)
			return nil, fmt.Errorf("listen %s: %w", a, err)
		}
		lns = append(lns, ln)
	}
	return lns, nil
}

func closeListeners(lns []net.Listener) {
	for _, ln := range lns {
		_ = ln.Close()
	}
}

// pickLocalHubAddr chooses the address the auto-started local node dials.
// Loopback comes first because a host cannot always reach its own overlay
// address; a wildcard bind is next since localHubWSURL maps it to loopback.
func pickLocalHubAddr(addrs []string) string {
	if len(addrs) == 0 {
		return ""
	}
	for _, a := range addrs {
		host, _, err := net.SplitHostPort(a)
		if err != nil {
			continue
		}
		if ip := net.ParseIP(host); (ip != nil && ip.IsLoopback()) || strings.EqualFold(host, "localhost") {
			return a
		}
	}
	for _, a := range addrs {
		host, _, err := net.SplitHostPort(a)
		if err != nil {
			continue
		}
		if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
			return a
		}
	}
	return addrs[0]
}

func localHubWSURL(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return "ws://" + listenAddr + "/ws/node"
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return "ws://" + net.JoinHostPort(host, port) + "/ws/node"
}
