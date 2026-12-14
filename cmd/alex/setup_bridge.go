package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mdp/qrterminal/v3"
	"github.com/spf13/cobra"

	"github.com/open-alex/alex/bridges/feishu"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/pkg/plugin"
)

func defaultPluginRegistry() (*plugin.Registry, error) {
	reg := plugin.NewRegistry()
	if err := feishu.RegisterFactory(reg); err != nil {
		return nil, err
	}
	return reg, nil
}

func newSetupCmd(homeOverride *string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Interactive setup wizards for Alex owner profile, channel bridges, and integrations",
	}
	cmd.AddCommand(newSetupOwnerCmd(homeOverride))
	cmd.AddCommand(newSetupFeishuCmd(homeOverride))
	return cmd
}

func newSetupOwnerCmd(homeOverride *string) *cobra.Command {
	var (
		hubID       string
		name        string
		location    string
		timezone    string
		preferences string
		projects    string
	)
	cmd := &cobra.Command{
		Use:   "owner",
		Short: "Initialize or update the L0 Owner Profile stored in brain/me/profile.md",
		RunE: func(cmd *cobra.Command, _ []string) (retErr error) {
			home, err := fsroot.ResolveHome(*homeOverride)
			if err != nil {
				return err
			}
			hubRoot, err := home.OpenHub(hubID, false)
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, hubRoot.Close()) }()

			brain := fsroot.NewBrainStore(hubRoot)
			eng := engine.NewService(nil, obs.NewMetrics())
			eng.SetBrainStore(brain)
			scope := domain.DefaultAuthScope()
			cur, err := eng.GetOwnerProfile(cmd.Context(), scope)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("name") {
				cur.Name = name
			}
			if cmd.Flags().Changed("location") {
				cur.Location = location
			}
			if cmd.Flags().Changed("timezone") {
				cur.Timezone = timezone
			}
			if cmd.Flags().Changed("preferences") {
				cur.Preferences = preferences
			}
			if cmd.Flags().Changed("projects") {
				cur.ActiveProjects = projects
			}
			saved, err := eng.SaveOwnerProfile(cmd.Context(), scope, cur)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Saved L0 Owner Profile (%s): name=%q location=%q timezone=%q\n",
				domain.OwnerProfileBrainPath, saved.Name, saved.Location, saved.Timezone)
			return err
		},
	}
	cmd.Flags().StringVar(&hubID, "hub-id", fsroot.DefaultHubID, "Hub instance ID")
	cmd.Flags().StringVar(&name, "name", "", "Owner display name")
	cmd.Flags().StringVar(&location, "location", "", "Base city/location (e.g. China · Hangzhou)")
	cmd.Flags().StringVar(&timezone, "timezone", "Asia/Shanghai", "IANA timezone (e.g. Asia/Shanghai)")
	cmd.Flags().StringVar(&preferences, "preferences", "", "Collaboration and engineering guardrails (Markdown)")
	cmd.Flags().StringVar(&projects, "projects", "", "Active project directory summary (Markdown)")
	return cmd
}

