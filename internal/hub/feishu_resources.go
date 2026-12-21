package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/open-alex/alex/internal/domain"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type messageResource struct{ key, kind, name string }

func messageResources(kind, raw string) []messageResource {
	if len(raw) > 1<<20 {
		return nil
	}
	var part struct {
		Image   string `json:"image_key"`
		File    string `json:"file_key"`
		Name    string `json:"file_name"`
		Content [][]struct {
			Tag string
			Key string `json:"image_key"`
		} `json:"content"`
	}
	if json.Unmarshal([]byte(raw), &part) != nil {
		return nil
	}
	var items []messageResource
	switch kind {
	case "file":
		if part.File != "" {
			items = append(items, messageResource{part.File, "file", part.Name})
		}
	case "image":
		if part.Image != "" {
			items = append(items, messageResource{part.Image, "image", "image-1"})
		}
	case "post":
		for _, line := range part.Content {
			for _, block := range line {
				if block.Tag == "img" && block.Key != "" {
					items = append(items, messageResource{block.Key, "image", fmt.Sprintf("image-%d", len(items)+1)})
					if len(items) > 6 {
						return items
					}
				}
			}
		}
	}
	return items
}

var resourceID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,256}$")

func (c *OpenLarkFeishuClient) download(ctx context.Context, assets *AssetStore, id string, part messageResource) (string, error) {
	failed := errors.New("附件不可用")
	if !resourceID.MatchString(id) || !resourceID.MatchString(part.key) || assets == nil {
		return "", failed
	}
	token, e := c.getTenantToken(ctx)
	if e != nil {
		return "", failed
	}
	addr := c.baseURL + "/open-apis/im/v1/messages/" + id + "/resources/" + part.key + "?type=" + part.kind
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if e != nil {
		return "", failed
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Transport: c.httpCli.Transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return "", failed
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 || resp.ContentLength > assets.maxBytes {
		return "", failed
	}
	mime := strings.Split(resp.Header.Get("Content-Type"), ";")[0]
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "application/pdf", "text/plain", "application/octet-stream":
	default:
		return "", failed
	}
	name := part.name
	if part.kind == "image" {
		if !strings.HasPrefix(mime, "image/") {
			return "", failed
		}
		name += "." + strings.TrimPrefix(mime, "image/")
	}
	a, e := assets.Store(ctx, io.LimitReader(resp.Body, assets.maxBytes+1), name, mime, "", "", domain.VisibilityPrivate)
	return a.ID, e
}
