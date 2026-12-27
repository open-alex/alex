package hub

import (
	"context"
	"encoding/json"

	"fmt"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// feishuMaxParts is how many attachments one sentence takes along.
const feishuMaxParts = 6

type messageResource struct {
	Key  string `json:"key"`
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	From string `json:"from"` // the message it came in, which Feishu asks for
}

func messageResources(from, kind, raw string) []messageResource {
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
			items = append(items, messageResource{part.File, "file", part.Name, from})
		}
	case "image":
		if part.Image != "" {
			items = append(items, messageResource{part.Image, "image", "image-1", from})
		}
	case "post":
		for _, line := range part.Content {
			for _, block := range line {
				if block.Tag == "img" && block.Key != "" {
					items = append(items, messageResource{block.Key, "image", fmt.Sprintf("image-%d", len(items)+1), from})
					if len(items) > feishuMaxParts {
						return items
					}
				}
			}
		}
	}
	return items
}

var resourceID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,256}$")

// readFeishuAttachments fetches everything a message carries, or nothing: half
// of it would make the model work on the wrong thing.
func readFeishuAttachments(ctx context.Context, h *Hub, client FeishuClient, ev FeishuInboundEvent) ([]string, error) {
	next := say.T("。请到网页上传，再说要做什么")
	if len(ev.resources) > 1 {
		next = "" // the one batch failure explains how to resend everything together
	}
	if len(ev.resources) > feishuMaxParts {
		return nil, say.Errorf("一条消息最多带六个附件，请分几次发")
	}
	cli, ok := client.(*OpenLarkFeishuClient)
	if !ok || len(ev.resources) == 0 || !h.verifiedOwner(ctx, ev.ownerBinding) {
		return nil, say.Errorf("飞书现在的接法读不到附件%s", next)
	}
	var assets []string
	for _, part := range ev.resources {
		id, err := cli.download(ctx, h.assets, part)
		if err != nil {
			name := say.T("图片")
			if part.Kind != "image" {
				name = say.T("文件")
				if part.Name != "" {
					name = say.T("附件「%s」", feishuPlainInMD(part.Name))
				}
			}
			return nil, say.Errorf("%s没读到，%w%s", name, err, next)
		}
		assets = append(assets, id)
	}
	return assets, nil
}

func (c *OpenLarkFeishuClient) download(ctx context.Context, assets *AssetStore, part messageResource) (string, error) {
	failed := say.Errorf("没能连上飞书")
	if !resourceID.MatchString(part.From) || !resourceID.MatchString(part.Key) || assets == nil {
		return "", say.Errorf("它的编号不对")
	}
	token, e := c.getTenantToken(ctx)
	if e != nil {
		return "", failed
	}
	addr := c.baseURL + "/open-apis/im/v1/messages/" + part.From + "/resources/" + part.Key + "?type=" + part.Kind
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
	if resp.StatusCode != 200 {
		return "", say.Errorf("飞书没有让我读（HTTP %d），可能没给机器人读取文件的权限", resp.StatusCode)
	}
	if resp.ContentLength > assets.maxBytes {
		return "", say.Errorf("文件超过 %d MB", assets.maxBytes>>20)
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
	a, e := assets.Store(ctx, io.LimitReader(resp.Body, assets.maxBytes+1), name, mime, "", "", domain.VisibilityPrivate)
	if e != nil {
		if say.Ours(e) {
			return "", e
		}
		feishuLog("附件没存下来: %v", e)
		return "", say.Errorf("没能存下来，可能是文件太大或磁盘满了")
	}
	return a.ID, nil
}
