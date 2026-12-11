package driver

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// BuildDriver instantiates a HarnessDriver from a declarative InstanceProfile.
func BuildDriver(profile InstanceProfile, wrap ExecWrapper) (HarnessDriver, error) {
	switch profile.Kind {
	case "claude-code":
		return NewClaudeDriver(profile, wrap), nil
	case "codex":
		return NewCodexDriver(profile, wrap), nil
	case "agy":
		return NewAGYDriver(profile, wrap), nil
	case "acp":
		return NewACPDriver(profile, wrap), nil
	case "mock":
		return NewMockDriver(4, 150*time.Millisecond), nil
	default:
		return nil, fmt.Errorf("unknown driver kind %q for instance %q", profile.Kind, profile.ID)
	}
}

// DefaultProfiles returns the built-in multi-instance profile set (claude-code, codex, agy, mock).
// AvailableModels are intentionally omitted for real CLIs so each Node probes its own local configuration.
func DefaultProfiles() []InstanceProfile {
	return []InstanceProfile{
		{
			ID:               "claude-code",
			Kind:             "claude-code",
			Binary:           "claude",
			PermissionMode:   PermissionAuto,
			SupportedEfforts: []string{"low", "medium", "high", "xhigh", "max"},
			DefaultEffort:    "medium",
		},
		{
			ID:               "codex",
			Kind:             "codex",
			Binary:           "codex",
			PermissionMode:   PermissionAuto,
			SupportedEfforts: []string{"low", "medium", "high", "xhigh"},
			DefaultEffort:    "medium",
		},
		{
			ID:               "agy",
			Kind:             "agy",
			Binary:           "agy",
			PermissionMode:   PermissionAuto,
			SupportedEfforts: []string{"low", "medium", "high", "xhigh", "max"},
			DefaultEffort:    "medium",
		},
		{
			ID:               "mock",
			Kind:             "mock",
			DefaultModel:     "mock-sim",
			AvailableModels:  []string{"mock-sim", "mock-fast"},
			SupportedEfforts: []string{"low", "medium", "high"},
			DefaultEffort:    "medium",
		},
	}
}

// isLegacyStubModels reports whether a node.toml available_models slice is merely the legacy
// auto-generated DefaultProfiles stub written by older `alex node init` versions.
// Treating that exact stub as unset lets existing nodes seamlessly switch to real local probing on upgrade
// while preserving any genuinely customized available_models list.
func isLegacyStubModels(kind string, models []string) bool {
	switch kind {
	case "claude-code":
		return slices.Equal(models, []string{"sonnet", "opus", "haiku", "claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5"})
	case "codex":
		return slices.Equal(models, []string{"gpt-5.4", "gpt-5.3-codex", "gpt-5.2-codex", "o3"})
	default:
		return false
	}
}

