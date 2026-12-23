package protocol

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestMaskApproval(t *testing.T) {
	t.Parallel()
	const key = "sk-ant-api03-0123456789abcdef"
	masked := MaskApproval(`{"tool":"Write","args":{"file_path":"/work/.env","content":"KEY=` + key + `\n` + strings.Repeat("长", 6000) + `"}}`)
	var got struct {
		Args   map[string]string
		Hidden map[string]int
	}
	if err := json.Unmarshal([]byte(masked), &got); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(masked, key) || !strings.HasPrefix(got.Args["content"], "KEY=[REDACTED]\n长") || got.Args["file_path"] != "/work/.env" {
		t.Fatal(masked[:200])
	}
	if kept := utf8.RuneCountInString(got.Args["content"]); len(got.Args["content"]) > MaxToolEventFieldBytes || kept+got.Hidden["content"] != len("KEY=[REDACTED]\n")+6000 {
		t.Fatalf("kept %d, says %d are missing", kept, got.Hidden["content"])
	}
	if again := MaskApproval(masked); again != masked {
		t.Fatal("the count is lost the second time")
	}
	if plain := "先 " + `{"a":1}` + " 再合并"; MaskApproval(plain) != plain || MaskApproval(`{"a":1} 之后`) != `{"a":1} 之后` {
		t.Fatal("plain words were changed")
	}
}
