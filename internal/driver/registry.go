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
func DefaultProfiles() []InstanceProfile {
	return []InstanceProfile{
		{
			ID:               "claude-code",
			Kind:             "claude-code",
			Binary:           "claude",
			PermissionMode:   PermissionAuto,
			AvailableModels:  []string{"sonnet", "opus", "haiku", "claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5"},
			SupportedEfforts: []string{"low", "medium", "high", "xhigh", "max"},
			DefaultEffort:    "medium",
		},
		{
			ID:               "codex",
			Kind:             "codex",
			Binary:           "codex",
			PermissionMode:   PermissionAuto,
			AvailableModels:  []string{"gpt-5.4", "gpt-5.3-codex", "gpt-5.2-codex", "o3"},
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

// DefaultDescriptorForProfile builds a domain.HarnessDescriptor, filling sensible vendor defaults
// when the user's node.toml omitted model/effort lists.
func DefaultDescriptorForProfile(ctx context.Context, p InstanceProfile) domain.HarnessDescriptor {
	models := slices.Clone(p.AvailableModels)
	efforts := slices.Clone(p.SupportedEfforts)
	defaultModel := p.DefaultModel
	defaultEffort := p.DefaultEffort

	switch p.Kind {
	case "claude-code":
		if len(models) == 0 {
			models = []string{"sonnet", "opus", "haiku", "claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5"}
		}
		if len(efforts) == 0 {
			efforts = []string{"low", "medium", "high", "xhigh", "max"}
		}
		if defaultEffort == "" {
			defaultEffort = "medium"
		}
	case "codex":
		if len(models) == 0 {
			models = []string{"gpt-5.4", "gpt-5.3-codex", "gpt-5.2-codex", "o3"}
		}
		if len(efforts) == 0 {
			efforts = []string{"low", "medium", "high", "xhigh"}
		}
		if defaultEffort == "" {
			defaultEffort = "medium"
		}
	case "agy":
		if len(models) == 0 && p.Binary != "" {
			models = probeAGYModels(ctx, p.Binary, p.Env)
		}
		if len(models) == 0 {
			models = []string{"gemini-2.5-pro", "gemini-2.5-flash"}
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
