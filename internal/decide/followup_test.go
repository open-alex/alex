package decide

import (
	"strings"
	"testing"
)

func TestCanRunApartRequiresBothAnswers(t *testing.T) {
	q := Followup("调整示例项目的发布任务", []string{"下一步检查配置"}, "说明潮汐成因")
	for _, tc := range []struct {
		name, reply, why string
		ok               bool
	}{
		{"threshold", `{"followup_relation":{"choice":"independent","sure":0.95},"followup_resources":{"choice":"text_only","sure":0.97}}`, "无需资源 0.97", true},
		{"correction", `{"followup_relation":{"choice":"dependent","sure":0.99},"followup_resources":{"choice":"text_only","sure":1}}`, "依赖上文", false},
		{"control", `{"followup_relation":{"choice":"control","sure":1},"followup_resources":{"choice":"text_only","sure":1}}`, "控制或答复", false},
		{"same target", `{"followup_relation":{"choice":"independent","sure":1},"followup_resources":{"choice":"shared","sure":0.99}}`, "可能争用资源", false},
		{"different target", `{"followup_relation":{"choice":"independent","sure":1},"followup_resources":{"choice":"external","sure":1}}`, "需要外部资源", false},
		{"ambiguous", `{"followup_relation":{"choice":"uncertain","sure":1},"followup_resources":{"choice":"text_only","sure":1}}`, "意图不明", false},
		{"unknown target", `{"followup_relation":{"choice":"independent","sure":1},"followup_resources":{"choice":"unknown","sure":1}}`, "资源不明", false},
		{"weak independence", `{"followup_relation":{"choice":"independent","sure":0.949},"followup_resources":{"choice":"text_only","sure":1}}`, "0.949", false},
		{"weak resources", `{"followup_relation":{"choice":"independent","sure":1},"followup_resources":{"choice":"text_only","sure":0.949}}`, "0.949", false},
		{"missing score", `{"followup_relation":{"choice":"independent"},"followup_resources":{"choice":"text_only","sure":1}}`, "缺少", false},
		{"one answer", `{"choice":"independent","sure":1}`, "缺少", false},
		{"bad second answer", `{"followup_relation":{"choice":"independent","sure":1},"followup_resources":{"choice":"text_only","sure":2}}`, "缺少", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := Read(q, tc.reply)
			if err != nil {
				t.Fatal(err)
			}
			if ok, why := CanRunApart(a); ok != tc.ok || !strings.Contains(why, tc.why) {
				t.Fatalf("eligible=%t reason=%s", ok, why)
			}
		})
	}
}

func TestCanRunApartRejectsConflictingProbabilities(t *testing.T) {
	a := Answer{Choice: "independent", Sure: .99, Also: map[string]Answer{
		followupResources: {Choice: "text_only", Sure: .98, Odds: map[string]float64{"text_only": .98, "shared": .99}},
	}}
	if ok, why := CanRunApart(a); ok || !strings.Contains(why, "矛盾") {
		t.Fatalf("eligible=%t reason=%s", ok, why)
	}
}
