package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/mcpshim"
	"github.com/open-alex/alex/internal/store"
)

func runChatCmd(ctx context.Context, cfg appConfig, args []string) error {
	if len(args) == 0 || args[0] != "send" {
		return fmt.Errorf("usage: alex chat send [flags] <prompt>")
	}
	fs := flag.NewFlagSet("chat send", flag.ContinueOnError)
	nodeName := fs.String("node", "", "target node name")
	isolation := fs.String("isolation", "", "required node isolation (L0 or L1)")
	tier := fs.String("tier", "", "model tier: frontier|workhorse|review|fast")
	harness := fs.String("harness", "", "harness: cc|codex|agy|fake")
	model := fs.String("model", "", "model override (or 'default' to clear inherited/default model)")
	effort := fs.String("effort", "", "reasoning effort override: low|medium|high|xhigh|max|ultra|default")
	autoRoute := fs.Bool("auto", false, "route prompt via single-entry Intake Router")
	threadID := fs.String("thread", "", "existing thread id")
	missionID := fs.String("mission", "", "mission id")
	cwd := fs.String("cwd", "", "working directory")
	perm := fs.String("perm", "", "less room than the settings give: read-only|ask|auto (more is chosen on the web page)")
	writeIntent := fs.Bool("write", false, "write intent (triggers concurrent git worktree)")
	wait := fs.Bool("wait", false, "wait for assistant reply before exiting")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	prompt := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if prompt == "" {
		return fmt.Errorf("prompt text required")
	}
	if *cwd == "" {
		*cwd, _ = os.Getwd()
	}
	var res hub.SendResult
	err := httpDoJSON(ctx, http.MethodPost, cfg.HubURL+"/api/v1/chat/send", hub.SendRequest{
		Channel:        "cli",
		Isolation:      *isolation,
		ExternalChatID: "main",
		ThreadID:       domain.ThreadID(*threadID),
		MissionID:      domain.MissionID(*missionID),
		NodeName:       *nodeName,
		Tier:           *tier,
		Harness:        domain.HarnessKind(*harness),
		Model:          *model,
		Effort:         *effort,
		PermissionMode: domain.PermissionMode(*perm),
		CWD:            *cwd,
		Prompt:         prompt,
		WriteIntent:    *writeIntent,
		AutoRoute:      *autoRoute,
	}, &res)
	if err != nil {
		return err
	}
	var show struct {
		Thread   domain.Thread    `json:"thread"`
		Messages []domain.Message `json:"messages"`
	}
	if *wait && !res.Queued && !res.Held && res.ThreadID != "" {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if err := httpDoJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/threads/"+string(res.ThreadID), nil, &show); err == nil {
				st := show.Thread.Status
				if st == "completed" || st == "failed" || st == "paused_quota" || st == "waiting_approval" {
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	if cfg.JSONOut {
		if *wait {
			printJSON(map[string]any{"dispatch": res, "thread": show.Thread, "messages": show.Messages})
			return nil
		}
		printJSON(res)
		return nil
	}
	if res.StatusText != "" && !cfg.JSONOut {
		fmt.Println(res.StatusText)
		return nil
	}
	fmt.Printf("Dispatched -> thread=%s session=%s node=%s harness=%s model=%s effort=%s queued=%v steered=%v worktree=%s\n",
		res.ThreadID, res.SessionID, res.NodeName, res.Harness, orDefault(res.Model), orDefault(res.Effort), res.Queued, res.Steered, res.WorktreeMode)
	if *wait && len(show.Messages) > 0 {
		last := show.Messages[len(show.Messages)-1]
		if last.SenderType == "assistant" {
			fmt.Printf("\n[%s] %s\n", show.Thread.Status, last.Content)
		}
	}
	return nil
}

func runThreadCmd(ctx context.Context, cfg appConfig, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: alex thread <ls|show|steer|interrupt>")
	}
	switch args[0] {
	case "ls":
		var resp struct {
			Threads []domain.Thread `json:"threads"`
			Total   int             `json:"total"`
		}
		if err := httpDoJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/threads?limit=200", nil, &resp); err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(resp)
			return nil
		}
		for _, th := range resp.Threads {
			fmt.Printf("%s  [%s/%s]  node=%s  %s\n", th.ID, th.Status, th.SlotState, th.TargetNodeID, th.Title)
		}
		if len(resp.Threads) < resp.Total {
			fmt.Printf("%d of %d conversations\n", len(resp.Threads), resp.Total)
		}
		return nil

	case "show":
		if len(args) < 2 {
			return fmt.Errorf("usage: alex thread show <thread_id>")
		}
		var resp struct {
			Thread   domain.Thread    `json:"thread"`
			Messages []domain.Message `json:"messages"`
		}
		if err := httpDoJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/threads/"+args[1], nil, &resp); err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(resp)
			return nil
		}
		fmt.Printf("Thread %s (%s/%s) title=%q\n", resp.Thread.ID, resp.Thread.Status, resp.Thread.SlotState, resp.Thread.Title)
		for _, m := range resp.Messages {
			fmt.Printf("  [%s] %s\n", m.SenderType, m.Content)
		}
		return nil

	case "steer":
		if len(args) < 3 {
			return fmt.Errorf("usage: alex thread steer <thread_id> <prompt>")
		}
		var res hub.SendResult
		if err := httpDoJSON(ctx, http.MethodPost, cfg.HubURL+"/api/v1/chat/send", hub.SendRequest{
			Channel: "cli", ThreadID: domain.ThreadID(args[1]), Prompt: strings.Join(args[2:], " "),
		}, &res); err != nil {
			return err
		}
		switch {
		case cfg.JSONOut:
			printJSON(res)
		case res.StatusText != "":
			fmt.Println(res.StatusText)
		case res.Steered:
			fmt.Println("Steer sent.")
		default:
			fmt.Println("Started the next turn.")
		}
		return nil

	case "interrupt":
		fs := flag.NewFlagSet("thread interrupt", flag.ContinueOnError)
		reason := fs.String("reason", "operator interrupt", "reason")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: alex thread interrupt <thread_id>")
		}
		var out map[string]string
		err := requestJSON(ctx, http.MethodPost, cfg.HubURL+"/api/v1/threads/"+fs.Arg(0)+"/interrupt", map[string]string{
			"reason": *reason,
		}, &out, true)
		if err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(out)
			return nil
		}
		fmt.Println(out["message"])
		return nil
	case "detach":
		fs := flag.NewFlagSet("thread detach", flag.ContinueOnError)
		reason := fs.String("reason", "owner took over CLI", "detach reason")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		rem := fs.Args()
		if len(rem) < 1 {
			return fmt.Errorf("usage: alex thread detach [--reason r] <thread_id>")
		}
		var out map[string]any
		if err := requestJSON(ctx, http.MethodPost, cfg.HubURL+"/api/v1/threads/"+rem[0]+"/detach", map[string]string{
			"reason": *reason,
		}, &out, true); err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(out)
			return nil
		}
		fmt.Printf("Thread %s detached (status=detached_external).\n", rem[0])
		return nil
	default:
		return fmt.Errorf("unknown thread subcommand %q", args[0])
	}
}

