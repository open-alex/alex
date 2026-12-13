package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
)

// HubFileConfig defines optional settings loaded from $ALEX_HOME/hubs/<hub_id>/config.toml.
// Explicitly supplied CLI flags always take precedence over config.toml values.
type HubFileConfig struct {
	Listen           string               `toml:"listen"`
	PublicWebURL     string               `toml:"public_web_url"`
	SecureCookie     *bool                `toml:"secure_cookie"`
	MetricsToken     string               `toml:"metrics_token"`
	TrustedProxies   []string             `toml:"trusted_proxies"`
	AllowStdioMCP    *bool                `toml:"allow_stdio_mcp"`
	MaxRunCostUSD    *float64             `toml:"max_run_cost_usd"`
	MaxMatterCostUSD *float64             `toml:"max_matter_cost_usd"`
	MaxDailyCostUSD  *float64             `toml:"max_daily_cost_usd"`
	Triage           *domain.TriageConfig `toml:"triage,omitempty"`
	Media            *domain.MediaConfig  `toml:"media,omitempty"`
}

type hubSettingsPersister struct {
	hubRoot *fsroot.HubRoot
}

func (p hubSettingsPersister) SaveRuntimeSettings(publicWebURL string, maxRun, maxMatter, maxDaily float64) error {
	if p.hubRoot == nil || p.hubRoot.Root == nil {
		return nil
	}
	cfg, _, err := loadHubFileConfig(p.hubRoot)
	if err != nil {
		return err
	}
	cfg.PublicWebURL = strings.TrimRight(strings.TrimSpace(publicWebURL), "/")
	cfg.MaxRunCostUSD = &maxRun
	cfg.MaxMatterCostUSD = &maxMatter
	cfg.MaxDailyCostUSD = &maxDaily
	raw, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("hub.marshal_config.toml: %w", err)
	}
	return p.hubRoot.WriteAtomic("config.toml", raw, 0o600)
}

func (p hubSettingsPersister) SaveTriageConfig(triageCfg domain.TriageConfig) error {
	if p.hubRoot == nil || p.hubRoot.Root == nil {
		return nil
	}
	cfg, _, err := loadHubFileConfig(p.hubRoot)
	if err != nil {
		return err
	}
	cp := triageCfg
	cfg.Triage = &cp
	raw, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("hub.marshal_config.toml: %w", err)
	}
	return p.hubRoot.WriteAtomic("config.toml", raw, 0o600)
}

func (p hubSettingsPersister) SaveMediaConfig(mediaCfg domain.MediaConfig) error {
	if p.hubRoot == nil || p.hubRoot.Root == nil {
		return nil
	}
	cfg, _, err := loadHubFileConfig(p.hubRoot)
	if err != nil {
		return err
	}
	cp := mediaCfg
	cfg.Media = &cp
	raw, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("hub.marshal_config.toml: %w", err)
	}
	return p.hubRoot.WriteAtomic("config.toml", raw, 0o600)
}

func loadHubFileConfig(hubRoot *fsroot.HubRoot) (HubFileConfig, bool, error) {
	if hubRoot == nil || hubRoot.Root == nil {
		return HubFileConfig{}, false, nil
	}
	raw, err := hubRoot.Root.ReadFile("config.toml")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return HubFileConfig{}, false, nil
		}
		return HubFileConfig{}, false, fmt.Errorf("hub.read_config: %w", err)
	}
	var cfg HubFileConfig
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return HubFileConfig{}, false, fmt.Errorf("hub.parse_config.toml: %w", err)
	}
	return cfg, true, nil
}

