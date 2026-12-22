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

// readFeishuAttachments fetches everything a message carries, or nothing: half
// of it would make the model work on the wrong thing.
func readFeishuAttachments(ctx context.Context, h *Hub, client FeishuClient, cfg domain.FeishuConfig, ev FeishuInboundEvent) ([]string, error) {
	const next = "。请到网页上传，再说要做什么"
	if len(ev.resources) > 6 {
		return nil, errors.New("一条消息最多带六个附件，请分几次发")
	}
	cli, ok := client.(*OpenLarkFeishuClient)
	if !ok || len(ev.resources) == 0 || ev.ownerBinding == "" || ev.ownerBinding != feishuOwnerBinding(cfg) {
		return nil, errors.New("飞书现在的接法读不到附件" + next)
	}
	var assets []string
	for _, part := range ev.resources {
		id, err := cli.download(ctx, h.assets, ev.MessageID, part)
		if err != nil {
			name := "图片"
			if part.kind != "image" {
				name = "附件「" + feishuPlainInMD(part.name) + "」"
			}
			return nil, fmt.Errorf("%s没读到，%w%s", name, err, next)
		}
		assets = append(assets, id)
	}
	return assets, nil
}

func (c *OpenLarkFeishuClient) download(ctx context.Context, assets *AssetStore, id string, part messageResource) (string, error) {
	failed := errors.New("没能连上飞书")
	if !resourceID.MatchString(id) || !resourceID.MatchString(part.key) || assets == nil {
		return "", errors.New("它的编号不对")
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
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("飞书没有让我读（HTTP %d），可能没给机器人读取文件的权限", resp.StatusCode)
	}
	if resp.ContentLength > assets.maxBytes {
		return "", fmt.Errorf("文件超过 %d MB", assets.maxBytes>>20)
	}
	mime := strings.Split(resp.Header.Get("Content-Type"), ";")[0]
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "application/pdf", "text/plain", "application/octet-stream":
	default:
		return "", errors.New("这种格式我还读不了")
	}
	name := part.name
	if part.kind == "image" {
		if !strings.HasPrefix(mime, "image/") {
			return "", errors.New("它不是图片")
		}
		name += "." + strings.TrimPrefix(mime, "image/")
	}
	a, e := assets.Store(ctx, io.LimitReader(resp.Body, assets.maxBytes+1), name, mime, "", "", domain.VisibilityPrivate)
	if e != nil {
		feishuLog("附件没存下来: %v", e)
		return "", errors.New("没能存下来，可能是文件太大或磁盘满了")
	}
	return a.ID, nil
}
