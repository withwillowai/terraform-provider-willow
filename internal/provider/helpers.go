package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

func clientFromResource(req resource.ConfigureRequest, resp *resource.ConfigureResponse) *client.Client {
	if req.ProviderData == nil {
		return nil
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *client.Client, got %T", req.ProviderData))
		return nil
	}
	return c
}

func clientFromDataSource(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *client.Client {
	if req.ProviderData == nil {
		return nil
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *client.Client, got %T", req.ProviderData))
		return nil
	}
	return c
}

func stringPtr(v types.String) *string {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	s := v.ValueString()
	return &s
}

func stringOrNull(s *string) types.String {
	if s == nil {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

func rawJSON(v jsontypes.Normalized) json.RawMessage {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	return json.RawMessage(v.ValueString())
}

// syncJSON returns the value to keep in state for a JSON attribute after a
// read. The server fills in fields the user never wrote (defaults, hydrated
// catalog data), so remote counts as unchanged when every key the user wrote
// still has the same value. Otherwise remote wins, which surfaces the drift.
func syncJSON(current jsontypes.Normalized, remote json.RawMessage) jsontypes.Normalized {
	if current.IsNull() || current.IsUnknown() {
		return current
	}
	if len(remote) == 0 || string(remote) == "null" {
		return jsontypes.NewNormalizedNull()
	}
	var want, got any
	if json.Unmarshal([]byte(current.ValueString()), &want) != nil || json.Unmarshal(remote, &got) != nil {
		return compactJSON(remote)
	}
	if reflect.DeepEqual(want, project(got, want)) {
		return current
	}
	return compactJSON(remote)
}

// compactJSON matches the formatting of jsonencode(), so imported values
// compare equal to the configuration that would produce them.
// compactJSON writes raw the way jsonencode() does, with sorted keys, so an
// imported value matches the configuration byte for byte.
func compactJSON(raw []byte) jsontypes.Normalized {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return jsontypes.NewNormalizedValue(string(raw))
	}
	out, err := json.Marshal(v)
	if err != nil {
		return jsontypes.NewNormalizedValue(string(raw))
	}
	return jsontypes.NewNormalizedValue(string(out))
}

// project keeps only the parts of got that shape also has: object keys that
// shape names, and array items by position. Arrays of different length are
// kept whole so the difference shows.
func project(got, shape any) any {
	switch s := shape.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return got
		}
		out := make(map[string]any, len(s))
		for k, sv := range s {
			if gv, ok := g[k]; ok {
				out[k] = project(gv, sv)
			}
		}
		return out
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(s) {
			return got
		}
		out := make([]any, len(g))
		for i := range g {
			out[i] = project(g[i], s[i])
		}
		return out
	case string:
		if g, ok := got.(string); ok && (matchesRedacted(s, g) || (client.IsSecretHint(g) && client.SecretHint(s) == g)) {
			return s
		}
		return got
	default:
		return got
	}
}

// matchesRedacted reports whether value could be what the API redacted into
// redacted, each RedactedValue standing for one non-empty secret.
func matchesRedacted(value, redacted string) bool {
	if !strings.Contains(redacted, client.RedactedValue) {
		return false
	}
	parts := strings.Split(redacted, client.RedactedValue)
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return regexp.MustCompile(`(?s)\A` + strings.Join(parts, ".+") + `\z`).MatchString(value)
}

// keepHintedSecret returns the configured value of key when the API sent its
// secret hint back, and the API's value otherwise so a changed secret shows.
func keepHintedSecret(configured map[string]string, key, remote string) string {
	if v, ok := configured[key]; ok && client.IsSecretHint(remote) && client.SecretHint(v) == remote {
		return v
	}
	return remote
}

func equalFoldValue(v types.String, s string) bool {
	return strings.EqualFold(strings.TrimSpace(v.ValueString()), strings.TrimSpace(s))
}

func setOfStrings(ctx context.Context, values []string) (types.Set, diag.Diagnostics) {
	if values == nil {
		values = []string{}
	}
	return types.SetValueFrom(ctx, types.StringType, values)
}

// stringsOfSet returns nil for a null set, so the API keeps the current list.
func stringsOfSet(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	if set.IsNull() || set.IsUnknown() {
		return nil, nil
	}
	out := []string{}
	diags := set.ElementsAs(ctx, &out, false)
	return out, diags
}
