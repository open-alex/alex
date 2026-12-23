package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/version"
)

var (
	defaultCodexEfforts  = []string{"low", "medium", "high", "xhigh", "max"}
	defaultClaudeEfforts = []string{"low", "medium", "high", "xhigh", "max"}
	defaultAgyEfforts    = []string{"none", "low", "medium", "high", "xhigh", "max"}
	defaultFakeEfforts   = []string{"low", "medium", "high"}
)

// ListLimit is how long a CLI may take to list its models. "agy models" asks its
// servers and takes over four seconds on a busy machine.
const ListLimit = 12 * time.Second

// CatalogToCapabilities wraps a HarnessCatalog into NodeHarness.Capabilities["catalog"].
func CatalogToCapabilities(cat domain.HarnessCatalog) map[string]any {
	return map[string]any{"catalog": cat}
}

// NormalizeClaudeEffort maps canonical/Codex effort levels onto Claude CLI's supported values.
func NormalizeClaudeEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "", "default":
		return ""
	case "ultra", "persistent":
		return "max"
	case "low", "medium", "high", "xhigh", "max":
		return strings.ToLower(strings.TrimSpace(effort))
	default:
		return strings.ToLower(strings.TrimSpace(effort))
	}
}

// NormalizeAgyEffort maps canonical/Codex effort levels onto `agy` CLI's supported values.
func NormalizeAgyEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "", "default":
		return ""
	case "ultra", "persistent":
		return "max"
	case "none", "low", "medium", "high", "xhigh", "max":
		return strings.ToLower(strings.TrimSpace(effort))
	default:
		return strings.ToLower(strings.TrimSpace(effort))
	}
}

// ProbeHarnessCatalog discovers models and reasoning effort levels supported by a harness on this Node.
// Never reads or returns API keys, tokens, or secret env vars. A CLI that does
// not answer is reported with Stuck for its source.
func ProbeHarnessCatalog(ctx context.Context, kind domain.HarnessKind, binPath string) domain.HarnessCatalog {
	answers := make(chan bool, 1)
	listing, giveUp := context.WithCancel(ctx)
	defer giveUp()
	go func() {
		well := binPath == "" || Answers(ctx, binPath, StartLimit)
		if !well {
			giveUp()
		}
		answers <- well
	}()
	cat := probeCatalog(listing, kind, binPath)
	if !<-answers {
		cat.Source = Stuck
	}
	return cat
}

func probeCatalog(ctx context.Context, kind domain.HarnessKind, binPath string) domain.HarnessCatalog {
	now := time.Now().UTC().Format(time.RFC3339)
	switch kind {
	case domain.HarnessCodex:
		if binPath == "" {
			binPath = "codex"
		}
		cat := probeCodexCatalog(ctx, binPath)
		cat.UpdatedAt = now
		return cat
	case domain.HarnessCC:
		home, _ := os.UserHomeDir()
		settingsPath := filepath.Join(home, ".claude", "settings.json")
		cat := ProbeClaudeCatalogFromFile(settingsPath)
		cat.UpdatedAt = now
		return cat
	case domain.HarnessAgy:
		if binPath == "" {
			binPath = "agy"
		}
		cat := probeAgyCatalog(ctx, binPath)
		cat.UpdatedAt = now
		return cat
	case HarnessPi:
		cat := ProbePiCatalog()
		cat.UpdatedAt = now
		return cat
	case domain.HarnessFake:
		cat := ProbeFakeCatalog()
		cat.UpdatedAt = now
		return cat
	default:
		return domain.HarnessCatalog{
			SupportedEfforts: []string{"low", "medium", "high"},
			Source:           "default",
			UpdatedAt:        now,
		}
	}
}

func ProbeFakeCatalog() domain.HarnessCatalog {
	return domain.HarnessCatalog{
		DefaultModel:     "fake-default",
		DefaultEffort:    "medium",
		SupportedEfforts: append([]string(nil), defaultFakeEfforts...),
		Models: []domain.ModelOption{
			{ID: "fake-default", Label: "fake-default", Description: "Deterministic default model", IsDefault: true, DefaultEffort: "medium", SupportedEfforts: append([]string(nil), defaultFakeEfforts...)},
			{ID: "fake-fast", Label: "fake-fast", Description: "Fast test model", DefaultEffort: "low", SupportedEfforts: append([]string(nil), defaultFakeEfforts...)},
			{ID: "fake-pro", Label: "fake-pro", Description: "High-effort test model", DefaultEffort: "high", SupportedEfforts: append([]string(nil), defaultFakeEfforts...)},
		},
		Source: "builtin",
	}
}

