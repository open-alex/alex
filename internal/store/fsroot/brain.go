package fsroot

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

var validBrainCategories = []string{"knowledge", "adrs", "postmortems", "projects", "repos", "skills", "agents", "masks", "me", "archive", "synced"}

// BrainStore implements domain.BrainStore on top of $ALEX_HOME/hubs/<hub_id>/brain/
// using os.Root containment, per-tenant physical partitioning, atomic writes, YAML frontmatter,
// and automatic Git commits.
type BrainStore struct {
	hubRoot  *HubRoot
	gitSem   chan struct{} // cap-1 semaphore serializing brain/.git index operations with ctx awareness
	onWrite  func(ctx context.Context, scope domain.AuthScope, doc domain.BrainDoc)
	onDelete func(ctx context.Context, scope domain.AuthScope, docPath string)
}

// NewBrainStore constructs a BrainStore backed by hubRoot.
func NewBrainStore(hubRoot *HubRoot) *BrainStore {
	return &BrainStore{
		hubRoot: hubRoot,
		gitSem:  make(chan struct{}, 1),
	}
}

// SetOnWriteHook registers an optional observer invoked after each successful Brain document write
// (e.g. to incrementally refresh the derived SAG2 search index).
func (b *BrainStore) SetOnWriteHook(fn func(ctx context.Context, scope domain.AuthScope, doc domain.BrainDoc)) {
	b.onWrite = fn
}

// SetOnDeleteHook registers an optional observer invoked after each successful Brain document deletion
// (e.g. to purge derived SAG2 FTS/graph index chunks).
func (b *BrainStore) SetOnDeleteHook(fn func(ctx context.Context, scope domain.AuthScope, docPath string)) {
	b.onDelete = fn
}

func validateBrainTenant(scope domain.AuthScope) (string, error) {
	if err := ValidateSegment(scope.TenantID); err != nil {
		return "", fmt.Errorf("brain: valid tenant_id required: %w", domain.ErrInvalidInput)
	}
	return scope.TenantID, nil
}

func validateBrainVisibility(vis domain.Visibility) error {
	switch vis {
	case domain.VisibilityPrivate, domain.VisibilitySpace, domain.VisibilityExternalSafe:
		return nil
	default:
		return fmt.Errorf("invalid visibility %q: %w", vis, domain.ErrInvalidInput)
	}
}

