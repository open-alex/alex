package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// What the Hub says and no page listens for, and why that is right. A name that
// is listened for, or no longer said, has to leave this list.
var unheardEvents = map[string]string{
	"context.compacted":         "keepNotice says thread.updated with the notice itself",
	"knowledge.learning.failed": "the page about it asks again every 15 seconds, as often as this is said",
	"knowledge.patrol.failed":   "it checks once an hour, and its page reads the outcome when it is opened",
	"mission.paused":            "mission.updated follows with the same content",
	"quota.reported":            "QuotaCard asks again every 15 seconds",
	"terminal.ended":            "it stays in the Hub: a terminal has its own stream, and the thread says when it is over",
}

// A browser ignores an event nobody asked for without a word, so a name that is
// only on one side shows up as a page that is out of date.
func TestPagesKnowEveryEventOfTheHub(t *testing.T) {
	root := repoRoot(t)
	device := deviceEvents(t, filepath.Join(root, "internal", "protocol"))
	said := map[string]string{"ready": "ServeSSE", "ping": "ServeSSE"}
	files, err := filepath.Glob(filepath.Join(root, "internal", "hub", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 || !onBus(call.Fun) {
				return true
			}
			where := filepath.Base(file) + ":" + strconv.Itoa(fset.Position(call.Pos()).Line)
			switch name := call.Args[0].(type) {
			case *ast.BasicLit:
				event, _ := strconv.Unquote(name.Value)
				said[event] = where
			case *ast.SelectorExpr:
				if event, ok := device[name.Sel.Name]; ok {
					said[event] = where
				} else if name.Sel.Name == "EventType" { // passed on as the device sent it
					for _, event := range device {
						said[event] = where
					}
				} else {
					t.Errorf("%s: name the event with a string or a constant of internal/protocol, so that this test can read it", where)
				}
			default:
				t.Errorf("%s: name the event with a string or a constant of internal/protocol, so that this test can read it", where)
			}
			return true
		})
	}
	heard := pageEvents(t, filepath.Join(root, "web", "src", "api", "useEvents.ts"))
	for _, event := range slices.Sorted(maps.Keys(said)) {
		if _, excused := unheardEvents[event]; heard[event] == excused {
			if excused {
				t.Errorf("%q is in useEvents.ts. Take it out of unheardEvents.", event)
			} else {
				t.Errorf("%s publishes %q and no page listens. Add it to EVENT_QUERY_KEYS in web/src/api/useEvents.ts with what has to be read again, or to unheardEvents with the reason.", said[event], event)
			}
		}
	}
	for _, event := range slices.Sorted(maps.Keys(heard)) {
		if said[event] == "" {
			t.Errorf("useEvents.ts listens for %q and the Hub never publishes it. Take it out, or correct the name.", event)
		}
	}
	for event := range unheardEvents {
		if said[event] == "" {
			t.Errorf("the Hub no longer publishes %q. Take it out of unheardEvents.", event)
		}
	}
}

func onBus(fun ast.Expr) bool {
	publish, ok := fun.(*ast.SelectorExpr)
	if !ok || publish.Sel.Name != "Publish" {
		return false
	}
	bus, ok := publish.X.(*ast.SelectorExpr)
	return ok && bus.Sel.Name == "bus"
}

// deviceEvents reads the Event… constants.
func deviceEvents(t *testing.T, dir string) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	constant := regexp.MustCompile(`(?m)^\s*(?:const )?(Event[A-Z]\w*)\s*=\s*"([^"]+)"`)
	for _, file := range files {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range constant.FindAllStringSubmatch(string(body), -1) {
			found[m[1]] = m[2]
		}
	}
	if len(found) == 0 {
		t.Fatal("found no events in " + dir)
	}
	return found
}

// pageEvents reads both lists of useEvents.ts: what is read again after an
// event, and what goes to the open conversation as it comes.
func pageEvents(t *testing.T, file string) map[string]bool {
	t.Helper()
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	keys := regexp.MustCompile(`(?s)const EVENT_QUERY_KEYS[^=]*= \{\n(.*?)\n\};`).FindSubmatch(body)
	stream := regexp.MustCompile(`const STREAM_EVENTS = new Set\(\[(.*)\]\);`).FindSubmatch(body)
	if keys == nil || stream == nil {
		t.Fatal("useEvents.ts no longer has EVENT_QUERY_KEYS and STREAM_EVENTS as this test reads them. Teach pageEvents the new form.")
	}
	found := map[string]bool{"ping": true}
	for _, m := range regexp.MustCompile(`(?m)^\s*"?([\w.-]+)"?:`).FindAllSubmatch(keys[1], -1) {
		found[string(m[1])] = true
	}
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllSubmatch(stream[1], -1) {
		found[string(m[1])] = true
	}
	return found
}