func runMissionCmd(ctx context.Context, cfg appConfig, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: alex mission <create|show|revise|advance|progress|pause>")
	}
	switch args[0] {
	case "advance", "pause":
		fs := flag.NewFlagSet("mission "+args[0], flag.ContinueOnError)
		var req hub.AdvanceRequest
		var harness string
		if args[0] == "advance" {
			fs.StringVar(&req.Node, "node", "local", "target node")
			fs.StringVar(&harness, "harness", "codex", "codex or cc")
			fs.StringVar(&req.CWD, "cwd", "", "absolute path on the selected node")
			fs.IntVar(&req.Steps, "steps", 2, "maximum work steps (1-10), each followed by a read-only review")
			fs.StringVar(&req.Note, "note", "", "owner decision or correction")
			fs.IntVar(&req.Revision, "revision", 0, "expected goal revision (default: current)")
			fs.StringVar(&req.RequestID, "request-id", "", "stable id for retries")
		}
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 || strings.ContainsAny(fs.Arg(0), "/?#") {
			return fmt.Errorf("expected one mission id")
		}
		base := cfg.HubURL + "/api/v1/missions/" + url.PathEscape(fs.Arg(0))
		if args[0] == "advance" {
			req.Harness = domain.HarnessKind(harness)
			if req.CWD == "" {
				return fmt.Errorf("请用 --cwd 指定节点上的绝对目录")
			}
			if req.RequestID == "" {
				req.RequestID = domain.NewID("advance")
			}
			if req.Revision == 0 {
				var current struct{ Mission domain.Mission }
				if err := httpDoJSON(ctx, http.MethodGet, base, nil, &current); err != nil {
					return err
				}
				req.Revision = current.Mission.CurrentRevisionNo
			}
		}
		var result map[string]any
		if err := requestJSON(ctx, http.MethodPost, base+"/"+args[0], req, &result, true); err != nil {
			return fmt.Errorf("%w (request_id=%s)", err, req.RequestID)
		}
		printJSON(result)
		return nil
	case "create":
		fs := flag.NewFlagSet("mission create", flag.ContinueOnError)
		title := fs.String("title", "", "mission title")
		goal := fs.String("goal", "", "initial goal")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *title == "" || *goal == "" {
			return fmt.Errorf("--title and --goal required")
		}
		var out map[string]any
		if err := requestJSON(ctx, http.MethodPost, cfg.HubURL+"/api/v1/missions", map[string]any{
			"title": *title,
			"goal":  *goal,
		}, &out, true); err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(out)
			return nil
		}
		fmt.Printf("Mission created: %v\n", out["mission"])
		return nil

	case "progress":
		if len(args) != 2 {
			return fmt.Errorf("usage: alex mission progress <mission_id>")
		}
		var result struct {
			Mission   domain.Mission
			Revisions []domain.MissionRevision
			Mailbox   []store.MissionMailboxItem
			Delivery  *hub.MissionDelivery // absent from older Hubs
		}
		if err := requestJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/missions/"+url.PathEscape(args[1]), nil, &result, true); err != nil {
			return err
		}
		m := result.Mission
		progress := currentMissionProgress(m, result.Mailbox, result.Revisions, result.Delivery)
		if cfg.JSONOut {
			printJSON(progress)
			return nil
		}
		fmt.Printf("当前阶段：%s\n下一步：%s\n", progress.phase, progress.NextAction)
		fmt.Printf("%s · rev.%d · %s\n", m.Title, m.CurrentRevisionNo, m.Status)
		if m.Status == domain.MissionCompleted && !progress.DeliveryVerified {
			fmt.Printf("交付核验：%s\n", deliveryGap(result.Delivery))
		}
		if d := result.Delivery; d != nil && len(d.Checklist) > 0 {
			fmt.Println("完成清单")
			for _, ev := range d.Checklist {
				fmt.Printf("- %s · %s", ev.Step, checkLabel(ev))
				if detail := strings.Join(strings.Fields(ev.Detail), " "); detail != "" {
					fmt.Printf(" · %s", detail)
				}
				fmt.Println()
			}
		}
		if len(result.Mailbox) > 0 {
			fmt.Println("执行历史")
		}
		for _, item := range result.Mailbox {
			details := []string{item.Result, item.Error}
			if a := item.Advance; a != nil {
				fmt.Printf("rev.%d  %s  %s", a.Revision, a.State, item.Instruction)
				details = []string{a.Summary, a.Evidence, item.Error}
			} else {
				fmt.Printf("手动  %s  %s", item.Status, item.Instruction)
			}
			for _, v := range details {
				if v != "" {
					fmt.Printf("  %s", v)
				}
			}
			fmt.Println()
		}
		return nil
	case "show":
		if len(args) < 2 {
			return fmt.Errorf("usage: alex mission show <mission_id>")
		}
		var out map[string]any
		if err := requestJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/missions/"+url.PathEscape(args[1]), nil, &out, true); err != nil {
			return err
		}
		printJSON(out)
		return nil

	case "revise":
		fs := flag.NewFlagSet("mission revise", flag.ContinueOnError)
		goal := fs.String("goal", "", "updated goal")
		reason := fs.String("reason", "operator revision", "revision reason")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		rem := fs.Args()
		if len(rem) < 1 || *goal == "" {
			return fmt.Errorf("usage: alex mission revise --goal <goal> [--reason r] <mission_id>")
		}
		var out map[string]any
		if err := requestJSON(ctx, http.MethodPost, cfg.HubURL+"/api/v1/missions/"+rem[0]+"/revise", map[string]any{
			"goal":   *goal,
			"reason": *reason,
		}, &out, true); err != nil {
			return err
		}
		printJSON(out)
		return nil

	default:
		return fmt.Errorf("unknown mission subcommand %q", args[0])
	}
}