// WriteDoc persists a Markdown document under brain/tenants/<tenant_id>/ with frontmatter and commits it to brain/.git.
func (b *BrainStore) WriteDoc(ctx context.Context, scope domain.AuthScope, doc domain.BrainDoc) (domain.BrainDoc, error) {
	if b == nil || b.hubRoot == nil || b.hubRoot.Root == nil {
		return domain.BrainDoc{}, fmt.Errorf("brain.write: hub root unavailable")
	}
	tenantID, err := validateBrainTenant(scope)
	if err != nil {
		return domain.BrainDoc{}, err
	}
	if strings.TrimSpace(doc.Title) == "" {
		return domain.BrainDoc{}, fmt.Errorf("title required: %w", domain.ErrInvalidInput)
	}
	if doc.SpaceID == "" {
		doc.SpaceID = domain.DefaultSpaceID
	}
	if doc.Category == "" {
		doc.Category = "knowledge"
	}
	if !slices.Contains(validBrainCategories, doc.Category) {
		return domain.BrainDoc{}, fmt.Errorf("invalid category %q: %w", doc.Category, domain.ErrInvalidInput)
	}
	if doc.Visibility == "" {
		doc.Visibility = domain.VisibilitySpace
	}
	if err := validateBrainVisibility(doc.Visibility); err != nil {
		return domain.BrainDoc{}, err
	}
	slug := sanitizeSlug(doc.Slug)
	if slug == "" {
		slug = sanitizeSlug(doc.Title)
	}
	if err := ValidateSegment(doc.SpaceID); err != nil || strings.ContainsAny(doc.SpaceID, "\r\n") {
		return domain.BrainDoc{}, fmt.Errorf("invalid space_id: %w", domain.ErrInvalidInput)
	}
	if err := ValidateSegment(slug); err != nil {
		return domain.BrainDoc{}, fmt.Errorf("invalid slug: %w", domain.ErrInvalidInput)
	}

	var relInTenant string
	switch {
	case doc.Category == "me":
		cleanPath := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(strings.TrimSpace(doc.Path), "/")))
		if cleanPath == "" || cleanPath == "." {
			cleanPath = "me/" + slug + ".md"
		}
		if cleanPath != domain.OwnerProfileBrainPath && cleanPath != domain.OwnerSuggestionsBrainPath {
			return domain.BrainDoc{}, fmt.Errorf("invalid me brain path %q: %w", doc.Path, domain.ErrInvalidInput)
		}
		relInTenant = filepath.FromSlash(cleanPath)
		slug = strings.TrimSuffix(filepath.Base(cleanPath), filepath.Ext(cleanPath))
	case doc.Category == "masks" && doc.Path != "":
		cleanPath := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(strings.TrimSpace(doc.Path), "/")))
		parts := strings.Split(cleanPath, "/")
		if len(parts) != 3 || parts[0] != "masks" || ValidateSegment(parts[1]) != nil || (parts[2] != "soul.md" && parts[2] != "agents.md") {
			return domain.BrainDoc{}, fmt.Errorf("invalid mask brain path %q: %w", doc.Path, domain.ErrInvalidInput)
		}
		relInTenant = filepath.Join("masks", parts[1], parts[2])
		slug = strings.TrimSuffix(parts[2], ".md")
	case doc.Category == "agents" && doc.Path != "":
		cleanPath := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(strings.TrimSpace(doc.Path), "/")))
		parts := strings.Split(cleanPath, "/")
		if len(parts) != 3 || parts[0] != "agents" || ValidateSegment(parts[1]) != nil || (parts[2] != "soul.md" && parts[2] != "MEMORY.md") {
			return domain.BrainDoc{}, fmt.Errorf("invalid agent brain path %q: %w", doc.Path, domain.ErrInvalidInput)
		}
		relInTenant = filepath.Join("agents", parts[1], parts[2])
		slug = strings.TrimSuffix(parts[2], ".md")
	case doc.Category == "repos" && doc.Path != "":
		cleanPath := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(strings.TrimSpace(doc.Path), "/")))
		parts := strings.Split(cleanPath, "/")
		if len(parts) != 5 || parts[0] != "spaces" || parts[1] != doc.SpaceID || parts[2] != "repos" || !strings.HasSuffix(parts[4], ".md") {
			return domain.BrainDoc{}, fmt.Errorf("invalid repos brain path %q (expected spaces/<space>/repos/<repo_slug>/<doc>.md): %w", doc.Path, domain.ErrInvalidInput)
		}
		if err := domain.ValidateEntitySlug(parts[3], "repo_slug"); err != nil {
			return domain.BrainDoc{}, fmt.Errorf("invalid repos brain repo_slug %q: %w", parts[3], domain.ErrInvalidInput)
		}
		fileStem := strings.TrimSuffix(parts[4], ".md")
		if ValidateSegment(fileStem) != nil {
			return domain.BrainDoc{}, fmt.Errorf("invalid repos brain filename %q: %w", parts[4], domain.ErrInvalidInput)
		}
		relInTenant = filepath.FromSlash(cleanPath)
		slug = parts[3] + "/" + fileStem
	case doc.Category == "synced" && doc.Path != "":
		cleanPath := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(strings.TrimSpace(doc.Path), "/")))
		parts := strings.Split(cleanPath, "/")
		if len(parts) < 4 || parts[0] != "spaces" || parts[1] != doc.SpaceID || parts[2] != "synced" || !strings.HasSuffix(parts[len(parts)-1], ".md") {
			return domain.BrainDoc{}, fmt.Errorf("invalid synced brain path %q: %w", doc.Path, domain.ErrInvalidInput)
		}
		for _, seg := range parts[3 : len(parts)-1] {
			if ValidateSegment(seg) != nil {
				return domain.BrainDoc{}, fmt.Errorf("invalid synced brain path segment %q: %w", seg, domain.ErrInvalidInput)
			}
		}
		fileStem := strings.TrimSuffix(parts[len(parts)-1], ".md")
		if ValidateSegment(fileStem) != nil {
			return domain.BrainDoc{}, fmt.Errorf("invalid synced brain filename %q: %w", parts[len(parts)-1], domain.ErrInvalidInput)
		}
		relInTenant = filepath.FromSlash(cleanPath)
		slug = fileStem
	case doc.SpaceID == "shared" && doc.Category == "skills":
		relInTenant = filepath.Join("shared", "skills", slug+".md")
	default:
		relInTenant = filepath.Join("spaces", doc.SpaceID, doc.Category, slug+".md")
	}
	relUnderBrain := filepath.Join("tenants", tenantID, relInTenant)

	now := time.Now().UTC()
	doc.Slug = slug
	doc.Path = filepath.ToSlash(relInTenant)
	doc.UpdatedAt = now

	raw := renderBrainMarkdown(doc)
	hubRelPath := filepath.Join("brain", relUnderBrain)
	if err := b.hubRoot.WriteAtomic(hubRelPath, []byte(raw), filePermPrivate); err != nil {
		return domain.BrainDoc{}, fmt.Errorf("brain.write_atomic(%s): %w", doc.Path, err)
	}
	if err := b.commitBrainFile(ctx, relUnderBrain, fmt.Sprintf("brain: update %s (%s)", doc.Path, sanitizeHeaderValue(doc.Title))); err != nil {
		slog.WarnContext(ctx, "brain git commit failed", "path", doc.Path, "err", err)
	}
	if b.onWrite != nil {
		b.onWrite(ctx, scope, doc)
	}
	return doc, nil
}