// createHubBackupArchive creates a consistent .tar.gz archive containing:
//   - db/alex.db (online SQLite VACUUM INTO snapshot)
//   - config.toml (if present)
//   - brain/ (Markdown + Git knowledge base)
//   - vault/ (encrypted secrets & key)
//   - blobs/published/ (published HTML pages)
//
// Strictly excludes runtime/, logs/, nodes/, and cache/.
func createHubBackupArchive(ctx context.Context, hubRoot *fsroot.HubRoot, st *sqlite.Store, destPath string, includeHistory bool) (retErr error) {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return fmt.Errorf("backup.mkdir: %w", err)
	}
	tmpDir, err := os.MkdirTemp("", "alex-backup-*")
	if err != nil {
		return fmt.Errorf("backup.mktemp: %w", err)
	}
	defer func() {
		if rmErr := os.RemoveAll(tmpDir); rmErr != nil && retErr == nil {
			retErr = rmErr
		}
	}()

	dbSnap := filepath.Join(tmpDir, "alex.db")
	if err := st.BackupTo(ctx, dbSnap); err != nil {
		return err
	}

	// Never truncate a pre-existing .tmp file or follow a link at that name.
	f, err := os.CreateTemp(filepath.Dir(destPath), ".alex-backup-*.tmp")
	if err != nil {
		return fmt.Errorf("backup.open_archive: %w", err)
	}
	tmpArchive := f.Name()
	closed := false
	defer func() {
		if !closed {
			retErr = errors.Join(retErr, f.Close())
		}
		if retErr != nil {
			if rmErr := os.Remove(tmpArchive); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				retErr = errors.Join(retErr, rmErr)
			}
		}
	}()

	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)

	if err := addFileToTar(tw, dbSnap, "db/alex.db"); err != nil {
		return errors.Join(err, tw.Close(), gz.Close())
	}

	rootFS := hubRoot.Root.FS()
	includePaths := []string{"config.toml", "brain", "vault", "blobs/published"}
	if includeHistory {
		includePaths = append(includePaths, "blobs/artifacts", "blobs/transcripts")
	}
	for _, rel := range includePaths {
		if err := addRootPathToTar(tw, rootFS, rel); err != nil {
			return errors.Join(err, tw.Close(), gz.Close())
		}
	}

	if err := tw.Close(); err != nil {
		return errors.Join(fmt.Errorf("backup.tar_close: %w", err), gz.Close())
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("backup.gzip_close: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("backup.fsync: %w", err)
	}
	closed = true
	if err := f.Close(); err != nil {
		return fmt.Errorf("backup.close: %w", err)
	}
	if err := os.Link(tmpArchive, destPath); err != nil {
		return fmt.Errorf("backup.publish: %w", err)
	}
	if err := os.Remove(tmpArchive); err != nil {
		return fmt.Errorf("backup.cleanup: %w", err)
	}
	return nil
}

func addFileToTar(tw *tar.Writer, diskPath, archiveName string) (retErr error) {
	info, err := os.Stat(diskPath)
	if err != nil {
		return err
	}
	hdr := &tar.Header{
		Name:    filepath.ToSlash(archiveName),
		Mode:    0o600,
		Size:    info.Size(),
		ModTime: info.ModTime().UTC(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	f, err := os.Open(diskPath)
	if err != nil {
		return err
	}
	defer func() {
		if cErr := f.Close(); cErr != nil && retErr == nil {
			retErr = cErr
		}
	}()
	_, err = io.Copy(tw, f)
	return err
}

func addRootPathToTar(tw *tar.Writer, rootFS fs.FS, rel string) error {
	if _, err := fs.Stat(rootFS, rel); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return fs.WalkDir(rootFS, rel, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		modTime := info.ModTime().UTC()
		if modTime.IsZero() {
			modTime = time.Now().UTC()
		}
		hdr := &tar.Header{
			Name:    strings.TrimPrefix(filepath.ToSlash(p), "./"),
			Mode:    int64(info.Mode().Perm()),
			Size:    info.Size(),
			ModTime: modTime,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		// Cap reads at the recorded size even if a live transcript grows.
		file, err := rootFS.Open(p)
		if err != nil {
			return err
		}
		_, copyErr := io.CopyN(tw, file, info.Size())
		return errors.Join(copyErr, file.Close())
	})
}
