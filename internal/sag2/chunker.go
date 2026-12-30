package sag2

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const (
	DefaultChunkMinRunes = 300
	DefaultChunkMaxRunes = 600
)

// DocLink represents a deterministic link extracted from frontmatter or [[wikilinks]].
type DocLink struct {
	Target string `json:"target"`
	Rel    string `json:"rel"`
}

// Document represents a knowledge Markdown file with YAML frontmatter.
type Document struct {
	ID             string    `json:"id"`
	AgentID        string    `json:"agent_id"`
	Path           string    `json:"path,omitempty"`
	Title          string    `json:"title"`
	Kind           string    `json:"kind"` // memory | doc | archive
	VisibilityRank int       `json:"visibility_rank"`
	TrustOrigin    string    `json:"trust_origin"`
	Status         string    `json:"status"` // active | superseded | archived
	SupersededBy   string    `json:"superseded_by,omitempty"`
	SourceRef      string    `json:"source_ref,omitempty"`
	Aliases        []string  `json:"aliases,omitempty"`
	Tags           []string  `json:"tags,omitempty"`
	Links          []DocLink `json:"links,omitempty"`
	ValidUntil     string    `json:"valid_until,omitempty"`
	UpdatedAt      string    `json:"updated_at"`
	Body           string    `json:"body"`
	// AsksPublic says that a model would have others read it. The owner decides, see Publish.
	AsksPublic bool `json:"asks_public,omitempty"`
	// AgreedAt is when he agreed. Without it nobody else reads it, whatever its rank says.
	AgreedAt string `json:"agreed_at,omitempty"`
}

// about is what a text must not say about itself.
func (d Document) about() [10]any {
	return [...]any{d.ID, d.AgentID, d.Kind, d.VisibilityRank, d.AgreedAt, d.AsksPublic, d.TrustOrigin, d.Status, d.SupersededBy, d.ValidUntil}
}

// Chunk is a heading-aware, UTF-8 rune-safe slice of a Document.
type Chunk struct {
	Heading string
	Content string
}

var wikiLinkRe = regexp.MustCompile(`\[\[([^\]|\r\n]+)(?:\|[^\]]+)?\]\]`)

// ParseMarkdown splits optional YAML frontmatter from Markdown body and extracts
// deterministic metadata plus [[wikilink]] references.
func ParseMarkdown(raw string, fallbackID, fallbackAgent string) Document {
	return parseMarkdown(raw, fallbackID, fallbackAgent, time.Now().UTC().Format(time.RFC3339))
}

func parseMarkdown(raw, fallbackID, fallbackAgent, fallbackUpdated string) Document {
	doc := Document{
		ID:             fallbackID,
		AgentID:        fallbackAgent,
		Kind:           "doc",
		VisibilityRank: domain.VisibilityPrivate, // Fail-Closed default
		TrustOrigin:    domain.TrustDomainOwner,
		Status:         "active",
	}
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	body := norm
	if strings.HasPrefix(norm, "---\n") {
		if end := strings.Index(norm[4:], "\n---\n"); end >= 0 {
			fm := norm[4 : 4+end]
			body = norm[4+end+5:]
			parseFrontmatter(&doc, fm)
		} else if strings.HasSuffix(norm, "\n---") {
			fm := norm[4 : len(norm)-4]
			body = ""
			parseFrontmatter(&doc, fm)
		}
	}
	doc.Body = strings.TrimSpace(body)
	doc.VisibilityRank = domain.NormalizeVisibilityRank(doc.VisibilityRank)
	if doc.VisibilityRank == domain.VisibilityExternalSafe && doc.AgreedAt == "" { // an earlier version let a model say so
		doc.VisibilityRank, doc.AsksPublic = domain.VisibilityPrivate, true
	}
	if doc.Title == "" {
		for _, line := range strings.Split(doc.Body, "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "# ") {
				doc.Title = strings.TrimSpace(strings.TrimPrefix(t, "# "))
				break
			}
		}
	}
	if doc.Title == "" {
		doc.Title = doc.ID
	}
	if doc.UpdatedAt == "" {
		doc.UpdatedAt = fallbackUpdated
	}
	// Extract deterministic [[wikilink]] and source_ref edges from body.
	extractDeterministicLinks(&doc)
	return doc
}

func extractDeterministicLinks(doc *Document) {
	seen := make(map[string]bool)
	for _, lk := range doc.Links {
		seen[lk.Target+"|"+lk.Rel] = true
	}
	for _, m := range wikiLinkRe.FindAllStringSubmatch(doc.Body, -1) {
		target := strings.TrimSpace(m[1])
		if target == "" {
			continue
		}
		key := target + "|references"
		if !seen[key] {
			seen[key] = true
			doc.Links = append(doc.Links, DocLink{Target: target, Rel: "references"})
		}
	}
	if strings.HasPrefix(doc.SourceRef, "doc:") || strings.HasPrefix(doc.SourceRef, "mem:") || strings.HasPrefix(doc.SourceRef, "knw:") {
		parts := strings.SplitN(doc.SourceRef, ":", 2)
		if len(parts) == 2 {
			target := strings.TrimSpace(strings.Split(parts[1], "#")[0])
			if target != "" && !strings.ContainsAny(target, "\r\n") && !seen[target+"|source_ref"] {
				doc.Links = append(doc.Links, DocLink{Target: target, Rel: "source_ref"})
			}
		}
	}
}