// ReadDoc reads one Markdown document under brain/tenants/<tenant_id>/ while strictly enforcing physical Visibility.
func (b *BrainStore) ReadDoc(_ context.Context, scope domain.AuthScope, relPath string, vis domain.Visibility) (domain.BrainDoc, error) {
	if b == nil || b.hubRoot == nil || b.hubRoot.Root == nil {
		return domain.BrainDoc{}, fmt.Errorf("brain.read: hub root unavailable")
	}
	tenantID, err := validateBrainTenant(scope)
	if err != nil {
		return domain.BrainDoc{}, err
	}
	clean := filepath.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(relPath)), "/"))
	if clean == "" || clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return domain.BrainDoc{}, fmt.Errorf("invalid brain path %q: %w", relPath, domain.ErrInvalidInput)
	}
	raw, err := b.hubRoot.Root.ReadFile(filepath.Join("brain", "tenants", tenantID, filepath.FromSlash(clean)))
	if err != nil {
		if os.IsNotExist(err) {
			return domain.BrainDoc{}, domain.ErrNotFound
		}
		return domain.BrainDoc{}, fmt.Errorf("brain.read(%s): %w", clean, err)
	}
	doc := parseBrainMarkdown(clean, string(raw))
	if !visibilityAllows(vis, doc.Visibility) {
		return domain.BrainDoc{}, fmt.Errorf("brain doc %q restricted under %s visibility: %w", clean, vis, domain.ErrForbidden)
	}
	return doc, nil
}

// DeleteDoc removes one Markdown document under brain/tenants/<tenant_id>/ via os.Root,
// commits the removal to brain/.git, and notifies any registered index cleanup hook.
func (b *BrainStore) DeleteDoc(ctx context.Context, scope domain.AuthScope, relPath string) error {
	if b == nil || b.hubRoot == nil || b.hubRoot.Root == nil {
		return fmt.Errorf("brain.delete: hub root unavailable")
	}
	tenantID, err := validateBrainTenant(scope)
	if err != nil {
		return err
	}
	clean := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(relPath)), "/")))
	if clean == "" || clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) || !strings.HasSuffix(strings.ToLower(clean), ".md") {
		return fmt.Errorf("invalid brain path %q: %w", relPath, domain.ErrInvalidInput)
	}
	if clean == domain.OwnerProfileBrainPath || clean == domain.OwnerSuggestionsBrainPath || strings.HasPrefix(clean, "masks/") {
		return fmt.Errorf("protected system brain doc %q cannot be forgotten: %w", clean, domain.ErrForbidden)
	}
	relUnderBrain := filepath.Join("tenants", tenantID, filepath.FromSlash(clean))
	relUnderHub := filepath.Join("brain", relUnderBrain)
	if err := b.hubRoot.Root.Remove(relUnderHub); err != nil {
		if os.IsNotExist(err) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("brain.delete(%s): %w", clean, err)
	}
	if err := b.commitBrainFile(ctx, relUnderBrain, "brain: forget "+clean); err != nil {
		slog.Warn("brain git delete commit failed", "path", clean, "err", err)
	}
	if b.onDelete != nil {
		b.onDelete(ctx, scope, clean)
	}
	return nil
}

