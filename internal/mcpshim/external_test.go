package mcpshim

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/protocol"
)

func TestExternalNamesAndSeparateManifest(t *testing.T) {
	desc := "lookup"
	tool := func(name string) connector.Tool {
		return connector.Tool{Name: name, Description: &desc, Schema: json.RawMessage(`{"type":"object"}`)}
	}
	long := strings.Repeat("a", 63)
	list := map[string][]connector.Tool{
		"docs": {tool("read"), tool("search.page"), tool("search_page")},
		"a__b": {tool("c")}, "a": {tool("b__c")},
		long + "1": {tool(long)}, long + "2": {tool(long)},
		"plugin:other": {tool("run")},
	}
	ext := catalog(list)
	if len(ext.tools) != 7 || len(ext.byName) != 7 || ext.byName["docs__read"].tool != "read" {
		t.Fatal(ext.byName)
	}
	valid := regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	for name := range ext.byName {
		if !valid.MatchString(name) || len("mcp__alex_ext__"+name) > 64 {
			t.Fatal(name)
		}
	}
	var out bytes.Buffer
	if err := ServeStdio(t.Context(), strings.NewReader(`{"id":1,"method":"tools/list"}`), &out, "", "test", false, false); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Result struct{ Tools json.RawMessage }
	}
	want, _ := json.Marshal(protocol.RegisteredMCPTools())
	if json.Unmarshal(out.Bytes(), &reply) != nil || !bytes.Equal(want, reply.Result.Tools) {
		t.Fatal("the alex manifest changed")
	}
}