func runApprovalCmd(ctx context.Context, cfg appConfig, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: alex approval <ls|approve|deny>")
	}
	switch args[0] {
	case "ls":
		fs := flag.NewFlagSet("approval ls", flag.ContinueOnError)
		st := fs.String("status", "pending", "filter status")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var resp struct {
			Approvals []domain.Approval `json:"approvals"`
		}
		if err := httpDoJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/approvals?status="+url.QueryEscape(*st), nil, &resp); err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(resp)
			return nil
		}
		for _, a := range resp.Approvals {
			fmt.Printf("%s [%s/%s] session=%s payload=%s\n", a.ID, a.Kind, a.Status, a.SessionID, a.Payload)
		}
		return nil
	case "approve", "deny":
		if len(args) < 2 {
			return fmt.Errorf("usage: alex approval %s <approval_id>", args[0])
		}
		approved := args[0] == "approve"
		var out map[string]any
		if err := httpDoJSON(ctx, http.MethodPost, cfg.HubURL+"/api/v1/approvals/"+args[1]+"/resolve", map[string]any{
			"approved": approved,
			"resolver": "owner-cli",
		}, &out); err != nil {
			return err
		}
		printJSON(out)
		return nil
	default:
		return fmt.Errorf("unknown approval subcommand %q", args[0])
	}
}

