package hub

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/store"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Keep the tool guide and the accepted vocabulary together. The reader owns
// every CSS rule. Attributes from a submission never become arbitrary props.
var planTags = strings.Fields("h1 h2 h3 h4 h5 h6 p div span strong em b i small mark code pre blockquote ul ol li table thead tbody tfoot tr th td caption br hr details summary a")
var planClasses = strings.Fields("grid panel metric callout muted")

func planAuthoringGuide() map[string]any {
	return map[string]any{
		"format": "html", "tags": planTags, "classes": planClasses,
		"rules": "Pass a body fragment as content. Hub supplies the page, title, contents, styles, discussion and sharing. Use h2/h3 for the outline. Use class=grid for responsive columns, panel for a group, metric for a key figure, callout for a conclusion and muted for a caption. You can combine these classes. The only other attributes are href (absolute HTTP(S) on a), and open on details. No CSS, scripts, images, forms, embeds or event handlers. Maximum 32 levels and 5000 nodes. Use Markdown for Mermaid. If HTML validation fails the optional fallback Markdown is saved instead and warning explains why. Only one version body is retained.",
		"example": map[string]string{
			"title": "Rollout decision", "format": "html",
			"content":  `<h2>Readiness</h2><div class="grid"><div class="panel">P99<strong class="metric">6.2 ms</strong></div><div class="panel">Lag<strong class="metric">1.4 s</strong></div></div><p class="callout">Hold at 1%.</p><details><summary>Why?</summary><p>Lag exceeds 1 s.</p></details>`,
			"fallback": "## Readiness\nP99: 6.2 ms. Lag: 1.4 s. Hold at 1% because lag exceeds 1 s.",
		},
	}
}

func planBody(format, content, fallback string) (string, string, string, error) {
	switch format {
	case "", "markdown":
		if fallback != "" {
			return "", "", "", errors.New("fallback requires format=html")
		}
		return "markdown", content, "", nil
	case "html":
		if fallback != "" && !planText(fallback, 200000) {
			return "", "", "", errors.New("invalid Markdown fallback")
		}
		if _, err := parsePlanLayout(content); err != nil {
			if fallback == "" {
				return "", "", "", fmt.Errorf("%w. Call with guide=true for supported HTML", err)
			}
			return "markdown", fallback, err.Error(), nil
		}
		return "html", content, "", nil
	default:
		return "", "", "", errors.New("format must be markdown or html")
	}
}

type planElement struct {
	Tag      string        `json:"tag,omitempty"`
	Text     string        `json:"text,omitempty"`
	Class    string        `json:"class,omitempty"`
	Href     string        `json:"href,omitempty"`
	Open     bool          `json:"open,omitempty"`
	Children []planElement `json:"children,omitempty"`
}

// Parse fragments as HTML5, then project into a small, inert document tree.
// Never serialize input markup into a live DOM, even after validation.
func parsePlanLayout(content string) ([]planElement, error) {
	nodes, err := html.ParseFragment(strings.NewReader(content), &html.Node{Type: html.ElementNode, DataAtom: atom.Div, Data: "div"})
	if err != nil {
		return nil, err
	}
	left := 5000
	hasText := false
	var project func(*html.Node, int) (planElement, error)
	project = func(n *html.Node, depth int) (planElement, error) {
		left--
		var out planElement
		if depth > 32 || left < 0 {
			return out, errors.New("HTML document exceeds depth or size limit")
		}
		if n.Type == html.TextNode {
			hasText = hasText || strings.TrimSpace(n.Data) != ""
			out.Text = n.Data
			return out, nil
		}
		if n.Type != html.ElementNode || n.Namespace != "" || !slices.Contains(planTags, n.Data) {
			return out, errors.New("unsupported HTML element or comment")
		}
		out.Tag = n.Data
		for _, a := range n.Attr {
			switch {
			case a.Key == "class":
				classes := strings.Fields(a.Val)
				for _, v := range classes {
					if !slices.Contains(planClasses, v) {
						return out, errors.New("unsupported HTML class")
					}
				}
				out.Class = strings.Join(classes, " ")
			case a.Key == "href" && n.Data == "a":
				u, e := url.Parse(a.Val)
				if e != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
					return out, errors.New("expected an absolute HTTP(S) link without credentials")
				}
				out.Href = u.String()
			case a.Key == "open" && n.Data == "details":
				out.Open = true
			default:
				return out, errors.New("unsupported HTML attribute")
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			e, err := project(child, depth+1)
			if err != nil {
				return out, err
			}
			out.Children = append(out.Children, e)
		}
		return out, nil
	}
	var result []planElement
	for _, n := range nodes {
		v, err := project(n, 1)
		if err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	if !hasText {
		return nil, errors.New("HTML must contain readable text")
	}
	return result, nil
}

func servePlanBody(w http.ResponseWriter, r *http.Request, page store.PlanPage, err error) {
	if err != nil || page.Format != "html" {
		planResponse(w, r, page, err)
		return
	}
	layout, err := parsePlanLayout(page.Content)
	if page.Thread == "" {
		page.Content = ""
	} // Guests need no source, only the rendered tree.
	planResponse(w, r, struct {
		store.PlanPage
		Layout []planElement `json:"layout"`
	}{page, layout}, err)
}