// ListDocs enumerates Markdown documents under brain/tenants/<tenant_id>/ matching optional spaceID and Visibility.
func (b *BrainStore) ListDocs(_ context.Context, scope domain.AuthScope, spaceID string, vis domain.Visibility) ([]domain.BrainDoc, error) {
	if b == nil || b.hubRoot == nil || b.hubRoot.Root == nil {
		return nil, nil
	}
	tenantID, err := validateBrainTenant(scope)
	if err != nil {
		return nil, err
	}
	docs, err := b.walkDocs(tenantID, spaceID, vis)
	if err != nil {
		return nil, err
	}
	sort.Slice(docs, func(i, j int) bool {
		if !docs[i].UpdatedAt.Equal(docs[j].UpdatedAt) {
			return docs[i].UpdatedAt.After(docs[j].UpdatedAt)
		}
		return docs[i].Path < docs[j].Path
	})
	return docs, nil
}

// SearchDocs searches Markdown documents under brain/tenants/<tenant_id>/ with physical Visibility filtering.
func (b *BrainStore) SearchDocs(_ context.Context, scope domain.AuthScope, spaceID, query string, vis domain.Visibility, limit int) ([]domain.BrainSearchHit, error) {
	if b == nil || b.hubRoot == nil || b.hubRoot.Root == nil {
		return nil, nil
	}
	tenantID, err := validateBrainTenant(scope)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	docs, err := b.walkDocs(tenantID, spaceID, vis)
	if err != nil {
		return nil, err
	}
	terms := tokenizeQuery(query)
	hits := make([]domain.BrainSearchHit, 0, min(len(docs), limit))
	for _, d := range docs {
		score := scoreDoc(d, terms)
		if len(terms) > 0 && score == 0 {
			continue
		}
		hits = append(hits, domain.BrainSearchHit{
			Path:       d.Path,
			SpaceID:    d.SpaceID,
			Category:   d.Category,
			Title:      d.Title,
			Visibility: d.Visibility,
			Snippet:    extractSnippet(d.Body, terms),
			Score:      score,
			UpdatedAt:  d.UpdatedAt,
		})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].UpdatedAt.After(hits[j].UpdatedAt)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

func (b *BrainStore) walkDocs(tenantID, spaceID string, vis domain.Visibility) ([]domain.BrainDoc, error) {
	rootFS := b.hubRoot.Root.FS()
	tenantRoot := pathJoinSlash("brain", "tenants", tenantID)
	prefix := tenantRoot + "/"
	var docs []domain.BrainDoc
	err := fs.WalkDir(rootFS, tenantRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return nil
		}
		raw, err := fs.ReadFile(rootFS, p)
		if err != nil {
			return nil
		}
		rel := strings.TrimPrefix(p, prefix)
		doc := parseBrainMarkdown(rel, string(raw))
		if doc.UpdatedAt.IsZero() {
			if info, iErr := d.Info(); iErr == nil {
				doc.UpdatedAt = info.ModTime().UTC()
			}
		}
		if spaceID != "" && doc.SpaceID != spaceID && doc.SpaceID != "shared" {
			return nil
		}
		if !visibilityAllows(vis, doc.Visibility) {
			return nil
		}
		docs = append(docs, doc)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("brain.walk: %w", err)
	}
	return docs, nil
}

func pathJoinSlash(parts ...string) string {
	return strings.Join(parts, "/")
}

