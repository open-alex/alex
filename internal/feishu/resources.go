package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// MaxParts is how many attachments one sentence takes along.
const MaxParts = 6

type MessageResource struct {
	Key  string `json:"key"`
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	From string `json:"from"` // the message it came in, which Feishu asks for
}

func MessageResources(from, kind, raw string) []MessageResource {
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
	var items []MessageResource
	switch kind {
	case "file":
		if part.File != "" {
			items = append(items, MessageResource{part.File, "file", part.Name, from})
		}
	case "image":
		if part.Image != "" {
			items = append(items, MessageResource{part.Image, "image", "image-1", from})
		}
	case "post":
		for _, line := range part.Content {
			for _, block := range line {
				if block.Tag == "img" && block.Key != "" {
					items = append(items, MessageResource{block.Key, "image", fmt.Sprintf("image-%d", len(items)+1), from})
					if len(items) > MaxParts {
						return items
					}
				}
			}
		}
	}
	return items
}

var resourceID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,256}$")

func (c *OpenLarkClient) Download(ctx context.Context, assets *AssetStore, part MessageResource) (string, error) {
	failed := say.Errorf("没能连上飞书")
	if !resourceID.MatchString(part.From) || !resourceID.MatchString(part.Key) || assets == nil {
		return "", say.Errorf("它的编号不对")
	}
	token, e := c.getTenantToken(ctx)
	if e != nil {
		return "", failed
	}
	addr := c.BaseURL + "/open-apis/im/v1/messages/" + part.From + "/resources/" + part.Key + "?type=" + part.Kind
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if e != nil {
		return "", failed
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Transport: c.HTTPClient.Transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return "", failed
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		return "", say.Errorf("飞书没有让我读（HTTP %d），可能没给机器人读取文件的权限", resp.StatusCode)
	}
	if resp.ContentLength > assets.MaxBytes {
		return "", say.Errorf("文件超过 %d MB", assets.MaxBytes>>20)
	}
	declared := resp.Header.Get("Content-Type")
	mime := strings.ToLower(strings.TrimSpace(strings.SplitN(declared, ";", 2)[0]))
	isCSV, err := csvAttachment(part.Name, declared)
	if err != nil {
		return "", err
	}
	if !isCSV {
		switch mime {
		case "image/png", "image/jpeg", "image/webp", "image/gif", "application/pdf", "text/plain", "application/octet-stream":
		default:
			return "", say.Errorf("这种格式我还读不了")
		}
	}
	name := part.Name
	if part.Kind == "image" {
		if !strings.HasPrefix(mime, "image/") {
			return "", say.Errorf("它不是图片")
		}
		name += "." + strings.TrimPrefix(mime, "image/")
	}
	// Preserve the declared charset for the same CSV check as web uploads.
	if isCSV {
		mime = declared
	}
	a, e := assets.Store(ctx, io.LimitReader(resp.Body, assets.MaxBytes+1), name, mime, "", "", domain.VisibilityPrivate)
	if e != nil {
		if say.Ours(e) {
			return "", e
		}
		Log("附件没存下来: %v", e)
		return "", say.Errorf("没能存下来，可能是文件太大或磁盘满了")
	}
	return a.ID, nil
}
