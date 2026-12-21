package version

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestPrereleasePreservesVersionContract(t *testing.T) {
	v := Current()
	if v.Version != fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) {
		t.Fatal("version field must stay numeric")
	}
	v.Prerelease = "rc.1"
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var old struct {
		Version string `json:"version"`
	}
	var next Info
	if json.Unmarshal(b, &old) != nil || json.Unmarshal(b, &next) != nil || old.Version != v.Version || next.Label() != v.Version+"-rc.1" {
		t.Fatal("version contract diverged")
	}
	var previous Info
	if json.Unmarshal([]byte(`{"version":"0.4.0"}`), &previous) != nil || previous.Label() != "0.4.0" {
		t.Fatal("old version gained a suffix")
	}
}