// ProbeClaudeCatalogFromFile reads non-secret model and effort metadata from Claude settings.json.
func ProbeClaudeCatalogFromFile(settingsPath string) domain.HarnessCatalog {
	cat := domain.HarnessCatalog{
		SupportedEfforts: append([]string(nil), defaultClaudeEfforts...),
		Source:           "fallback",
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		cat.Models = fallbackClaudeModels("")
		return cat
	}
	var parsed struct {
		Model         string `json:"model"`
		EffortLevel   string `json:"effortLevel"`
		ModelSettings map[string]struct {
			EffortLevel string `json:"effortLevel"`
		} `json:"modelSettings"`
		ModelPicker struct {
			Options []struct {
				Model       string `json:"model"`
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"modelPicker"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		cat.Models = fallbackClaudeModels("")
		return cat
	}

	cat.Source = "claude_settings"
	cat.DefaultModel = strings.TrimSpace(parsed.Model)
	cat.DefaultEffort = NormalizeClaudeEffort(parsed.EffortLevel)
	if cat.DefaultEffort == "" && cat.DefaultModel != "" {
		if ms, ok := parsed.ModelSettings[cat.DefaultModel]; ok {
			cat.DefaultEffort = NormalizeClaudeEffort(ms.EffortLevel)
		}
	}

	seen := make(map[string]bool)
	for _, opt := range parsed.ModelPicker.Options {
		id := strings.TrimSpace(opt.Model)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		label := strings.TrimSpace(opt.Label)
		if label == "" {
			label = id
		}
		defEff := ""
		if ms, ok := parsed.ModelSettings[id]; ok {
			defEff = NormalizeClaudeEffort(ms.EffortLevel)
		}
		cat.Models = append(cat.Models, domain.ModelOption{
			ID:               id,
			Label:            label,
			Description:      strings.TrimSpace(opt.Description),
			IsDefault:        id == cat.DefaultModel,
			DefaultEffort:    defEff,
			SupportedEfforts: append([]string(nil), defaultClaudeEfforts...),
		})
	}
	if cat.DefaultModel != "" && !seen[cat.DefaultModel] {
		defEff := ""
		if ms, ok := parsed.ModelSettings[cat.DefaultModel]; ok {
			defEff = NormalizeClaudeEffort(ms.EffortLevel)
		}
		cat.Models = append([]domain.ModelOption{{
			ID:               cat.DefaultModel,
			Label:            cat.DefaultModel,
			IsDefault:        true,
			DefaultEffort:    defEff,
			SupportedEfforts: append([]string(nil), defaultClaudeEfforts...),
		}}, cat.Models...)
	}
	if len(cat.Models) == 0 {
		cat.Models = fallbackClaudeModels(cat.DefaultModel)
	}
	return cat
}

func fallbackClaudeModels(def string) []domain.ModelOption {
	aliases := []string{"opus", "sonnet", "haiku"}
	var out []domain.ModelOption
	seen := make(map[string]bool)
	if def != "" {
		seen[def] = true
		out = append(out, domain.ModelOption{
			ID:               def,
			Label:            def,
			IsDefault:        true,
			SupportedEfforts: append([]string(nil), defaultClaudeEfforts...),
		})
	}
	for _, a := range aliases {
		if seen[a] {
			continue
		}
		out = append(out, domain.ModelOption{
			ID:               a,
			Label:            a,
			SupportedEfforts: append([]string(nil), defaultClaudeEfforts...),
		})
	}
	return out
}

func probeCodexCatalog(ctx context.Context, binPath string) domain.HarnessCatalog {
	home, _ := os.UserHomeDir()
	cfgModel, cfgEffort := parseCodexConfigDefaults(filepath.Join(home, ".codex", "config.toml"))
	cat := domain.HarnessCatalog{
		DefaultModel:     cfgModel,
		DefaultEffort:    cfgEffort,
		SupportedEfforts: append([]string(nil), defaultCodexEfforts...),
		Source:           "codex_config_fallback",
	}

	probeCtx, cancel := context.WithTimeout(ctx, ListLimit)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, binPath, "app-server", "--stdio")
	StopWithTree(probeCtx, cmd) // the npm package starts the real program and leaves it the pipe
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return finishCodexFallback(cat)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return finishCodexFallback(cat)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return finishCodexFallback(cat)
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	writeMsg := func(v map[string]any) error {
		b, mErr := json.Marshal(v)
		if mErr != nil {
			return mErr
		}
		_, wErr := stdin.Write(append(b, '\n'))
		return wErr
	}

	if err := writeMsg(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"clientInfo":   map[string]any{"name": "alex-probe", "version": version.Version},
			"capabilities": map[string]any{"experimentalApi": true},
		},
	}); err != nil {
		return finishCodexFallback(cat)
	}
	if err := writeMsg(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	}); err != nil {
		return finishCodexFallback(cat)
	}
	if err := writeMsg(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "model/list",
		"params":  map[string]any{},
	}); err != nil {
		return finishCodexFallback(cat)
	}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	effortSeen := make(map[string]bool)
	var allEfforts []string
	var models []domain.ModelOption
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var resp struct {
			ID     *int `json:"id"`
			Result struct {
				Data []struct {
					Model                     string `json:"model"`
					DisplayName               string `json:"displayName"`
					Description               string `json:"description"`
					Hidden                    bool   `json:"hidden"`
					IsDefault                 bool   `json:"isDefault"`
					DefaultReasoningEffort    string `json:"defaultReasoningEffort"`
					SupportedReasoningEfforts []struct {
						ReasoningEffort string `json:"reasoningEffort"`
					} `json:"supportedReasoningEfforts"`
				} `json:"data"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			continue
		}
		if resp.ID == nil || *resp.ID != 2 {
			continue
		}
		for _, m := range resp.Result.Data {
			if m.Hidden || strings.TrimSpace(m.Model) == "" {
				continue
			}
			var effs []string
			for _, e := range m.SupportedReasoningEfforts {
				ev := strings.TrimSpace(e.ReasoningEffort)
				if ev == "" {
					continue
				}
				effs = append(effs, ev)
				if !effortSeen[ev] {
					effortSeen[ev] = true
					allEfforts = append(allEfforts, ev)
				}
			}
			label := strings.TrimSpace(m.DisplayName)
			if label == "" {
				label = m.Model
			}
			opt := domain.ModelOption{
				ID:               m.Model,
				Label:            label,
				Description:      strings.TrimSpace(m.Description),
				IsDefault:        m.IsDefault,
				DefaultEffort:    strings.TrimSpace(m.DefaultReasoningEffort),
				SupportedEfforts: effs,
			}
			if opt.IsDefault && cat.DefaultModel == "" {
				cat.DefaultModel = opt.ID
			}
			if opt.IsDefault && cat.DefaultEffort == "" && opt.DefaultEffort != "" {
				cat.DefaultEffort = opt.DefaultEffort
			}
			models = append(models, opt)
		}
		break
	}

	if len(models) > 0 {
		cat.Models = models
		cat.Source = "codex_model_list"
		if len(allEfforts) > 0 {
			cat.SupportedEfforts = allEfforts
		}
		return cat
	}
	return finishCodexFallback(cat)
}

func finishCodexFallback(cat domain.HarnessCatalog) domain.HarnessCatalog {
	if cat.DefaultModel != "" && len(cat.Models) == 0 {
		cat.Models = []domain.ModelOption{{
			ID:               cat.DefaultModel,
			Label:            cat.DefaultModel,
			IsDefault:        true,
			DefaultEffort:    cat.DefaultEffort,
			SupportedEfforts: append([]string(nil), defaultCodexEfforts...),
		}}
	}
	return cat
}

func parseCodexConfigDefaults(path string) (model, effort string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			// Stop before table sections so we only match top-level defaults.
			break
		}
		if strings.HasPrefix(trimmed, "model ") || strings.HasPrefix(trimmed, "model=") {
			if _, v, ok := strings.Cut(trimmed, "="); ok {
				model = strings.Trim(strings.TrimSpace(v), `"'`)
			}
		} else if strings.HasPrefix(trimmed, "model_reasoning_effort") {
			if _, v, ok := strings.Cut(trimmed, "="); ok {
				effort = strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
	}
	return model, effort
}