func parseFrontmatter(doc *Document, fm string) {
	lines := strings.Split(fm, "\n")
	inLinks := false
	var curLink DocLink
	flushLink := func() {
		if curLink.Target != "" {
			if curLink.Rel == "" {
				curLink.Rel = "references"
			}
			doc.Links = append(doc.Links, curLink)
			curLink = DocLink{}
		}
	}
	hasExplicitRank := false
	for _, rawLine := range lines {
		line := strings.TrimRight(rawLine, " \t")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if inLinks {
			if strings.HasPrefix(trimmed, "- target:") {
				flushLink()
				curLink.Target = unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "- target:")))
				continue
			}
			if strings.HasPrefix(trimmed, "target:") && strings.HasPrefix(rawLine, "  ") {
				curLink.Target = unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "target:")))
				continue
			}
			if strings.HasPrefix(trimmed, "rel:") && strings.HasPrefix(rawLine, "  ") {
				curLink.Rel = unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "rel:")))
				continue
			}
			flushLink()
			inLinks = false
		}
		k, v, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		switch key {
		case "id":
			doc.ID = unquoteYAML(val)
		case "agent_id":
			doc.AgentID = unquoteYAML(val)
		case "title":
			doc.Title = unquoteYAML(val)
		case "kind":
			doc.Kind = unquoteYAML(val)
		case "visibility":
			if !hasExplicitRank {
				switch strings.ToLower(unquoteYAML(val)) {
				case "external_safe":
					doc.VisibilityRank = domain.VisibilityExternalSafe
				case "internal":
					doc.VisibilityRank = domain.VisibilityInternal
				default:
					doc.VisibilityRank = domain.VisibilityPrivate
				}
			}
		case "visibility_rank":
			hasExplicitRank = true
			if n, err := strconv.Atoi(unquoteYAML(val)); err == nil {
				doc.VisibilityRank = domain.NormalizeVisibilityRank(n)
			} else {
				doc.VisibilityRank = domain.VisibilityPrivate
			}
		case "trust_origin":
			doc.TrustOrigin = unquoteYAML(val)
		case "status":
			doc.Status = unquoteYAML(val)
		case "superseded_by":
			doc.SupersededBy = unquoteYAML(val)
		case "source_ref":
			doc.SourceRef = unquoteYAML(val)
		case "aliases":
			doc.Aliases = parseInlineList(val)
		case "tags":
			doc.Tags = parseInlineList(val)
		case "valid_until":
			doc.ValidUntil = unquoteYAML(val)
		case "asks_public":
			doc.AsksPublic = val == "true"
		case "agreed_at":
			doc.AgreedAt = unquoteYAML(val)
		case "updated_at":
			doc.UpdatedAt = unquoteYAML(val)
		case "links":
			inLinks = true
		}
	}
	if inLinks {
		flushLink()
	}
}

