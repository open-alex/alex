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
	const said = MaxApprovalFieldBytes/3 + 100 // characters of three bytes, a little more than fits
	masked := MaskApproval(`{"tool":"Write","args":{"file_path":"/work/.env","content":"KEY=` + key + `\n` + strings.Repeat("长", said) + `"}}`)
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
	if kept := utf8.RuneCountInString(got.Args["content"]); len(got.Args["content"]) > MaxApprovalFieldBytes || got.Hidden["content"] == 0 || kept+got.Hidden["content"] != len("KEY=[REDACTED]\n")+said {
		t.Fatalf("kept %d, says %d are missing", kept, got.Hidden["content"])
	}
	if again := MaskApproval(masked); again != masked {
		t.Fatal("the count is lost the second time")
	}
	// A long file is kept whole, for nobody can approve what he cannot read.
	if file := MaskApproval(`{"tool":"Write","args":{"content":"` + strings.Repeat("长", 20000) + `"}}`); strings.Contains(file, "hidden") || strings.Count(file, "长") != 20000 {
		t.Fatal("part of a long file is missing")
	}
	if plain := "先 " + `{"a":1}` + " 再合并"; MaskApproval(plain) != plain || MaskApproval(`{"a":1} 之后`) != `{"a":1} 之后` {
		t.Fatal("plain words were changed")
	}
}