func (b *BrainStore) commitBrainFile(ctx context.Context, relUnderBrain, message string) error {
	brainDir := filepath.Join(b.hubRoot.BasePath, "brain")
	if _, err := exec.LookPath("git"); err != nil {
		return nil
	}
	// Serialize git index lock via ctx-aware cap-1 semaphore (never hold a sync.Mutex across exec I/O).
	select {
	case b.gitSem <- struct{}{}:
		defer func() { <-b.gitSem }()
	case <-ctx.Done():
		return ctx.Err()
	}

	if _, err := os.Stat(filepath.Join(brainDir, ".git")); err != nil {
		initCmd := exec.CommandContext(ctx, "git", "-C", brainDir, "init", "-b", "main")
		if out, initErr := initCmd.CombinedOutput(); initErr != nil {
			return fmt.Errorf("brain.git.init: %w (%s)", initErr, strings.TrimSpace(string(out)))
		}
	}
	addCmd := exec.CommandContext(ctx, "git", "-C", brainDir, "add", "-A", "--", relUnderBrain)
	if out, err := addCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("brain.git.add: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	commitCmd := exec.CommandContext(ctx, "git", "-C", brainDir,
		"-c", "user.name=Alex", "-c", "user.email=alex@local",
		"commit", "--allow-empty", "-m", message)
	if out, err := commitCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("brain.git.commit: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func visibilityAllows(caller, docVis domain.Visibility) bool {
	return domain.VisibilityAllows(caller, docVis)
}

func sanitizeHeaderValue(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func renderBrainMarkdown(doc domain.BrainDoc) string {
	var sb strings.Builder
	sb.WriteString("---\n")
	sb.WriteString("title: " + sanitizeHeaderValue(doc.Title) + "\n")
	sb.WriteString("space_id: " + sanitizeHeaderValue(doc.SpaceID) + "\n")
	sb.WriteString("category: " + sanitizeHeaderValue(doc.Category) + "\n")
	sb.WriteString("visibility: " + sanitizeHeaderValue(string(doc.Visibility)) + "\n")
	if v := sanitizeHeaderValue(doc.EntityID); v != "" {
		sb.WriteString("entity_id: " + v + "\n")
	}
	if v := sanitizeHeaderValue(doc.EntityType); v != "" {
		sb.WriteString("entity_type: " + v + "\n")
	}
	if v := sanitizeHeaderValue(doc.Revision); v != "" {
		sb.WriteString("revision: " + v + "\n")
	}
	if len(doc.Tags) > 0 {
		sb.WriteString("tags: [" + strings.Join(sanitizeHeaderList(doc.Tags), ", ") + "]\n")
	}
	if len(doc.Aliases) > 0 {
		sb.WriteString("aliases: [" + strings.Join(sanitizeHeaderList(doc.Aliases), ", ") + "]\n")
	}
	if len(doc.Relations) > 0 {
		sb.WriteString("relations:\n")
		for _, rel := range doc.Relations {
			rt := sanitizeHeaderValue(rel.Type)
			tg := sanitizeHeaderValue(rel.Target)
			if rt == "" || tg == "" {
				continue
			}
			sb.WriteString("  - type: " + rt + "\n")
			sb.WriteString("    target: " + tg + "\n")
			if src := sanitizeHeaderValue(rel.Source); src != "" {
				sb.WriteString("    source: " + src + "\n")
			}
			if rel.Confidence > 0 {
				sb.WriteString("    confidence: " + strconv.FormatFloat(rel.Confidence, 'f', 2, 64) + "\n")
			}
			if ev := sanitizeHeaderValue(rel.Evidence); ev != "" {
				sb.WriteString("    evidence: " + ev + "\n")
			}
		}
	}
	sb.WriteString("updated_at: " + doc.UpdatedAt.UTC().Format(time.RFC3339) + "\n")
	sb.WriteString("---\n\n")
	sb.WriteString(strings.TrimLeft(doc.Body, "\n"))
	if !strings.HasSuffix(doc.Body, "\n") {
		sb.WriteString("\n")
	}
	return sb.String()
}

func sanitizeHeaderList(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		v := strings.ReplaceAll(sanitizeHeaderValue(raw), ",", " ")
		v = strings.Trim(v, "[]\"'")
		if v == "" {
			continue
		}
		key := strings.ToLower(v)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, v)
	}
	return out
}

