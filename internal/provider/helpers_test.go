package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
)

func regexpMust(s string) *regexp.Regexp { return regexp.MustCompile(s) }

func TestSyncJSON(t *testing.T) {
	cases := []struct {
		name, current, remote string
		keep                  bool
	}{
		{"same", `{"a":1}`, `{"a":1}`, true},
		{"whitespace", `{"a":1}`, "{\n  \"a\": 1\n}", true},
		{"server added a key", `{"a":1}`, `{"a":1,"b":2}`, true},
		{"server added a key in array item", `[{"id":"x"}]`, `[{"id":"x","disabled":false}]`, true},
		{"value changed", `{"a":1}`, `{"a":2}`, false},
		{"key removed", `{"a":1,"b":2}`, `{"a":1}`, false},
		{"array grew", `[1]`, `[1,2]`, false},
		{"array shrank", `[1,2]`, `[1]`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cur := jsontypes.NewNormalizedValue(c.current)
			got := syncJSON(cur, []byte(c.remote))
			if kept := got.ValueString() == c.current; kept != c.keep {
				t.Fatalf("keep = %v, want %v (got %s)", kept, c.keep, got.ValueString())
			}
		})
	}
}