func newSetupFeishuCmd(homeOverride *string) *cobra.Command {
	var (
		instanceKey string
		botName     string
		hubURL      string
		hubToken    string
		harness     string
		model       string
		workdir     string
		deviceCode  string
		noWait      bool
		jsonOutput  bool
		sendPreview bool
	)
	cmd := &cobra.Command{
		Use:   "feishu",
		Short: "One-click create a dedicated Alex Feishu/Lark bot via OpenLark QR/link registration",
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := fsroot.ResolveHome(*homeOverride)
			if err != nil {
				return err
			}
			if hubToken == "" {
				hubToken = strings.TrimSpace(os.Getenv("ALEX_HUB_TOKEN"))
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			var sess *feishu.RegistrationSession
			if strings.TrimSpace(deviceCode) != "" {
				sess = &feishu.RegistrationSession{
					DeviceCode: strings.TrimSpace(deviceCode),
					ExpiresIn:  10 * time.Minute,
					Interval:   5 * time.Second,
					BaseURL:    "https://accounts.feishu.cn",
					LarkURL:    "https://accounts.larksuite.com",
					Client:     &http.Client{Timeout: 20 * time.Second},
				}
			} else {
				sess, err = feishu.StartAlexBotRegistration(ctx, botName)
				if err != nil {
					return err
				}
				if noWait {
					if jsonOutput {
						return json.MarshalWrite(cmd.OutOrStdout(), map[string]any{
							"status":          "pending",
							"device_code":     sess.DeviceCode,
							"create_bot_url":  sess.QRURL,
							"expires_in_secs": int(sess.ExpiresIn.Seconds()),
							"resume_command":  fmt.Sprintf("alex setup feishu --device-code %s", sess.DeviceCode),
						})
					}
					if err := printFeishuRegistrationPrompt(cmd, sess); err != nil {
						return err
					}
					_, err = fmt.Fprintf(cmd.OutOrStdout(), "\n完成创建后运行以下指令收尾：\n  alex setup feishu --device-code %s\n", sess.DeviceCode)
					return err
				}
				if err := printFeishuRegistrationPrompt(cmd, sess); err != nil {
					return err
				}
			}

			if !jsonOutput {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), "正在等待你在飞书中确认创建机器人（按 Ctrl+C 取消）…"); err != nil {
					return err
				}
			}
			res, err := sess.Poll(ctx, func(status string) {
				if !jsonOutput && status == "domain_switched" {
					if _, wErr := fmt.Fprintln(cmd.OutOrStdout(), "检测到国际版 Lark 租户，已自动切换至 Lark 注册域名…"); wErr != nil {
						slog.Warn("write setup notice failed", "err", wErr)
					}
				}
			})
			if err != nil {
				return err
			}

			cfg := feishu.Config{
				AppID:               res.AppID,
				AppSecret:           res.AppSecret,
				Brand:               res.TenantBrand,
				OwnerOpenID:         res.OwnerOpenID,
				HubURL:              hubURL,
				HubToken:            hubToken,
				DefaultHarness:      harness,
				DefaultModel:        model,
				DefaultWorkdir:      workdir,
				RequireGroupMention: true,
			}
			cfgPath, err := feishu.InstanceConfigPath(home.Path, instanceKey)
			if err != nil {
				return err
			}
			if err := feishu.SaveInstanceConfig(home.Path, instanceKey, cfg); err != nil {
				return err
			}

			var botInfo feishu.BotInfo
			var previewMsgID string
			if p, pErr := feishu.NewPlugin(cfg, slog.Default()); pErr == nil {
				verifyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				defer cancel()
				if info, iErr := p.FetchBotInfo(verifyCtx); iErr == nil {
					botInfo = info
				}
				if sendPreview && cfg.OwnerOpenID != "" {
					if mid, mErr := p.SendPreviewCard(verifyCtx, cfg.OwnerOpenID); mErr == nil {
						previewMsgID = mid
					}
				}
			}

			if jsonOutput {
				return json.MarshalWrite(cmd.OutOrStdout(), map[string]any{
					"status":          "configured",
					"app_id":          cfg.AppID,
					"app_name":        botInfo.AppName,
					"bot_open_id":     botInfo.OpenID,
					"owner_open_id":   cfg.OwnerOpenID,
					"brand":           cfg.Brand,
					"instance_key":    instanceKey,
					"config_path":     cfgPath,
					"preview_sent_id": previewMsgID,
				})
			}

			var b strings.Builder
			b.WriteString("\n✅ 独享 Alex 飞书机器人已创建并保存！\n")
			fmt.Fprintf(&b, "  App ID:      %s\n", cfg.AppID)
			if botInfo.AppName != "" {
				fmt.Fprintf(&b, "  Bot 名称:    %s\n", botInfo.AppName)
			}
			if cfg.OwnerOpenID != "" {
				fmt.Fprintf(&b, "  Owner ID:    %s\n", cfg.OwnerOpenID)
			}
			fmt.Fprintf(&b, "  实例标识:    %s\n", instanceKey)
			fmt.Fprintf(&b, "  配置文件:    %s (0600，密钥未打印)\n", cfgPath)
			if previewMsgID != "" {
				fmt.Fprintf(&b, "  预览卡片:    已发送测试卡片 (%s)，可在飞书直接查看效果\n", previewMsgID)
			}
			fmt.Fprintf(&b, "\n下一步启动飞书 Bridge：\n  alex bridge feishu --instance %s --hub-url %s --hub-token <YOUR_HUB_TOKEN>\n", instanceKey, hubURL)
			_, err = fmt.Fprint(cmd.OutOrStdout(), b.String())
			return err
		},
	}

	cmd.Flags().StringVar(&instanceKey, "instance", feishu.DefaultInstanceKey, "Unique instance key under $ALEX_HOME/bridges/feishu/<instance>")
	cmd.Flags().StringVar(&botName, "name", "Alex", "Pre-filled Feishu bot name")
	cmd.Flags().StringVar(&hubURL, "hub-url", "http://127.0.0.1:9740", "Alex Hub base URL")
	cmd.Flags().StringVar(&hubToken, "hub-token", "", "Alex Hub Bearer token (defaults to $ALEX_HUB_TOKEN)")
	cmd.Flags().StringVar(&harness, "harness", "", "Default harness instance ID (e.g. agy, codex, claude-code)")
	cmd.Flags().StringVar(&model, "model", "", "Default model override")
	cmd.Flags().StringVar(&workdir, "workdir", "", "Default working directory for dispatched turns")
	cmd.Flags().StringVar(&deviceCode, "device-code", "", "Resume polling an existing Feishu registration device_code")
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "Print the creation link/QR and exit without polling")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Emit structured JSON output")
	cmd.Flags().BoolVar(&sendPreview, "send-preview", true, "Send an interactive Schema 2.0 preview card after setup")
	return cmd
}

