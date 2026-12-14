package domain

import (
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"
)

const (
	// MaxArtifactBytes bounds a single Hub-mediated cross-node transfer artifact (16 MiB).
	MaxArtifactBytes int64 = 16 * 1024 * 1024
	// MaxDelegationDepth caps async child Matter nesting to prevent cross-node spawn loops.
	MaxDelegationDepth = 3
	// RepoProfilerSourceChannel identifies system-managed read-only repository deep-profiling Matters.
	RepoProfilerSourceChannel = "system:repo_profiler"
)

// FormatRepoProfilerSourceRef encodes (repositoryID, repoSlug) into Matter.SourceRef.
func FormatRepoProfilerSourceRef(repoID, repoSlug string) string {
	return strings.TrimSpace(repoID) + ":" + strings.TrimSpace(repoSlug)
}

// ParseRepoProfilerSourceRef decodes Matter.SourceRef for a system:repo_profiler Matter.
func ParseRepoProfilerSourceRef(ref string) (repoID, repoSlug string, ok bool) {
	id, slug, found := strings.Cut(strings.TrimSpace(ref), ":")
	if !found || strings.TrimSpace(id) == "" || strings.TrimSpace(slug) == "" {
		return "", "", false
	}
	return strings.TrimSpace(id), strings.TrimSpace(slug), true
}

// ProjectStatus tracks whether a Project actively participates in Space Node upward expansion.
type ProjectStatus string

// ProjectStatus values control project lifecycle visibility and upward Node binding propagation.
const (
	ProjectStatusActive   ProjectStatus = "active"
	ProjectStatusArchived ProjectStatus = "archived"
)

// RepoVCSType distinguishes version-controlled Git repositories from plain node-pinned directories.
type RepoVCSType string

// RepoVCSType values supported on Repository.VCSType.
const (
	RepoVCSGit       RepoVCSType = "git"
	RepoVCSDirectory RepoVCSType = "directory"
)

// NodeCapability names optional WebSocket RPC capabilities advertised in NodeHello.
const (
	NodeCapWorkspaceReview    = "workspace_review"
	NodeCapFSBrowse           = "fs_browse"
	NodeCapRepoVerify         = "repo_verify"
	NodeCapDirMount           = "dir_mount"
	NodeCapInputAttachments   = "input_attachments"
	NodeCapRepoProfile        = "repo_profile"
	NodeCapUsageProbe         = "usage_probe"
	NodeCapUsageAccounting    = "usage_accounting"
	NodeCapWorktreeScope      = "worktree_scope"
	NodeCapPrincipalIsolation = "principal_isolation"
)

// ValidateRepoVCSType checks that raw is empty (auto-detect), "git", or "directory".
func ValidateRepoVCSType(raw string) error {
	switch RepoVCSType(strings.TrimSpace(raw)) {
	case "", RepoVCSGit, RepoVCSDirectory:
		return nil
	default:
		return fmt.Errorf("%w: invalid vcs_type %q", ErrInvalidInput, raw)
	}
}

// IsShareableGitRemote reports whether raw is a valid SSH/HTTP/HTTPS remote URL that another Node can clone.
// Empty strings and local file:// paths return false (decision M2.9D-2A).
func IsShareableGitRemote(raw string) bool {
	norm, err := NormalizeGitRemote(raw)
	return err == nil && norm != "" && !strings.HasPrefix(norm, "file://")
}

// RepoAllowsMultiNode reports whether a repository/directory may hold bindings on more than one Node.
func RepoAllowsMultiNode(vcsType, remoteURL string) bool {
	vt := strings.TrimSpace(vcsType)
	if vt == "" {
		vt = string(RepoVCSGit)
	}
	return vt == string(RepoVCSGit) && IsShareableGitRemote(remoteURL)
}

// RepoMountMode declares how a Node backs a Repository locally.
type RepoMountMode string

// RepoMountMode values distinguish Alex-managed bare mirrors from attached pre-existing checkouts.
const (
	RepoMountManaged  RepoMountMode = "managed"
	RepoMountAttached RepoMountMode = "attached"
)