func runSearchCmd(ctx context.Context, cfg appConfig, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: alex search <query>")
	}
	q := strings.Join(args, " ")
	var resp struct {
		Hits []store.MessageHit `json:"hits"`
	}
	if err := httpDoJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/search?q="+url.QueryEscape(q), nil, &resp); err != nil {
		return err
	}
	if cfg.JSONOut {
		printJSON(resp)
		return nil
	}
	for _, h := range resp.Hits {
		fmt.Printf("%s [%s]: %s\n", h.ThreadID, h.SenderType, h.Content)
	}
	return nil
}

func runTelemetryCmd(ctx context.Context, cfg appConfig, _ []string) error {
	var sum store.TelemetrySummary
	if err := httpDoJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/telemetry", nil, &sum); err != nil {
		return err
	}
	if cfg.JSONOut {
		printJSON(sum)
		return nil
	}
	fmt.Printf("Telemetry: events=%d input=%d cached=%d output=%d cost=$%.4f prefix_reuse=%.1f%%\n",
		sum.EventCount, sum.InputTokens, sum.CachedInputTokens, sum.OutputTokens, sum.TotalCostUSD, sum.PrefixReuseRate*100)
	return nil
}

func runMCPShimCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mcp-shim", flag.ContinueOnError)
	sock := fs.String("socket", "", "Node UDS socket path")
	sid := fs.String("session", "", "session id")
	ext := fs.Bool("ext", false, "offer reviewed external tools on demand")
	ask := fs.Bool("ask", false, "offer only the tool that asks the owner")
	only := fs.String("only", "", "offer only this tool")
	desk := fs.Bool("desk", false, "also offer the tools of the front desk")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *sock == "" || *sid == "" {
		return fmt.Errorf("--socket and --session required")
	}
	if *ext {
		return mcpshim.ServeExternal(ctx, os.Stdin, os.Stdout, *sock, domain.SessionID(*sid))
	}
	var named []string
	if *only != "" {
		named = append(named, *only)
	}
	return mcpshim.ServeStdio(ctx, os.Stdin, os.Stdout, *sock, domain.SessionID(*sid), *ask, *desk, named...)
}

func runConfigCmd(ctx context.Context, cfg appConfig, args []string) error {
	if len(args) == 0 || args[0] == "get" {
		var rt domain.RuntimeConfig
		if err := httpDoJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/config", nil, &rt); err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(rt)
			return nil
		}
		fmt.Printf("Default runtime config:\n  node:       %s\n  harness:    %s\n  model:      %s\n  effort:     %s\n  permission: %s\n",
			orDefault(rt.DefaultNode), orDefault(rt.DefaultHarness), orDefault(rt.DefaultModel), orDefault(rt.DefaultEffort), tierName(rt.DefaultPermission))
		return nil
	}
	if args[0] != "set" {
		return fmt.Errorf("usage: alex config <get|set> [--node ...] [--harness ...] [--model ...] [--effort ...]")
	}
	var cur domain.RuntimeConfig
	if err := httpDoJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/config", nil, &cur); err != nil {
		return err
	}
	fs := flag.NewFlagSet("config set", flag.ContinueOnError)
	nodeName := fs.String("node", "\x00", "default node name (empty/auto clears)")
	harness := fs.String("harness", "\x00", "default harness: cc|codex|fake (empty/auto clears)")
	model := fs.String("model", "\x00", "default model id (empty/default clears)")
	effort := fs.String("effort", "\x00", "default effort: low|medium|high|xhigh|max|ultra (empty/default clears)")
	perm := fs.String("perm", "", "not settable here: change it in the settings on the web page")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *nodeName != "\x00" {
		cur.DefaultNode = *nodeName
	}
	if *harness != "\x00" {
		cur.DefaultHarness = *harness
	}
	if *model != "\x00" {
		cur.DefaultModel = *model
	}
	if *effort != "\x00" {
		cur.DefaultEffort = *effort
	}
	// Do not echo the effective owner permission when only updating the
	// model. An explicit --perm still reaches the Hub for its localized error.
	cur.DefaultPermission = *perm
	var saved domain.RuntimeConfig
	if err := requestJSON(ctx, http.MethodPatch, cfg.HubURL+"/api/v1/config", cur, &saved, true); err != nil {
		return err
	}
	if cfg.JSONOut {
		printJSON(saved)
		return nil
	}
	fmt.Printf("Saved default runtime config:\n  node:       %s\n  harness:    %s\n  model:      %s\n  effort:     %s\n  permission: %s\n",
		orDefault(saved.DefaultNode), orDefault(saved.DefaultHarness), orDefault(saved.DefaultModel), orDefault(saved.DefaultEffort), tierName(saved.DefaultPermission))
	return nil
}