func unquoteYAML(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, `"`) { // as RenderMarkdown writes a title
		if plain, err := strconv.Unquote(s); err == nil {
			return plain
		}
	}
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func parseInlineList(val string) []string {
	val = strings.TrimSpace(val)
	if !strings.HasPrefix(val, "[") || !strings.HasSuffix(val, "]") {
		if val == "" {
			return nil
		}
		return []string{unquoteYAML(val)}
	}
	inner := strings.TrimSpace(val[1 : len(val)-1])
	if inner == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(inner, ",") {
		if item := unquoteYAML(part); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// RenderMarkdown serializes a Document with deterministic YAML frontmatter.
func RenderMarkdown(doc Document) string {
	doc.VisibilityRank = domain.NormalizeVisibilityRank(doc.VisibilityRank)
	vis := "private"
	switch doc.VisibilityRank {
	case domain.VisibilityExternalSafe:
		vis = "external_safe"
	case domain.VisibilityInternal:
		vis = "internal"
	}
	if doc.Kind == "" {
		doc.Kind = "doc"
	}
	if doc.Status == "" {
		doc.Status = "active"
	}
	if doc.TrustOrigin == "" {
		doc.TrustOrigin = domain.TrustDomainOwner
	}
	if doc.UpdatedAt == "" {
		doc.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	var sb strings.Builder
	sb.WriteString("---\n")
	fmt.Fprintf(&sb, "id: %s\n", doc.ID)
	fmt.Fprintf(&sb, "agent_id: %s\n", doc.AgentID)
	fmt.Fprintf(&sb, "title: %q\n", doc.Title)
	fmt.Fprintf(&sb, "kind: %s\n", doc.Kind)
	fmt.Fprintf(&sb, "visibility: %s\n", vis)
	fmt.Fprintf(&sb, "visibility_rank: %d\n", doc.VisibilityRank)
	fmt.Fprintf(&sb, "trust_origin: %s\n", doc.TrustOrigin)
	fmt.Fprintf(&sb, "status: %s\n", doc.Status)
	if doc.SupersededBy != "" {
		fmt.Fprintf(&sb, "superseded_by: %s\n", doc.SupersededBy)
	}
	if doc.SourceRef != "" {
		fmt.Fprintf(&sb, "source_ref: %q\n", doc.SourceRef)
	}
	if len(doc.Aliases) > 0 {
		fmt.Fprintf(&sb, "aliases: [%s]\n", strings.Join(doc.Aliases, ", "))
	}
	if len(doc.Tags) > 0 {
		fmt.Fprintf(&sb, "tags: [%s]\n", strings.Join(doc.Tags, ", "))
	}
	if len(doc.Links) > 0 {
		sb.WriteString("links:\n")
		for _, lk := range doc.Links {
			rel := lk.Rel
			if rel == "" {
				rel = "references"
			}
			fmt.Fprintf(&sb, "  - target: %s\n    rel: %s\n", lk.Target, rel)
		}
	}
	if doc.ValidUntil != "" {
		fmt.Fprintf(&sb, "valid_until: %s\n", doc.ValidUntil)
	}
	if doc.AsksPublic {
		sb.WriteString("asks_public: true\n")
	}
	if doc.AgreedAt != "" {
		fmt.Fprintf(&sb, "agreed_at: %s\n", doc.AgreedAt)
	}
	fmt.Fprintf(&sb, "updated_at: %s\n", doc.UpdatedAt)
	sb.WriteString("---\n\n")
	sb.WriteString(strings.TrimSpace(doc.Body))
	sb.WriteString("\n")
	return sb.String()
}

// ChunkMarkdown splits Markdown body by heading (## / ###) then groups paragraphs
// into UTF-8 rune-safe chunks sized up to maxRunes (default 600, min target 300).
func ChunkMarkdown(body string, minRunes, maxRunes int) []Chunk {
	if minRunes <= 0 {
		minRunes = DefaultChunkMinRunes
	}
	if maxRunes <= 0 {
		maxRunes = DefaultChunkMaxRunes
	}
	if maxRunes < minRunes {
		maxRunes = minRunes
	}
	type section struct {
		heading string
		lines   []string
	}
	var sections []section
	cur := section{heading: ""}
	for _, rawLine := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trimmed, "## ") || strings.HasPrefix(trimmed, "### ") || strings.HasPrefix(trimmed, "# ") {
			if len(cur.lines) > 0 {
				sections = append(sections, cur)
			}
			h := strings.TrimLeft(trimmed, "#")
			cur = section{heading: strings.TrimSpace(h)}
			continue
		}
		cur.lines = append(cur.lines, rawLine)
	}
	if len(cur.lines) > 0 || cur.heading != "" {
		sections = append(sections, cur)
	}

	var chunks []Chunk
	for _, sec := range sections {
		text := strings.TrimSpace(strings.Join(sec.lines, "\n"))
		if text == "" {
			continue
		}
		paras := strings.Split(text, "\n\n")
		var buf strings.Builder
		bufRunes := 0
		flush := func() {
			s := strings.TrimSpace(buf.String())
			if s != "" {
				chunks = append(chunks, Chunk{Heading: sec.heading, Content: s})
			}
			buf.Reset()
			bufRunes = 0
		}
		for _, p := range paras {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			pr := []rune(p)
			if len(pr) > maxRunes {
				if bufRunes > 0 {
					flush()
				}
				for _, piece := range splitRunesSafe(pr, maxRunes) {
					chunks = append(chunks, Chunk{Heading: sec.heading, Content: strings.TrimSpace(piece)})
				}
				continue
			}
			if bufRunes > 0 && bufRunes+len(pr)+2 > maxRunes {
				flush()
			}
			if bufRunes > 0 {
				buf.WriteString("\n\n")
				bufRunes += 2
			}
			buf.WriteString(p)
			bufRunes += len(pr)
		}
		flush()
	}
	return chunks
}

// splitRunesSafe splits a long rune slice strictly on rune boundaries, preferring
// sentence punctuation near the end of each window.
func splitRunesSafe(rs []rune, maxRunes int) []string {
	var out []string
	for len(rs) > maxRunes {
		cut := maxRunes
		floor := maxRunes / 2
		for i := maxRunes - 1; i >= floor; i-- {
			switch rs[i] {
			case '。', '！', '？', '；', '\n', '.', '!', '?', ';':
				cut = i + 1
				i = -1
			}
		}
		out = append(out, string(rs[:cut]))
		rs = rs[cut:]
	}
	if len(rs) > 0 {
		out = append(out, string(rs))
	}
	return out
}