// RepoAccessMode distinguishes read-only verification/mounting from writable isolated worktrees.
type RepoAccessMode string

// RepoAccessMode values gate scheduling verification requirements and Node workspace mounting.
const (
	RepoAccessReadOnly  RepoAccessMode = "read_only"
	RepoAccessReadWrite RepoAccessMode = "read_write"
)

// RepoVerifyStatus captures the most recent Git reachability and transport access probe on a Node.
type RepoVerifyStatus string

// RepoVerifyStatus values summarize per-(repository, node) Git verification state.
const (
	RepoVerifyPending RepoVerifyStatus = "pending"
	RepoVerifyOKRO    RepoVerifyStatus = "ok_ro"
	RepoVerifyOKRW    RepoVerifyStatus = "ok_rw"
	RepoVerifyFailed  RepoVerifyStatus = "failed"
	RepoVerifyStale   RepoVerifyStatus = "stale"
)

// ValidateProjectStatus validates a Project lifecycle status.
func ValidateProjectStatus(st ProjectStatus) error {
	switch st {
	case ProjectStatusActive, ProjectStatusArchived:
		return nil
	default:
		return fmt.Errorf("%w: invalid project status %q", ErrInvalidInput, st)
	}
}

// ValidateRepoMountMode validates managed vs attached Repository binding mode.
func ValidateRepoMountMode(mode RepoMountMode) error {
	switch mode {
	case RepoMountManaged, RepoMountAttached:
		return nil
	default:
		return fmt.Errorf("%w: invalid mount_mode %q", ErrInvalidInput, mode)
	}
}

// ValidateRepoAccessMode validates read_only vs read_write repository access mode.
func ValidateRepoAccessMode(mode RepoAccessMode) error {
	switch mode {
	case RepoAccessReadOnly, RepoAccessReadWrite:
		return nil
	default:
		return fmt.Errorf("%w: invalid access_mode %q", ErrInvalidInput, mode)
	}
}