func runTriggerCmd(ctx context.Context, cfg appConfig, args []string) error {
	ownTasks := func(method, path string, body, out any) error { // the Hub takes this from nobody else
		return requestJSON(ctx, method, cfg.HubURL+"/api/v1/triggers"+path, body, out, true)
	}
	if len(args) == 0 || args[0] == "ls" {
		var resp struct {
			Triggers []domain.Trigger `json:"triggers"`
		}
		if err := httpDoJSON(ctx, http.MethodGet, cfg.HubURL+"/api/v1/triggers?all=1", nil, &resp); err != nil {
			return err
		}
		if cfg.JSONOut {
			printJSON(resp)
			return nil
		}
		for _, tr := range resp.Triggers {
			fmt.Printf("%s  [%s] enabled=%v paused=%v runs=%d coalesced=%d  %s (%s)\n",
				tr.ID, tr.Kind, tr.Enabled, tr.PausedByRestore, tr.RunCount, tr.CoalescedCount, tr.Name, tr.ScheduleExpr)
		}
		return nil
	}
	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("trigger create", flag.ContinueOnError)
		name := fs.String("name", "", "trigger name")
		kind := fs.String("kind", "cron", "cron|once|interval")
		expr := fs.String("expr", "", "schedule in the Hub's local time (\"0 9 * * *\", @every 5m, +10m, \"2026-12-23 20:00\", RFC3339)")
		prompt := fs.String("prompt", "", "prompt to execute")
		tier := fs.String("tier", "fast", "model tier")
		coalesce := fs.String("coalesce", "", "coalesce_key for storm dedup")
		project := fs.String("project", "", "project ID, which decides where it runs")
		report := fs.String("report", "", "where the answer goes: web (only the page) or feishu (private chat); default feishu for once, else web")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(*prompt) == "" {
			return fmt.Errorf("--prompt required")
		}
		var created domain.Trigger
		if err := ownTasks(http.MethodPost, "", domain.Trigger{
			Name:         *name,
			Kind:         *kind,
			ScheduleExpr: *expr,
			Prompt:       *prompt,
			Tier:         *tier,
			CoalesceKey:  *coalesce,
			ProjectID:    *project,
			Report:       *report,
			Enabled:      true,
		}, &created); err != nil {
			return err
		}
		printJSON(created)
		return nil
	case "fire":
		if len(args) < 2 {
			return fmt.Errorf("usage: alex trigger fire <trigger_id>")
		}
		var out map[string]any
		if err := ownTasks(http.MethodPost, "/"+args[1]+"/fire", nil, &out); err != nil {
			return err
		}
		printJSON(out)
		return nil
	case "pause":
		if len(args) < 2 {
			return fmt.Errorf("usage: alex trigger pause <trigger_id>")
		}
		enabled := false
		var out domain.Trigger
		if err := ownTasks(http.MethodPatch, "/"+args[1], map[string]any{"enabled": enabled}, &out); err != nil {
			return err
		}
		printJSON(out)
		return nil
	case "resume":
		if len(args) < 2 {
			return fmt.Errorf("usage: alex trigger resume <trigger_id>")
		}
		var out domain.Trigger
		if err := ownTasks(http.MethodPost, "/"+args[1]+"/resume", nil, &out); err != nil {
			return err
		}
		printJSON(out)
		return nil
	case "rm":
		if len(args) < 2 {
			return fmt.Errorf("usage: alex trigger rm <trigger_id>")
		}
		var out map[string]any
		if err := ownTasks(http.MethodDelete, "/"+args[1], nil, &out); err != nil {
			return err
		}
		printJSON(out)
		return nil
	default:
		return fmt.Errorf("unknown trigger subcommand %q", args[0])
	}
}

// tierName names the tier from the settings.
func tierName(s string) string {
	switch domain.NormalizePermissionMode(domain.PermissionMode(s)) {
	case domain.PermBypass:
		return "full_access"
	case domain.PermDefault:
		if s != "" {
			return "ask"
		}
		return "auto (default)"
	}
	return s
}

func orDefault(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(default)"
	}
	return s
}
