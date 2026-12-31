package hub

import (
	"context"

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

// readFeishuAttachments fetches everything a message carries, or nothing: half
// of it would make the model work on the wrong thing.
func readFeishuAttachments(ctx context.Context, h *Hub, client feishu.Client, ev FeishuInboundEvent) ([]string, error) {
	next := say.T("。请到网页上传，再说要做什么")
	if len(ev.resources) > 1 {
		next = "" // the one batch failure explains how to resend everything together
	}
	if len(ev.resources) > feishu.MaxParts {
		return nil, say.Errorf("一条消息最多带六个附件，请分几次发")
	}
	cli, ok := client.(*feishu.OpenLarkClient)
	if !ok || len(ev.resources) == 0 || !h.verifiedOwner(ctx, ev.ownerBinding) {
		return nil, say.Errorf("飞书现在的接法读不到附件%s", next)
	}
	var assets []string
	for _, part := range ev.resources {
		id, err := cli.Download(ctx, h.assets, part)
		if err != nil {
			name := say.T("图片")
			if part.Kind != "image" {
				name = say.T("文件")
				if part.Name != "" {
					name = say.T("附件「%s」", feishu.PlainInMD(part.Name))
				}
			}
			return nil, say.Errorf("%s没读到，%w%s", name, err, next)
		}
		assets = append(assets, id)
	}
	return assets, nil
}