// ValidateEntitySlug checks the immutable filesystem-safe slug pattern `^[a-z0-9][a-z0-9_-]{0,63}$`.
func ValidateEntitySlug(slug, label string) error {
	if len(slug) == 0 || len(slug) > 64 {
		return fmt.Errorf("%w: %s must be 1..64 characters", ErrInvalidInput, label)
	}
	for i := range len(slug) {
		c := slug[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLower && !isDigit {
			return fmt.Errorf("%w: %s must start with [a-z0-9]", ErrInvalidInput, label)
		}
		if !isLower && !isDigit && c != '_' && c != '-' {
			return fmt.Errorf("%w: %s may only contain [a-z0-9_-]", ErrInvalidInput, label)
		}
	}
	return nil
}

// RepoVerifyAllowsAccess reports whether a probe status satisfies the requested scheduling access mode.
func RepoVerifyAllowsAccess(status RepoVerifyStatus, mode RepoAccessMode) bool {
	if mode == "" || mode == RepoAccessReadOnly {
		return status == RepoVerifyOKRO || status == RepoVerifyOKRW
	}
	return status == RepoVerifyOKRW
}

// RepoCacheKey returns the canonical Node bare-mirror cache identifier `<space_slug>/<repo_slug>`.
func RepoCacheKey(spaceID, repoSlug string) string {
	return strings.TrimSpace(spaceID) + "/" + strings.TrimSpace(repoSlug)
}

// NormalizeGitRemote validates a Git remote URL (rejecting option injection, `ext::` helpers, and
// embedded credentials/userinfo on HTTP(S) or passwords on SSH) and folds HTTPS/SSH protocol forms
// plus trailing `.git` into a canonical comparison key such as `github.com/org/repo`.
func NormalizeGitRemote(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.HasPrefix(s, "-") {
		return "", fmt.Errorf("%w: remote_url must not start with '-'", ErrInvalidInput)
	}
	if strings.ContainsAny(s, " \t\r\n\x00") {
		return "", fmt.Errorf("%w: remote_url must not contain whitespace or control characters", ErrInvalidInput)
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "ext::") || strings.Contains(lower, "::") && !strings.Contains(lower, "://") {
		return "", fmt.Errorf("%w: unsupported git remote transport", ErrInvalidInput)
	}

	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("%w: invalid remote_url: %w", ErrInvalidInput, err)
		}
		scheme := strings.ToLower(u.Scheme)
		switch scheme {
		case "https", "http":
			if u.User != nil {
				return "", fmt.Errorf("%w: remote_url must not embed credentials or userinfo; configure Node credential helper or SSH keys instead", ErrInvalidInput)
			}
			host := strings.ToLower(strings.TrimSpace(u.Host))
			if host == "" {
				return "", fmt.Errorf("%w: remote_url host is required", ErrInvalidInput)
			}
			p := cleanRemotePath(u.Path)
			if p == "" {
				return "", fmt.Errorf("%w: remote_url path is required", ErrInvalidInput)
			}
			return host + "/" + p, nil
		case "ssh":
			if u.User != nil {
				if _, hasPass := u.User.Password(); hasPass {
					return "", fmt.Errorf("%w: ssh remote_url must not embed a password", ErrInvalidInput)
				}
			}
			host := strings.ToLower(strings.TrimSpace(u.Hostname()))
			if host == "" {
				return "", fmt.Errorf("%w: ssh remote_url host is required", ErrInvalidInput)
			}
			if port := u.Port(); port != "" && port != "22" {
				host += ":" + port
			}
			p := cleanRemotePath(u.Path)
			if p == "" {
				return "", fmt.Errorf("%w: ssh remote_url path is required", ErrInvalidInput)
			}
			return host + "/" + p, nil
		case "file":
			if u.User != nil {
				return "", fmt.Errorf("%w: file remote_url must not contain userinfo", ErrInvalidInput)
			}
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				return "", fmt.Errorf("%w: file remote_url must reference a local path", ErrInvalidInput)
			}
			if u.Path == "" || !strings.HasPrefix(u.Path, "/") || strings.Contains(u.Path, "..") {
				return "", fmt.Errorf("%w: invalid local file remote_url", ErrInvalidInput)
			}
			cleaned := strings.TrimSuffix(path.Clean(u.Path), ".git")
			return "file://" + cleaned, nil
		default:
			return "", fmt.Errorf("%w: unsupported remote_url scheme %q", ErrInvalidInput, scheme)
		}
	}

	// SCP-style SSH syntax: [user@]host:org/repo[.git]
	colonIdx := strings.IndexByte(s, ':')
	if colonIdx <= 0 || colonIdx == len(s)-1 {
		return "", fmt.Errorf("%w: remote_url must be https://, ssh://, file://, or user@host:path", ErrInvalidInput)
	}
	hostPart := s[:colonIdx]
	if strings.ContainsRune(hostPart, '/') {
		return "", fmt.Errorf("%w: invalid scp-style remote_url", ErrInvalidInput)
	}
	if atIdx := strings.LastIndexByte(hostPart, '@'); atIdx >= 0 {
		userPart := hostPart[:atIdx]
		if strings.ContainsRune(userPart, ':') {
			return "", fmt.Errorf("%w: ssh remote_url must not embed a password", ErrInvalidInput)
		}
		hostPart = hostPart[atIdx+1:]
	}
	host := strings.ToLower(strings.TrimSpace(hostPart))
	if host == "" {
		return "", fmt.Errorf("%w: remote_url host is required", ErrInvalidInput)
	}
	p := cleanRemotePath(s[colonIdx+1:])
	if p == "" {
		return "", fmt.Errorf("%w: remote_url path is required", ErrInvalidInput)
	}
	return host + "/" + p, nil
}