func parseInlineYAMLList(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	if strings.TrimSpace(trimmed) == "" {
		return nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		v := strings.Trim(strings.TrimSpace(p), `"'`)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func parseBrainMarkdown(relPath, content string) domain.BrainDoc {
	doc := domain.BrainDoc{
		Path:       filepath.ToSlash(relPath),
		Visibility: domain.VisibilitySpace,
		Body:       content,
	}
	// Derive defaults from canonical path layout: spaces/<space>/<category>/<slug>.md,
	// spaces/<space>/repos/<repo_slug>/<doc>.md, or shared/skills/<slug>.md.
	parts := strings.Split(filepath.ToSlash(relPath), "/")
	switch {
	case len(parts) == 5 && parts[0] == "spaces" && parts[2] == "repos":
		doc.SpaceID = parts[1]
		doc.Category = "repos"
		doc.Slug = parts[3] + "/" + strings.TrimSuffix(parts[4], ".md")
	case len(parts) >= 4 && parts[0] == "spaces":
		doc.SpaceID = parts[1]
		doc.Category = parts[2]
		doc.Slug = strings.TrimSuffix(parts[3], ".md")
	case len(parts) >= 3 && parts[0] == "shared":
		doc.SpaceID = "shared"
		doc.Category = parts[1]
		doc.Slug = strings.TrimSuffix(parts[2], ".md")
	}
	doc.Title = doc.Slug

	if !strings.HasPrefix(content, "---\n") {
		return doc
	}
	rest := content[4:]
	before, after, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return doc
	}
	header := before
	doc.Body = strings.TrimLeft(after, "\n")
	inRelations := false
	var currentRel *domain.BrainRelation
	flushRel := func() {
		if currentRel != nil && currentRel.Type != "" && currentRel.Target != "" {
			doc.Relations = append(doc.Relations, *currentRel)
		}
		currentRel = nil
	}
	for line := range strings.SplitSeq(header, "\n") {
		if inRelations {
			if strings.HasPrefix(line, "  -") || strings.HasPrefix(line, "- ") {
				flushRel()
				currentRel = &domain.BrainRelation{}
				item := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-"))
				if k, v, ok := strings.Cut(item, ":"); ok {
					applyBrainRelationField(currentRel, strings.TrimSpace(k), strings.TrimSpace(v))
				}
				continue
			}
			if (strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")) && currentRel != nil {
				if k, v, ok := strings.Cut(strings.TrimSpace(line), ":"); ok {
					applyBrainRelationField(currentRel, strings.TrimSpace(k), strings.TrimSpace(v))
				}
				continue
			}
			flushRel()
			inRelations = false
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		switch key {
		case "title":
			if val != "" {
				doc.Title = val
			}
		case "space_id":
			if val != "" {
				doc.SpaceID = val
			}
		case "category":
			if val != "" {
				doc.Category = val
			}
		case "visibility":
			if val != "" {
				doc.Visibility = domain.Visibility(val)
			}
		case "entity_id":
			doc.EntityID = val
		case "entity_type":
			doc.EntityType = val
		case "revision":
			doc.Revision = val
		case "tags":
			doc.Tags = parseInlineYAMLList(val)
		case "aliases":
			doc.Aliases = parseInlineYAMLList(val)
		case "relations":
			inRelations = true
		case "updated_at":
			if parsed, err := time.Parse(time.RFC3339, val); err == nil {
				doc.UpdatedAt = parsed
			}
		}
	}
	flushRel()
	return doc
}

func applyBrainRelationField(rel *domain.BrainRelation, key, val string) {
	val = strings.Trim(val, `"'`)
	switch key {
	case "type":
		rel.Type = val
	case "target":
		rel.Target = val
	case "source":
		rel.Source = val
	case "confidence":
		if f, err := strconv.ParseFloat(val, 64); err == nil {
			rel.Confidence = f
		}
	case "evidence":
		rel.Evidence = val
	}
}

func sanitizeSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var sb strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			sb.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_' || r == ' ' || r == '.':
			if !lastDash && sb.Len() > 0 {
				sb.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(sb.String(), "-")
}

func tokenizeQuery(q string) []string {
	var out []string
	for tok := range strings.FieldsSeq(strings.ToLower(q)) {
		if tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

func scoreDoc(d domain.BrainDoc, terms []string) int {
	if len(terms) == 0 {
		return 1
	}
	titleLow := strings.ToLower(d.Title)
	bodyLow := strings.ToLower(d.Body)
	pathLow := strings.ToLower(d.Path)
	score := 0
	for _, t := range terms {
		if strings.Contains(titleLow, t) {
			score += 5
		}
		if strings.Contains(pathLow, t) {
			score += 3
		}
		if c := strings.Count(bodyLow, t); c > 0 {
			score += min(c, 5)
		}
	}
	return score
}

func extractSnippet(body string, terms []string) string {
	clean := strings.TrimSpace(body)
	if clean == "" {
		return ""
	}
	low := strings.ToLower(clean)
	idx := -1
	for _, t := range terms {
		if pos := strings.Index(low, t); pos >= 0 && (idx < 0 || pos < idx) {
			idx = pos
		}
	}
	if idx < 0 {
		if len(clean) > 220 {
			return clean[:220] + "..."
		}
		return clean
	}
	start := max(idx-60, 0)
	end := min(idx+180, len(clean))
	snippet := strings.ReplaceAll(clean[start:end], "\n", " ")
	if start > 0 {
		snippet = "..." + snippet
	}
	if end < len(clean) {
		snippet += "..."
	}
	return snippet
}