// ParseAgyModelsOutput parses TSV lines from `agy models` (id\tLabel).
func ParseAgyModelsOutput(raw string) domain.HarnessCatalog {
	cat := domain.HarnessCatalog{
		SupportedEfforts: append([]string(nil), defaultAgyEfforts...),
		Source:           "agy_models",
	}
	seen := make(map[string]bool)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Fetching ") {
			continue
		}
		id, label, ok := strings.Cut(line, "\t")
		id = strings.TrimSpace(id)
		if !ok || id == "" || strings.Contains(id, " ") || seen[id] {
			continue
		}
		seen[id] = true
		label = strings.TrimSpace(label)
		if label == "" {
			label = id
		}
		isDef := len(cat.Models) == 0
		if isDef {
			cat.DefaultModel = id
		}
		cat.Models = append(cat.Models, domain.ModelOption{
			ID:               id,
			Label:            label,
			IsDefault:        isDef,
			SupportedEfforts: append([]string(nil), defaultAgyEfforts...),
		})
	}
	if len(cat.Models) == 0 {
		cat.Source = "agy_fallback"
	}
	return cat
}

func probeAgyCatalog(ctx context.Context, binPath string) domain.HarnessCatalog {
	probeCtx, cancel := context.WithTimeout(ctx, ListLimit)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, binPath, "models")
	StopWithTree(probeCtx, cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		src := "agy_fallback"
		low := strings.ToLower(string(out))
		if strings.Contains(low, "sign in") || strings.Contains(low, "login") || strings.Contains(low, "authenticate") {
			src = "agy_needs_auth"
		}
		return domain.HarnessCatalog{
			SupportedEfforts: append([]string(nil), defaultAgyEfforts...),
			Source:           src,
		}
	}
	return ParseAgyModelsOutput(string(out))
}