// DefaultDescriptorForProfile builds a domain.HarnessDescriptor using explicit node.toml models
// when configured, or probing the node's real local CLI configuration/binary otherwise.
// Never fabricates static cross-node model lists for real CLIs when probing finds none.
func DefaultDescriptorForProfile(ctx context.Context, p InstanceProfile) domain.HarnessDescriptor {
	models := slices.Clone(p.AvailableModels)
	if isLegacyStubModels(p.Kind, models) {
		models = nil
	}
	efforts := slices.Clone(p.SupportedEfforts)
	defaultModel := strings.TrimSpace(p.DefaultModel)
	defaultEffort := strings.TrimSpace(p.DefaultEffort)
	modelsProbed := len(models) > 0
	probeSource := ""
	if modelsProbed {
		probeSource = "node.toml"
	}

	switch p.Kind {
	case "claude-code":
		if !modelsProbed || defaultModel == "" {
			probed := probeClaudeModels(p.Env)
			if !modelsProbed && probed.Probed {
				models = probed.Models
				modelsProbed = true
				probeSource = probed.Source
			}
			if defaultModel == "" && probed.DefaultModel != "" {
				defaultModel = probed.DefaultModel
			}
		}
		if len(efforts) == 0 {
			efforts = []string{"low", "medium", "high", "xhigh", "max"}
		}
		if defaultEffort == "" {
			defaultEffort = "medium"
		}
	case "codex":
		if !modelsProbed || defaultModel == "" {
			probed := probeCodexModels(p.Env)
			if !modelsProbed && probed.Probed {
				models = probed.Models
				modelsProbed = true
				probeSource = probed.Source
			}
			if defaultModel == "" && probed.DefaultModel != "" {
				defaultModel = probed.DefaultModel
			}
			if defaultEffort == "" && probed.DefaultEffort != "" {
				defaultEffort = probed.DefaultEffort
			}
		}
		if len(efforts) == 0 {
			efforts = []string{"low", "medium", "high", "xhigh"}
		}
		if defaultEffort == "" {
			defaultEffort = "medium"
		}
	case "agy":
		if !modelsProbed && p.Binary != "" {
			if probed := probeAGYModels(ctx, p.Binary, p.Env); len(probed) > 0 {
				models = probed
				modelsProbed = true
				probeSource = "agy models"
			}
		}
		if len(efforts) == 0 {
			efforts = []string{"low", "medium", "high", "xhigh", "max"}
		}
		if defaultEffort == "" {
			defaultEffort = "medium"
		}
	case "mock":
		if len(models) == 0 {
			models = []string{"mock-sim", "mock-fast"}
		}
		modelsProbed = true
		if probeSource == "" {
			probeSource = "mock"
		}
		if len(efforts) == 0 {
			efforts = []string{"low", "medium", "high"}
		}
		if defaultModel == "" {
			defaultModel = "mock-sim"
		}
		if defaultEffort == "" {
			defaultEffort = "medium"
		}
	}

	return domain.HarnessDescriptor{
		ID:               p.ID,
		Kind:             p.Kind,
		DefaultModel:     defaultModel,
		AvailableModels:  models,
		SupportedEfforts: efforts,
		DefaultEffort:    defaultEffort,
		ModelsProbed:     modelsProbed,
		ProbeSource:      probeSource,
	}
}

func probeAGYModels(ctx context.Context, binary string, env map[string]string) []string {
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, binary, "models")
	cmd.Env = mergeEnv(os.Environ(), env)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var models []string
	seen := make(map[string]struct{})
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.Contains(line, "\t") {
			continue
		}
		id, _, _ := strings.Cut(line, "\t")
		id = strings.TrimSpace(id)
		if id == "" || domain.ValidateModelName(id) != nil {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, id)
	}
	return models
}

// DiscoverAvailable resolves binaries across PATH + extraPaths (surviving non-login SSH),
// probes each profile, and returns both live drivers and their advertised capability descriptors.
func DiscoverAvailable(ctx context.Context, profiles []InstanceProfile, extraPaths []string, wrap ExecWrapper) (map[string]HarnessDriver, []domain.HarnessDescriptor) {
	out := make(map[string]HarnessDriver, len(profiles))
	descriptors := make([]domain.HarnessDescriptor, 0, len(profiles))
	augPATH := AugmentedPath(os.Getenv("PATH"), extraPaths)

	for _, p := range profiles {
		if p.Kind != "mock" {
			resolved, err := ResolveBinary(p.Binary, extraPaths)
			if err != nil {
				continue
			}
			p.Binary = resolved
			env := make(map[string]string, len(p.Env)+1)
			maps.Copy(env, p.Env)
			if _, hasPath := env["PATH"]; !hasPath {
				env["PATH"] = AugmentedPath(augPATH, []string{filepath.Dir(resolved)})
			}
			p.Env = env
		}
		drv, err := BuildDriver(p, wrap)
		if err != nil {
			continue
		}
		if p.Kind == "mock" {
			out[p.ID] = drv
			descriptors = append(descriptors, DefaultDescriptorForProfile(ctx, p))
			continue
		}
		if res, err := drv.Probe(ctx); err == nil && res.Available {
			out[p.ID] = drv
			descriptors = append(descriptors, DefaultDescriptorForProfile(ctx, p))
		}
	}
	return out, descriptors
}

// DiscoverAvailableDrivers returns all locally available drivers (always keeping mock).
func DiscoverAvailableDrivers(ctx context.Context, profiles []InstanceProfile, extraPaths []string, wrap ExecWrapper) map[string]HarnessDriver {
	drivers, _ := DiscoverAvailable(ctx, profiles, extraPaths, wrap)
	return drivers
}