func printFeishuRegistrationPrompt(cmd *cobra.Command, sess *feishu.RegistrationSession) error {
	out := cmd.OutOrStdout()
	if _, err := fmt.Fprintf(out, "=== 飞书一键创建独享 Alex 机器人 ===\n方式 1：使用手机飞书扫描下方二维码；\n方式 2：在桌面飞书或浏览器直接打开链接：\n\n%s\n\n", sess.QRURL); err != nil {
		return err
	}
	qrterminal.GenerateHalfBlock(sess.QRURL, qrterminal.L, out)
	_, err := fmt.Fprintf(out, "\n链接有效期约 %d 分钟（已预填 createOnly=true 及核心事件/卡片回调配置）。\n", int(sess.ExpiresIn.Minutes()))
	return err
}

func newBridgeCmd(homeOverride *string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "bridge",
		Short: "Run or inspect external channel bridge plugins (Events + MCP)",
	}
	cmd.AddCommand(
		newBridgeListCmd(),
		newBridgeFeishuCmd(homeOverride),
	)
	return cmd
}

func newBridgeListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List registered channel bridge plugins",
		RunE: func(cmd *cobra.Command, _ []string) error {
			reg, err := defaultPluginRegistry()
			if err != nil {
				return err
			}
			for _, id := range reg.IDs() {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "- %s\n", id); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func newBridgeFeishuCmd(homeOverride *string) *cobra.Command {
	var (
		instanceKey string
		hubURL      string
		hubToken    string
		harness     string
		model       string
		workdir     string
		webURL      string
		hideProcess bool
	)
	cmd := &cobra.Command{
		Use:   "feishu",
		Short: "Run the Feishu/Lark OpenLark WebSocket + Schema 2.0 streaming card bridge",
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := fsroot.ResolveHome(*homeOverride)
			if err != nil {
				return err
			}
			cfgPath, err := feishu.InstanceConfigPath(home.Path, instanceKey)
			if err != nil {
				return err
			}
			cfg, err := feishu.LoadInstanceConfig(home.Path, instanceKey)
			if err != nil {
				return fmt.Errorf("load feishu bridge config (%s): %w (run 'alex setup feishu --instance %s' first)", cfgPath, err, instanceKey)
			}
			if hubURL != "" {
				cfg.HubURL = hubURL
			}
			if cfg.HubURL == "" {
				cfg.HubURL = "http://127.0.0.1:9740"
			}
			if hubToken != "" {
				cfg.HubToken = hubToken
			}
			if cfg.HubToken == "" {
				cfg.HubToken = strings.TrimSpace(os.Getenv("ALEX_HUB_TOKEN"))
			}
			if cfg.HubToken == "" {
				return errors.New("missing external channel Hub token: create an external channel instance in Alex Web and pass its issued --hub-token (or set $ALEX_HUB_TOKEN)")
			}
			if harness != "" {
				cfg.DefaultHarness = harness
			}
			if model != "" {
				cfg.DefaultModel = model
			}
			if workdir != "" {
				cfg.DefaultWorkdir = workdir
			}

			logger := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
			chPlugin, err := feishu.NewPlugin(cfg, logger)
			if err != nil {
				return err
			}
			hubClient := plugin.NewHubClient(cfg.HubURL, cfg.HubToken)
			effectiveWebURL := webURL
			if effectiveWebURL == "" {
				effectiveWebURL = cfg.WebURL
			}
			reqMention := cfg.RequireGroupMention
			rt, err := plugin.NewRuntime(hubClient, chPlugin, plugin.RuntimeConfig{
				InstanceKey:         instanceKey,
				OwnerExternalID:     cfg.OwnerOpenID,
				RequireGroupMention: &reqMention,
				DefaultSpaceID:      cfg.DefaultSpaceID,
				DefaultHarness:      cfg.DefaultHarness,
				DefaultModel:        cfg.DefaultModel,
				DefaultWorkdir:      cfg.DefaultWorkdir,
				HideProcess:         hideProcess || !cfg.ShowProcessEnabled(),
				ReceiveUnboundGates: cfg.ReceiveUnboundGates,
				WebBaseURL:          effectiveWebURL,
				Logger:              logger,
			})
			if err != nil {
				return err
			}
			defer func() {
				if closeErr := rt.Close(); closeErr != nil {
					logger.Warn("close plugin runtime failed", "err", closeErr)
				}
			}()

			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			logger.Info("alex feishu bridge starting", "app_id", cfg.AppID, "hub_url", cfg.HubURL, "brand", cfg.Brand)
			err = rt.Run(ctx)
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		},
	}

	cmd.Flags().StringVar(&instanceKey, "instance", feishu.DefaultInstanceKey, "Unique instance key under $ALEX_HOME/bridges/feishu/<instance>")
	cmd.Flags().StringVar(&hubURL, "hub-url", "", "Override Hub URL from config.toml")
	cmd.Flags().StringVar(&hubToken, "hub-token", "", "Override Hub Bearer token (or set $ALEX_HUB_TOKEN)")
	cmd.Flags().StringVar(&harness, "harness", "", "Override default harness instance ID")
	cmd.Flags().StringVar(&model, "model", "", "Override default model")
	cmd.Flags().StringVar(&workdir, "workdir", "", "Override default working directory")
	cmd.Flags().StringVar(&webURL, "web-url", "", "Web UI base URL for deep links on cards (defaults to --hub-url)")
	cmd.Flags().BoolVar(&hideProcess, "hide-process", false, "Default to direct final-result replies without thinking/tool trace cards")

	cmd.AddCommand(newBridgeFeishuPreviewCmd(homeOverride))
	return cmd
}

