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
		{"redacted secret", `{"url":"https://x/mcp?key=abc"}`, `{"url":"https://x/mcp?key=[redacted]"}`, true},
		{"redacted env", `{"env":{"TOKEN":"abc"}}`, `{"env":{"TOKEN":"[redacted]"}}`, true},
		{"redacted but host changed", `{"url":"https://y/mcp?key=abc"}`, `{"url":"https://x/mcp?key=[redacted]"}`, false},
		{"secret removed", `{"env":{"TOKEN":""}}`, `{"env":{"TOKEN":"[redacted]"}}`, false},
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

func TestCompactJSONMatchesJSONEncode(t *testing.T) {
	got := compactJSON([]byte("{\n  \"type\": \"regex\",\n  \"config\": {\"pattern\": \"<a>\", \"certainty\": 10},\n  \"big\": 12345678901234567890\n}")).ValueString()
	want := `{"big":12345678901234567890,"config":{"certainty":10,"pattern":"\u003ca\u003e"},"type":"regex"}`
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestKeepHintedSecret(t *testing.T) {
	configured := map[string]string{"Authorization": "Bearer a-long-enough-token", "X": "short"}
	cases := []struct{ key, remote, want string }{
		{"Authorization", "••••••••oken", "Bearer a-long-enough-token"},
		{"Authorization", "••••••••abcd", "••••••••abcd"},
		{"X", "••••••••", "short"},
		{"X", "plain", "plain"},
		{"Unknown", "••••••••", "••••••••"},
	}
	for _, c := range cases {
		if got := keepHintedSecret(configured, c.key, c.remote); got != c.want {
			t.Errorf("keepHintedSecret(%s, %q) = %q, want %q", c.key, c.remote, got, c.want)
		}
	}
}
