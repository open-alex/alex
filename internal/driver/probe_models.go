package driver

import (
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/open-alex/alex/internal/domain"
)

const maxProbeConfigBytes = 4 << 20 // 4 MiB guard against oversized local catalogs

type probedHarnessModels struct {
	DefaultModel  string
	DefaultEffort string
	Models        []string
	Probed        bool
	Source        string
}

func resolveEnvOrOS(env map[string]string, key string) string {
	if env != nil {
		if v := strings.TrimSpace(env[key]); v != "" {
			return v
		}
	}
	return strings.TrimSpace(os.Getenv(key))
}

func readFileBoundedInDir(dir, name string) (data []byte, retErr error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cErr := root.Close(); cErr != nil && retErr == nil {
			retErr = cErr
		}
	}()
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cErr := f.Close(); cErr != nil && retErr == nil {
			retErr = cErr
		}
	}()
	return io.ReadAll(io.LimitReader(f, maxProbeConfigBytes))
}

func appendValidUniqueModel(models []string, seen map[string]struct{}, raw string) []string {
	m := strings.TrimSpace(raw)
	if m == "" || domain.ValidateModelName(m) != nil {
		return models
	}
	if _, dup := seen[m]; dup {
		return models
	}
	seen[m] = struct{}{}
	return append(models, m)
}

type claudeSettingsFile struct {
	Model         string            `json:"model"`
	Env           map[string]string `json:"env"`
	ModelSettings map[string]any    `json:"modelSettings"`
	ModelPicker   struct {
		Options []struct {
			Model string `json:"model"`
		} `json:"options"`
	} `json:"modelPicker"`
}

// probeClaudeModels reads the node's local Claude Code settings.json (respecting CLAUDE_CONFIG_DIR)
// to discover the real default model and configured/gateway models without fabricating vendor defaults.
func probeClaudeModels(env map[string]string) probedHarnessModels {
	cfgDir := resolveEnvOrOS(env, "CLAUDE_CONFIG_DIR")
	if cfgDir == "" {
		home := resolveEnvOrOS(env, "HOME")
		if home == "" {
			var err error
			home, err = os.UserHomeDir()
			if err != nil || home == "" {
				return probedHarnessModels{}
			}
		}
		cfgDir = filepath.Join(home, ".claude")
	}
	raw, err := readFileBoundedInDir(cfgDir, "settings.json")
	if err != nil {
		return probedHarnessModels{}
	}
	var cfg claudeSettingsFile
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return probedHarnessModels{}
	}

	seen := make(map[string]struct{})
	var models []string
	defaultModel := strings.TrimSpace(cfg.Model)
	if defaultModel == "" && cfg.Env != nil {
		defaultModel = strings.TrimSpace(cfg.Env["ANTHROPIC_MODEL"])
	}
	if defaultModel != "" && domain.ValidateModelName(defaultModel) != nil {
		defaultModel = ""
	}
	models = appendValidUniqueModel(models, seen, defaultModel)

	if cfg.Env != nil {
		for _, k := range []string{
			"ANTHROPIC_MODEL",
			"ANTHROPIC_DEFAULT_OPUS_MODEL",
			"ANTHROPIC_DEFAULT_SONNET_MODEL",
			"ANTHROPIC_DEFAULT_HAIKU_MODEL",
		} {
			models = appendValidUniqueModel(models, seen, cfg.Env[k])
		}
	}
	for _, opt := range cfg.ModelPicker.Options {
		models = appendValidUniqueModel(models, seen, opt.Model)
	}
	for k := range cfg.ModelSettings {
		models = appendValidUniqueModel(models, seen, k)
	}
	if len(models) == 0 && defaultModel == "" {
		return probedHarnessModels{}
	}
	return probedHarnessModels{
		DefaultModel: defaultModel,
		Models:       models,
		Probed:       len(models) > 0,
		Source:       "settings.json",
	}
}

type codexConfigFile struct {
	Model                string `toml:"model"`
	ModelReasoningEffort string `toml:"model_reasoning_effort"`
	ModelCatalogJSON     string `toml:"model_catalog_json"`
	Profiles             map[string]struct {
		Model string `toml:"model"`
	} `toml:"profiles"`
}

type codexCatalogFile struct {
	Models []struct {
		Slug       string `json:"slug"`
		ID         string `json:"id"`
		Visibility string `json:"visibility"`
	} `json:"models"`
}

// probeCodexModels reads the node's local Codex config.toml (respecting CODEX_HOME) and any
// referenced model_catalog_json / models_cache.json to discover real available models on this node.
func probeCodexModels(env map[string]string) probedHarnessModels {
	codexDir := resolveEnvOrOS(env, "CODEX_HOME")
	if codexDir == "" {
		home := resolveEnvOrOS(env, "HOME")
		if home == "" {
			var err error
			home, err = os.UserHomeDir()
			if err != nil || home == "" {
				return probedHarnessModels{}
			}
		}
		codexDir = filepath.Join(home, ".codex")
	}

	seen := make(map[string]struct{})
	var (
		models        []string
		defaultModel  string
		defaultEffort string
		catalogPath   string
		sourceParts   []string
	)

	if rawCfg, err := readFileBoundedInDir(codexDir, "config.toml"); err == nil {
		var cfg codexConfigFile
		if uErr := toml.Unmarshal(rawCfg, &cfg); uErr == nil {
			sourceParts = append(sourceParts, "config.toml")
			if m := strings.TrimSpace(cfg.Model); m != "" && domain.ValidateModelName(m) == nil {
				defaultModel = m
				models = appendValidUniqueModel(models, seen, m)
			}
			if eff := strings.ToLower(strings.TrimSpace(cfg.ModelReasoningEffort)); eff != "" && domain.ValidateReasoningEffort(eff) == nil {
				defaultEffort = eff
			}
			for _, prof := range cfg.Profiles {
				models = appendValidUniqueModel(models, seen, prof.Model)
			}
			catalogPath = strings.TrimSpace(cfg.ModelCatalogJSON)
		}
	}

	loadCatalog := func(dir, file, label string) {
		rawCat, err := readFileBoundedInDir(dir, file)
		if err != nil {
			return
		}
		var cat codexCatalogFile
		if err := json.Unmarshal(rawCat, &cat); err != nil {
			return
		}
		added := 0
		for _, item := range cat.Models {
			if strings.EqualFold(strings.TrimSpace(item.Visibility), "hide") {
				continue
			}
			id := strings.TrimSpace(item.Slug)
			if id == "" {
				id = strings.TrimSpace(item.ID)
			}
			before := len(models)
			models = appendValidUniqueModel(models, seen, id)
			if len(models) > before {
				added++
			}
		}
		if added > 0 {
			sourceParts = append(sourceParts, label)
		}
	}

	if catalogPath != "" {
		if !filepath.IsAbs(catalogPath) {
			catalogPath = filepath.Join(codexDir, catalogPath)
		}
		loadCatalog(filepath.Dir(catalogPath), filepath.Base(catalogPath), filepath.Base(catalogPath))
	} else {
		loadCatalog(codexDir, "models_cache.json", "models_cache.json")
	}

	if len(models) == 0 && defaultModel == "" {
		return probedHarnessModels{}
	}
	return probedHarnessModels{
		DefaultModel:  defaultModel,
		DefaultEffort: defaultEffort,
		Models:        models,
		Probed:        len(models) > 0,
		Source:        strings.Join(sourceParts, " + "),
	}
}
