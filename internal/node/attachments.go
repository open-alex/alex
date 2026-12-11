package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
)

const (
	attachmentFetchTimeout  = 45 * time.Second
	maxSingleStagedBytes    = 512 * 1024 * 1024
	attachmentsSubdirName   = "attachments"
	stagedAttachmentDirMode = 0o700
	stagedAttachmentMode    = 0o400
)

func deriveHubHTTPBaseURL(hubWSURL string) string {
	u, err := url.Parse(strings.TrimSpace(hubWSURL))
	if err != nil || u.Host == "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "wss", "https":
		u.Scheme = "https"
	default:
		u.Scheme = "http"
	}
	u.Path = ""
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/")
}

func stageRunAttachments(
	ctx context.Context,
	hubWSURL, runID, mcpToken, runDir string,
	specs []*nodepb.RunAttachmentSpec,
) ([]driver.StagedAttachment, string, error) {
	if len(specs) == 0 {
		return nil, "", nil
	}
	baseURL := deriveHubHTTPBaseURL(hubWSURL)
	if baseURL == "" {
		return nil, "", errors.New("cannot derive hub HTTP base URL for attachment download")
	}
	if strings.TrimSpace(mcpToken) == "" {
		return nil, "", errors.New("missing run token for attachment download")
	}
	if strings.TrimSpace(runDir) == "" {
		return nil, "", errors.New("run staging directory is unavailable")
	}
	attRoot := filepath.Join(runDir, attachmentsSubdirName)
	if err := os.MkdirAll(attRoot, stagedAttachmentDirMode); err != nil {
		return nil, "", fmt.Errorf("mkdir attachments dir: %w", err)
	}
	absRoot, err := filepath.Abs(attRoot)
	if err != nil {
		return nil, "", err
	}
	client := &http.Client{Timeout: attachmentFetchTimeout}
	staged := make([]driver.StagedAttachment, 0, len(specs))

	for i, sp := range specs {
		aid := strings.TrimSpace(sp.GetArtifactId())
		if aid == "" {
			return nil, "", fmt.Errorf("attachment[%d] missing artifact_id", i)
		}
		relClean := path.Clean(strings.ReplaceAll(strings.TrimSpace(sp.GetRelName()), "\\", "/"))
		if relClean == "" || relClean == "." || relClean == ".." || strings.HasPrefix(relClean, "/") || strings.HasPrefix(relClean, "../") {
			relClean = fmt.Sprintf("%02d-%s", i+1, domain.SanitizeAttachmentFilename(sp.GetName(), "attachment.bin"))
		}
		dest := filepath.Join(absRoot, filepath.FromSlash(relClean))
		absDest, aErr := filepath.Abs(dest)
		if aErr != nil || !strings.HasPrefix(absDest, absRoot+string(filepath.Separator)) {
			return nil, "", fmt.Errorf("attachment[%d] rel_name escapes staging directory: %q", i, sp.GetRelName())
		}
		if mkErr := os.MkdirAll(filepath.Dir(absDest), stagedAttachmentDirMode); mkErr != nil {
			return nil, "", fmt.Errorf("mkdir attachment parent: %w", mkErr)
		}

		dlURL := fmt.Sprintf("%s/api/v1/runs/%s/artifacts/%s", baseURL, url.PathEscape(runID), url.PathEscape(aid))
		req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
		if rErr != nil {
			return nil, "", rErr
		}
		req.Header.Set("Authorization", "Bearer "+mcpToken)
		resp, dErr := client.Do(req)
		if dErr != nil {
			return nil, "", fmt.Errorf("download attachment %s: %w", aid, dErr)
		}
		written, gotSHA, cErr := writeVerifiedStagedFile(resp, absDest, sp.GetSizeBytes())
		_ = resp.Body.Close() //nolint:errcheck // ensure HTTP body closed even if helper returns early
		if cErr != nil {
			return nil, "", fmt.Errorf("stage attachment %s (%s): %w", aid, sp.GetName(), cErr)
		}
		if wantSHA := strings.ToLower(strings.TrimSpace(sp.GetSha256())); wantSHA != "" && gotSHA != wantSHA {
			return nil, "", fmt.Errorf("attachment %s sha256 mismatch (want %s, got %s)", aid, wantSHA, gotSHA)
		}
		staged = append(staged, driver.StagedAttachment{
			ArtifactID:       aid,
			Kind:             sp.GetKind(),
			Name:             sp.GetName(),
			MediaType:        sp.GetMediaType(),
			SizeBytes:        written,
			Path:             absDest,
			DurationMS:       sp.GetDurationMs(),
			TranscriptStatus: sp.GetTranscriptStatus(),
			TranscriptText:   sp.GetTranscriptText(),
			IsDerivedFrame:   sp.GetIsDerivedFrame(),
			ParentArtifactID: sp.GetParentArtifactId(),
		})
	}
	return staged, absRoot, nil
}

func writeVerifiedStagedFile(resp *http.Response, destPath string, expectedSize int64) (int64, string, error) {
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // close response body after streaming copy
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512)) //nolint:errcheck // best-effort diagnostic body read
		return 0, "", fmt.Errorf("hub returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	limit := int64(maxSingleStagedBytes)
	if expectedSize > 0 && expectedSize < limit {
		limit = expectedSize
	}
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, "", err
	}
	hasher := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(resp.Body, limit+1))
	closeErr := f.Close()
	if copyErr != nil {
		return 0, "", errors.Join(copyErr, closeErr, os.Remove(destPath))
	}
	if closeErr != nil {
		return 0, "", errors.Join(closeErr, os.Remove(destPath))
	}
	if n > limit {
		return 0, "", errors.Join(fmt.Errorf("payload exceeds expected cap of %d bytes", limit), os.Remove(destPath))
	}
	if chErr := os.Chmod(destPath, stagedAttachmentMode); chErr != nil {
		return 0, "", errors.Join(chErr, os.Remove(destPath))
	}
	return n, hex.EncodeToString(hasher.Sum(nil)), nil
}
