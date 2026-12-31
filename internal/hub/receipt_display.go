package hub

import (
	"regexp"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// A retired profile generator wrote its operational log as an Alex reply.
// Only recognize its complete receipt, never clean arbitrary conversation text.
var profileUsage = regexp.MustCompile(`^[^\n]+ · [^\n]* · (?:输入 \d+，输出 \d+，采纳 \d+ 项。|input \d+, output \d+, accepted \d+\.)$`)

// Before automatic verification the executor used to offer a draft as pending.
// The Hub's subsequent receipt is the authority on whether any links remain.
var earlyReview = regexp.MustCompile(`\[查看待确认候选\]\(((?:https?://[^/\s]+)?/projects\?draft=[^\s)]+)\)`)

func displayReceipt(m domain.Message) string {
	text := m.Content
	if m.SenderType != "assistant" && m.SenderType != "system" {
		return text
	}
	if strings.Contains(text, "[查看待确认候选]") {
		text = earlyReview.ReplaceAllString(text, "[查看仓库建议]($1)")
	}
	profile := strings.HasPrefix(text, "读取完成 ") && strings.HasSuffix(text, "[查看个人档案与来源会话](/settings)") ||
		strings.HasPrefix(text, "Sources read: ") && strings.HasSuffix(text, "[See the profile and its source sessions](/settings)")
	if !profile {
		return text
	}
	partial := strings.Contains(text, "部分来源或模型处理未完成") || strings.Contains(text, "Some sources or model runs did not finish.")
	lines := strings.Split(text, "\n\n")
	kept := lines[:0]
	for _, line := range lines {
		if profileUsage.MatchString(line) {
			continue
		}
		if partial && (strings.HasSuffix(line, "请在个人档案中选择其他在线设备后重新生成。") || strings.HasSuffix(line, "Choose other online devices in your profile and generate it again.")) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n\n")
}