func newBridgeFeishuPreviewCmd(homeOverride *string) *cobra.Command {
	var (
		instanceKey string
		openID      string
		stress      bool
		noProcess   bool
	)
	cmd := &cobra.Command{
		Use:   "preview",
		Short: "Send a live streaming Schema 2.0 trace card demo to verify Feishu rendering",
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := fsroot.ResolveHome(*homeOverride)
			if err != nil {
				return err
			}
			cfg, err := feishu.LoadInstanceConfig(home.Path, instanceKey)
			if err != nil {
				return err
			}
			targetOpenID := strings.TrimSpace(openID)
			if targetOpenID == "" {
				targetOpenID = cfg.OwnerOpenID
			}
			if targetOpenID == "" {
				return errors.New("target --open-id is required when owner_open_id is not set in config.toml")
			}
			p, err := feishu.NewPlugin(cfg, slog.Default())
			if err != nil {
				return err
			}
			var msgID string
			switch {
			case noProcess:
				msgID, err = p.SendDirectResultPreview(cmd.Context(), targetOpenID)
			case stress:
				msgID, err = p.SendStressPreviewCard(cmd.Context(), targetOpenID)
			default:
				msgID, err = p.SendPreviewCard(cmd.Context(), targetOpenID)
			}
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Preview card sent (message_id=%s)\n", msgID)
			return err
		},
	}
	cmd.Flags().StringVar(&instanceKey, "instance", feishu.DefaultInstanceKey, "Unique instance key under $ALEX_HOME/bridges/feishu/<instance>")
	cmd.Flags().StringVar(&openID, "open-id", "", "Target user open_id (defaults to owner_open_id from config.toml)")
	cmd.Flags().BoolVar(&stress, "stress", false, "Replay a 6-phase, 24-tool + 6-thinking stress test card")
	cmd.Flags().BoolVar(&noProcess, "no-process", false, "Preview direct final-result mode (no thinking/tool process card)")
	return cmd
}
