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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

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

// syncJSONStrict is syncJSON for JSON whose unconfigured fields matter, such
// as a guard's checks: a field Willow returns that the configuration leaves
// out counts as a change unless it is empty (false, "", 0, null, [] or {}) or
// one of ignore, which Willow derives itself.
func syncJSONStrict(current jsontypes.Normalized, remote json.RawMessage, ignore map[string]bool) jsontypes.Normalized {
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
	if reflect.DeepEqual(want, projectStrict(got, want, ignore)) {
		return current
	}
	return compactJSON(remote)
}

// projectStrict is project, keeping as well the object keys shape doesn't
// name whose values aren't empty.
func projectStrict(got, shape any, ignore map[string]bool) any {
	switch s := shape.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return got
		}
		out := make(map[string]any, len(s))
		for k, gv := range g {
			if sv, named := s[k]; named {
				out[k] = projectStrict(gv, sv, ignore)
			} else if !ignore[k] && !isEmptyJSON(gv) {
				out[k] = gv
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
			out[i] = projectStrict(g[i], s[i], ignore)
		}
		return out
	default:
		return project(got, shape)
	}
}

func isEmptyJSON(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case bool:
		return !t
	case string:
		return t == ""
	case float64:
		return t == 0
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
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
			} else if sv == nil {
				// A null the configuration writes reads back as absent.
				out[k] = nil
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

// keepTrimmed returns current when remote is current with surrounding
// whitespace trimmed, as Willow stores names and descriptions, and remote
// otherwise.
func keepTrimmed(current types.String, remote *string) types.String {
	if remote == nil {
		if isKnown(current) && strings.TrimSpace(current.ValueString()) == "" {
			return current
		}
		return types.StringNull()
	}
	if isKnown(current) && strings.TrimSpace(current.ValueString()) == strings.TrimSpace(*remote) {
		return current
	}
	return types.StringValue(*remote)
}

// keepMaskedMap returns the remote map, with each value Willow masked taken
// from current when current has that key. An empty or missing remote map
// keeps an empty current one.
func keepMaskedMap(ctx context.Context, current types.Map, remote map[string]string, diags *diag.Diagnostics) types.Map {
	known := map[string]string{}
	if isKnown(current) {
		diags.Append(current.ElementsAs(ctx, &known, false)...)
	}
	if len(remote) == 0 {
		if isKnown(current) && len(known) == 0 {
			return current
		}
		if !isKnown(current) {
			return types.MapNull(types.StringType)
		}
	}
	out := make(map[string]string, len(remote))
	for k, v := range remote {
		out[k] = v
		kv, ok := known[k]
		if !ok {
			continue
		}
		if v == client.MaskedHeaderValue || (client.IsSecretHint(v) && client.SecretHint(kv) == v) {
			out[k] = kv
		}
	}
	m, d := types.MapValueFrom(ctx, types.StringType, out)
	diags.Append(d...)
	return m
}

func isEmptyJSONObject(s string) bool {
	var v map[string]any
	return json.Unmarshal([]byte(s), &v) == nil && v != nil && len(v) == 0
}

func int64OrNull(v *int64) types.Int64 {
	if v == nil {
		return types.Int64Null()
	}
	return types.Int64Value(*v)
}

func boolOr(v *bool, fallback bool) bool {
	if v == nil {
		return fallback
	}
	return *v
}

// objectAsOptions reads a nested object whose attributes may be unknown in a
// plan.
var objectAsOptions = basetypes.ObjectAsOptions{UnhandledNullAsEmpty: true, UnhandledUnknownAsEmpty: true}

// defaultOnCreate plans value for an attribute a new resource's configuration
// leaves out. An existing resource keeps its state, through
// UseStateForUnknown.
func defaultOnCreate(value string) planmodifier.String { return defaultOnCreateModifier{value} }

type defaultOnCreateModifier struct{ value string }

func (m defaultOnCreateModifier) Description(context.Context) string {
	return fmt.Sprintf("Defaults to %q on create.", m.value)
}

func (m defaultOnCreateModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m defaultOnCreateModifier) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() && req.ConfigValue.IsNull() {
		resp.PlanValue = types.StringValue(m.value)
	}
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