func cleanRemotePath(raw string) string {
	trimmed := strings.Trim(strings.TrimSpace(raw), "/")
	if trimmed == "" || strings.Contains(trimmed, "..") {
		return ""
	}
	cleaned := strings.TrimPrefix(path.Clean("/"+trimmed), "/")
	cleaned = strings.TrimSuffix(cleaned, ".git")
	cleaned = strings.TrimSuffix(cleaned, "/")
	if cleaned == "" || cleaned == "." {
		return ""
	}
	return cleaned
}

// Repository is a logical VCS repository strictly owned by a single Space.
// Cross-Space sharing is forbidden so bare mirrors and Git hooks never cross isolation boundaries.
type Repository struct {
	ID                  string
	TenantID            string
	SpaceID             string
	OwnerUserID         string
	Slug                string
	Name                string
	VCSType             string
	RemoteURL           string
	NormalizedRemote    string
	DefaultBranch       string
	ProfilePath         string
	ProfileTags         []string
	ProfileSummary      string
	ProfileRevision     string
	ProfileNodeID       string
	AutoFetchEnabled    bool
	LastFetchedAt       *time.Time
	LastProfiledAt      *time.Time
	LastProfileError    string
	DeepProfileRevision string
	DeepProfileStatus   string // "" | pending | running | ready | deferred_quota | failed
	DeepProfileMatterID string
	DeepProfiledAt      *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// RepoProfileUpdate captures a partial update to Repository profile metadata persisted after profiling.
type RepoProfileUpdate struct {
	ProfilePath         *string
	ProfileTags         []string
	HasProfileTags      bool
	ProfileSummary      *string
	ProfileRevision     *string
	ProfileNodeID       *string
	AutoFetchEnabled    *bool
	LastFetchedAt       *time.Time
	LastProfiledAt      *time.Time
	LastProfileError    *string
	DeepProfileRevision *string
	DeepProfileStatus   *string
	DeepProfileMatterID *string
	DeepProfiledAt      *time.Time
	UpdatedAt           time.Time
}

// ProfileManifestDep records one deterministic dependency parsed from a repository manifest or config file.
type ProfileManifestDep struct {
	Kind     string `json:"kind"`     // go_mod | npm | cargo | python | maven | proto | docker
	Target   string `json:"target"`   // module path, package name, proto import, or base image
	Evidence string `json:"evidence"` // relative file path where this dependency was declared
}

// ProfileDocExcerpt holds a bounded excerpt of a key repository Markdown document.
type ProfileDocExcerpt struct {
	Path     string   `json:"path"`
	Headings []string `json:"headings,omitempty"`
	Excerpt  string   `json:"excerpt"`
}

// ProfileCommitSummary records one recent Git commit line for repository context.
type ProfileCommitSummary struct {
	ShortSHA string `json:"short_sha"`
	Date     string `json:"date"`
	Subject  string `json:"subject"`
}

// SourceProfileSnapshot is the unified read-only snapshot produced by Node-side SourceProfiler
// for both Git repositories (managed bare mirror or attached checkout) and plain directories.
type SourceProfileSnapshot struct {
	OK               bool                   `json:"ok"`
	VCSType          string                 `json:"vcs_type"` // git | directory
	RevisionKey      string                 `json:"revision_key,omitempty"`
	DefaultBranch    string                 `json:"default_branch,omitempty"`
	Unchanged        bool                   `json:"unchanged,omitempty"`
	Fetched          bool                   `json:"fetched,omitempty"`
	FetchError       string                 `json:"fetch_error,omitempty"`
	TotalFiles       int                    `json:"total_files,omitempty"`
	TopEntries       []string               `json:"top_entries,omitempty"`
	DirTreeSummary   []string               `json:"dir_tree_summary,omitempty"`
	BuildCommands    []string               `json:"build_commands,omitempty"`
	Languages        map[string]int         `json:"languages,omitempty"`
	Manifests        []string               `json:"manifests,omitempty"`
	ModuleNames      []string               `json:"module_names,omitempty"`
	RawDeps          []ProfileManifestDep   `json:"raw_deps,omitempty"`
	DocExcerpts      []ProfileDocExcerpt    `json:"doc_excerpts,omitempty"`
	RecentCommits    []ProfileCommitSummary `json:"recent_commits,omitempty"`
	DiffFilesChanged int                    `json:"diff_files_changed,omitempty"`
	DiffCommitsCount int                    `json:"diff_commits_count,omitempty"`
	StructuralDrift  bool                   `json:"structural_drift,omitempty"`
	DiffStatSummary  string                 `json:"diff_stat_summary,omitempty"`
	ErrorCode        string                 `json:"error_code,omitempty"`
	Message          string                 `json:"message,omitempty"`
}

// ProjectRepositoryLink associates a Space-scoped Repository with a Project under a project-unique alias.
type ProjectRepositoryLink struct {
	TenantID     string
	ProjectID    string
	RepositoryID string
	Alias        string
	IsPrimary    bool
	CreatedAt    time.Time
}

// RepoNodeBinding binds a Repository to a specific execution Node alongside its latest Git probe snapshot.
type RepoNodeBinding struct {
	ID                    string
	TenantID              string
	RepositoryID          string
	NodeID                string
	MountMode             RepoMountMode
	LocalPath             string
	AccessMode            RepoAccessMode
	VerifyStatus          RepoVerifyStatus
	ResolvedDefaultBranch string
	LastError             string
	VerifiedAt            *time.Time
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// Artifact indexes a Hub-mediated cross-node transfer blob stored under hubs/<hub_id>/blobs/artifacts/YYYY/MM/<id>.
type Artifact struct {
	ID          string
	TenantID    string
	SpaceID     string
	ProjectID   string
	MatterID    string
	RunID       string
	Visibility  Visibility
	Name        string
	MediaType   string
	BlobRelPath string
	SHA256      string
	SizeBytes   int64
	CreatedAt   time.Time
	ExpiresAt   *time.Time
}

// MountedRepoSpec passes one resolved repository binding to a Node inside StartRun.
type MountedRepoSpec struct {
	RepositoryID  string        `json:"repository_id"`
	Slug          string        `json:"slug"`
	Alias         string        `json:"alias"`
	VCSType       string        `json:"vcs_type,omitempty"`
	MountMode     RepoMountMode `json:"mount_mode"`
	RemoteURL     string        `json:"remote_url,omitempty"`
	LocalPath     string        `json:"local_path,omitempty"`
	DefaultBranch string        `json:"default_branch,omitempty"`
	BaseRef       string        `json:"base_ref,omitempty"`
}

// RemoteRepoHint notifies an Agent via `.alex-workspace.json` about sibling project repos hosted on other Nodes.
type RemoteRepoHint struct {
	RepositoryID string   `json:"repository_id"`
	Alias        string   `json:"alias"`
	HostNodeIDs  []string `json:"host_node_ids"`
}

// EffectiveRepoBindingPathHint returns the canonical display path for a Repository Node binding.
// Attached bindings return their verified host local_path verbatim; managed bindings return the
// Hub-scoped bare mirror path relative to $ALEX_HOME matching RepoManager's layout.
func EffectiveRepoBindingPathHint(hubID string, repo Repository, b RepoNodeBinding) string {
	switch b.MountMode {
	case RepoMountAttached:
		return strings.TrimSpace(b.LocalPath)
	case RepoMountManaged:
		h := strings.TrimSpace(hubID)
		if h == "" {
			h = "default"
		}
		nodeID := strings.TrimSpace(b.NodeID)
		tenantID := strings.TrimSpace(repo.TenantID)
		spaceID := strings.TrimSpace(repo.SpaceID)
		slug := strings.TrimSpace(repo.Slug)
		if nodeID == "" || tenantID == "" || spaceID == "" || slug == "" {
			return ""
		}
		return path.Join("nodes", nodeID, "hubs", h, "repos", tenantID, spaceID, slug+".git")
	default:
		return strings.TrimSpace(b.LocalPath)
	}
}
