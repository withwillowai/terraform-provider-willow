package provider

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

var queryValueRE = regexp.MustCompile(`([?&][\w-]+=)[^&"]+`)

var secretSettingRE = regexp.MustCompile(`(?i)key|token|secret|password|credential|authorization`)

// isSecretSetting reports whether mcp-s-app returns a connector setting masked.
func isSecretSetting(name string) bool {
	switch name {
	case "authorizationHost", "developmentCredentials":
		return false
	case "accessCode":
		return true
	}
	return secretSettingRE.MatchString(name)
}

// fakeWillow mimics the Admin API behaviour the provider relies on: header
// values come back masked, URL query values in mcp_proxy come back redacted,
// names and descriptions are trimmed, toolkits are created as drafts, a
// published MCP server can't be deleted, and slug_conflict=error answers 409.
type fakeWillow struct {
	mu       sync.Mutex
	servers  map[string]map[string]any // by slug
	groups   map[string]map[string]any // by id
	toolkits map[string]map[string]any // by id
	guards   map[string]map[string]any // by id
	// gateways keeps the order the API lists them in.
	gateways   []map[string]any
	defaultRun string
	agents     map[string]map[string]any // by id
	admins     []map[string]any
	roles      map[string]map[string]any // by id
	settings   map[string]map[string]any // by API path
	policies   map[string]map[string]any // by id
	userIDs    map[string]string         // by email
	// serverPatches and guardPatches hold every PATCH body, as sent.
	serverPatches  []map[string]any
	guardPatches   []map[string]any
	toolkitPatches []map[string]any
	// agentSecretWrites records the triggers and settings each agent write sent.
	agentSecretWrites []map[string]any
	agentCreates      []map[string]any
	// agentDrafts turns on the Agent Drafts beta.
	agentDrafts bool
	// agentIgnoresLive is a Willow from before ?live=true.
	agentIgnoresLive bool
	// agentRunsOnWrite runs each trigger right before every agent write.
	agentRunsOnWrite bool
	// agentsNeedApproval files new agents as requests an approver must move.
	agentsNeedApproval bool
	// groupGainsServerOnWrite adds a new MCP server to each group as it is
	// updated, as auto_assign_mcps does for a server created meanwhile.
	groupGainsServerOnWrite bool
	// denyToolkitPublish answers 403 to a toolkit status change.
	denyToolkitPublish bool
	// serverNoAutoSyncDefault creates MCP servers without autoSyncTools, as
	// db-service does for an org without the tool auto-update beta.
	serverNoAutoSyncDefault bool
	// plainSettings returns secret connector settings as stored, as mcp-s-app
	// did before it masked them.
	plainSettings bool
	// failServerDelete answers 500 to an MCP server delete.
	failServerDelete bool
	// failToolSettings answers 500 to an MCP server's tool settings.
	failToolSettings bool
	// unpublishMergesDraft merges a pending draft into an MCP server as it is
	// unpublished, as db-service does.
	unpublishMergesDraft bool
	// onServerDelete runs when an MCP server delete arrives.
	onServerDelete func()
	srv            *httptest.Server
}

const fakeToken = "wxt_test"

func newFakeWillow(t *testing.T) *fakeWillow {
	f := &fakeWillow{
		servers:    map[string]map[string]any{},
		groups:     map[string]map[string]any{},
		toolkits:   map[string]map[string]any{},
		guards:     map[string]map[string]any{},
		gateways:   []map[string]any{{"id": "gw_home", "type": "withwillow"}},
		defaultRun: "gw_home",
		agents:     map[string]map[string]any{},
		admins:     []map[string]any{{"id": newID(), "name": "Root", "email": "root@acme.com", "role": "owner", "role_id": nil}},
		roles:      map[string]map[string]any{},
		settings:   map[string]map[string]any{},
		policies:   map[string]map[string]any{},
		userIDs:    map[string]string{},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func errJSON(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (f *fakeWillow) handle(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+fakeToken {
		errJSON(w, 401, "Unauthorized")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	var body map[string]any
	if r.Body != nil && (r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodPut) {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	q := r.URL.Query()

	if rest, ok := strings.CutPrefix(r.URL.Path, "/api/admin/gateway"); ok {
		f.gatewaysRoute(w, r.Method, strings.TrimPrefix(rest, "/"), body)
		return
	}
	if rest, ok := strings.CutPrefix(r.URL.Path, "/api/org-roles"); ok {
		f.rolesRoute(w, r.Method, strings.TrimPrefix(rest, "/"), body)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/admin/settings/") {
		f.settingsRoute(w, r.Method, r.URL.Path, body)
		return
	}
	if r.URL.Path == "/api/admin/admin-users" {
		f.adminsRoute(w, r.Method, q.Get("email"), body)
		return
	}
	if rest, ok := strings.CutPrefix(r.URL.Path, "/api/background-agents"); ok {
		f.agentsRoute(w, r.Method, strings.TrimPrefix(rest, "/"), r.URL.Query().Get("live") == "true", body)
		return
	}

	if rest, ok := strings.CutPrefix(r.URL.Path, "/api/unified-policies"); ok {
		f.policiesRoute(w, r.Method, strings.TrimPrefix(rest, "/"), q.Get("type"))
		return
	}
	if rest, ok := strings.CutPrefix(r.URL.Path, "/api/groups/"); ok {
		f.groupAccessRoute(w, r.Method, rest)
		return
	}

	switch r.URL.Path {
	case "/api/mcp-servers":
		f.mcpServers(w, r.Method, q.Get("slug"), body)
	case "/api/groups":
		f.groupsRoute(w, r.Method, q, body)
	case "/api/toolkits":
		f.toolkitsRoute(w, r.Method, q, body)
	case "/api/guards":
		f.guardsRoute(w, r.Method, q, body)
	default:
		errJSON(w, 404, "no route")
	}
}

func (f *fakeWillow) mcpServers(w http.ResponseWriter, method, slug string, body map[string]any) {
	switch method {
	case http.MethodGet:
		s, ok := f.servers[slug]
		if !ok {
			errJSON(w, 404, "MCP server not found: "+slug)
			return
		}
		out := map[string]any{}
		for k, v := range s {
			out[k] = v
		}
		if rs, ok := s["request_settings"].(map[string]any); ok {
			// Like mcp-s-app: every header value is masked, and only the
			// fields the public API knows are returned.
			masked := map[string]any{}
			for _, k := range []string{"baseUrl", "settings", "proxySettings", "timeoutMs", "maxResponseChars"} {
				if v, ok := rs[k]; ok {
					masked[k] = v
				}
			}
			if settings, ok := rs["settings"].(map[string]any); ok {
				ms := map[string]any{}
				for k, v := range settings {
					if !f.plainSettings && isSecretSetting(k) {
						v = client.MaskedHeaderValue
					}
					ms[k] = v
				}
				masked["settings"] = ms
			}
			mh := []any{}
			if hs, ok := rs["headers"].([]any); ok {
				for _, h := range hs {
					hm := h.(map[string]any)
					mh = append(mh, map[string]any{"key": hm["key"], "value": client.MaskedHeaderValue})
				}
			}
			masked["headers"] = mh
			out["request_settings"] = masked
		}
		delete(out, "draft")
		delete(out, "listed_tools")
		out["draft_pending"] = s["status"] == "active" && s["draft"] != nil
		if p, ok := s["mcp_proxy"].(string); ok {
			out["mcp_proxy"] = queryValueRE.ReplaceAllString(p, "${1}"+client.RedactedValue)
		}
		if a, ok := s["auth_settings"].(map[string]any); ok {
			safe := map[string]any{}
			for _, k := range []string{"authType", "clientId", "authUrl", "tokenUrl", "howtoMarkdown", "scopes", "apiKeyResetDeadline"} {
				if v, ok := a[k]; ok {
					safe[k] = v
				}
			}
			out["auth_settings"] = safe
		}
		writeJSON(w, 200, map[string]any{"data": out})
	case http.MethodPost:
		slug, _ := body["slug"].(string)
		if _, exists := f.servers[slug]; exists && body["slug_conflict"] == "error" {
			errJSON(w, 409, "slug taken")
			return
		}
		status, _ := body["status"].(string)
		if status == "" {
			status = "active"
		}
		// Like mcp-s-app: the request settings left out get defaults.
		rs, _ := body["request_settings"].(map[string]any)
		if rs == nil {
			rs = map[string]any{}
		}
		if rs["headers"] == nil {
			rs["headers"] = []any{}
		}
		if rs["settings"] == nil {
			rs["settings"] = map[string]any{}
		}
		if rs["proxySettings"] == nil && f.serverNoAutoSyncDefault {
			rs["proxySettings"] = map[string]any{"disablePrompts": false, "disableResources": false, "disableTools": false, "localMcp": false}
		}
		if rs["proxySettings"] == nil {
			rs["proxySettings"] = map[string]any{
				"autoSyncTools": true, "disablePrompts": false, "disableResources": false, "disableTools": false, "localMcp": false,
			}
		}
		description, _ := body["description"].(string)
		s := map[string]any{
			"id": newID(), "slug": slug, "name": trimmed(body["name"]), "description": strings.TrimSpace(description),
			"logo_url": trimmed(body["logo_url"]), "status": status, "mcp_proxy": prettify(body["mcp_proxy"]), "connector_id": client.ProxyConnectorID,
			"auth_settings": body["auth_settings"], "request_settings": rs,
			"metadata": body["metadata"], "managed_by": body["managed_by"],
			"gateway_id": body["gateway_id"], "oauth_on_gateway": body["oauth_on_gateway"] == true,
		}
		if c, _ := body["connector_id"].(string); c != "" && c != client.ProxyConnectorID {
			// Like mcp-s-app: a connector server is seeded from its connector.
			s["connector_id"] = c
			if s["logo_url"] == nil {
				s["logo_url"] = c + ".svg"
			}
			if rs, ok := s["request_settings"].(map[string]any); ok {
				if _, set := rs["baseUrl"]; !set {
					rs["baseUrl"] = ""
				}
			}
		}
		f.servers[slug] = s
		writeJSON(w, 201, map[string]any{"data": map[string]any{"slug": slug}})
	case http.MethodPatch:
		s, ok := f.servers[slug]
		if !ok {
			errJSON(w, 404, "Integration not found")
			return
		}
		f.serverPatches = append(f.serverPatches, cloneJSON(body))
		// Like mcp-s-db-service: settings apply live, and only to tools the
		// server lists ("listed_tools"). An entry that sets nothing isn't stored.
		if sent, ok := body["tool_settings"].(map[string]any); ok {
			if f.failToolSettings {
				errJSON(w, 500, "Failed to set the tools")
				return
			}
			listed, _ := s["listed_tools"].([]string)
			applied := map[string]any{}
			for tool, v := range sent {
				if fields, _ := v.(map[string]any); len(fields) > 0 && slices.Contains(listed, tool) {
					applied[tool] = fields
				}
			}
			s["tool_settings"] = applied
			delete(body, "tool_settings")
		}
		// A published server keeps content edits in its draft unless the
		// caller publishes them.
		publish := body["publish"] == true
		delete(body, "publish")
		editsDraft := false
		for _, k := range []string{"name", "description", "logo_url", "mcp_proxy", "request_settings"} {
			_, sent := body[k]
			editsDraft = editsDraft || sent
		}
		if publish && editsDraft && s["status"] == "active" && s["draft"] != nil {
			writeJSON(w, 409, map[string]string{"code": "DRAFT_PENDING", "message": "This MCP server has unpublished changes made in the dashboard."})
			return
		}
		// Like mcp-s-app: a published server keeps its gateway, though it may
		// pin the default it already runs on.
		effective := func(g any) any {
			if g == nil || g == "" {
				return f.defaultRun
			}
			return g
		}
		if g, sent := body["gateway_id"]; sent && effective(g) != effective(s["gateway_id"]) && s["status"] == "active" {
			writeJSON(w, 409, map[string]string{"code": "GATEWAY_LOCKED", "message": "a published MCP server can't move to another gateway"})
			return
		}
		if draft, ok := s["draft"].(map[string]any); ok && f.unpublishMergesDraft && s["status"] == "active" && body["status"] == "draft" {
			for k, v := range draft {
				s[k] = v
			}
			delete(s, "draft")
		}
		for k, v := range body {
			live := k == "status" || k == "managed_by" || k == "auth_settings" || k == "gateway_id" || k == "oauth_on_gateway" || k == "metadata"
			if s["status"] == "active" && !publish && !live {
				continue
			}
			if k == "mcp_proxy" {
				if p, _ := v.(string); strings.Contains(p, client.RedactedValue) {
					v = s["mcp_proxy"]
				}
				v = prettify(v)
			}
			if k == "request_settings" {
				v = patchRequestSettings(s["request_settings"], v, s["managed_by"] == "terraform" || body["managed_by"] == "terraform")
			}
			if k == "auth_settings" {
				v = patchAuthSettings(s["auth_settings"], v)
			}
			if k == "name" || k == "description" || k == "logo_url" {
				v = trimmed(v)
			}
			s[k] = v
		}
		writeJSON(w, 200, map[string]any{"data": map[string]any{"slug": slug}})
	case http.MethodDelete:
		s, ok := f.servers[slug]
		if !ok {
			errJSON(w, 404, "Integration not found")
			return
		}
		if s["status"] == "active" {
			writeJSON(w, 409, map[string]string{"code": "INTEGRATION_PUBLISHED", "error": "Unpublish the MCP server before deleting it"})
			return
		}
		if f.onServerDelete != nil {
			f.onServerDelete()
		}
		if f.failServerDelete {
			errJSON(w, 500, "Failed to delete MCP server")
			return
		}
		delete(f.servers, slug)
		writeJSON(w, 200, map[string]string{"message": "deleted"})
	}
}

// patchRequestSettings mirrors mcp-s-app's applyRequestSettingsPatch: a
// Terraform-managed server has the fields the public API expresses replaced
// and keeps the rest; headers left out are kept, and a header sent back
// masked keeps its stored value.
func patchRequestSettings(prev, next any, replace bool) any {
	stored, _ := prev.(map[string]any)
	sent, _ := next.(map[string]any)
	if sent == nil {
		return prev
	}
	out := map[string]any{}
	expressed := map[string]bool{"baseUrl": true, "settings": true, "timeoutMs": true, "maxResponseChars": true, "proxySettings": true}
	for k, v := range stored {
		if !replace || !expressed[k] {
			out[k] = v
		}
	}
	for k, v := range sent {
		if k == "headers" || k == "proxySettings" {
			continue
		}
		out[k] = v
	}
	if settings, ok := sent["settings"].(map[string]any); ok {
		storedSettings, _ := stored["settings"].(map[string]any)
		for k, v := range settings {
			if sv, ok := storedSettings[k]; ok && v == client.MaskedHeaderValue {
				settings[k] = sv
			}
		}
	}
	if ps, ok := sent["proxySettings"].(map[string]any); ok {
		merged := map[string]any{}
		storedPS, _ := stored["proxySettings"].(map[string]any)
		for k, v := range storedPS {
			if !replace || !map[string]bool{"disableTools": true, "disableResources": true, "disablePrompts": true, "autoSyncTools": true, "localMcp": true}[k] {
				merged[k] = v
			}
		}
		for k, v := range ps {
			merged[k] = v
		}
		out["proxySettings"] = merged
	}
	storedHeaders := map[string]any{}
	if hs, ok := stored["headers"].([]any); ok {
		for _, h := range hs {
			hm := h.(map[string]any)
			storedHeaders[hm["key"].(string)] = hm["value"]
		}
	}
	if hs, ok := sent["headers"].([]any); ok {
		for _, h := range hs {
			hm := h.(map[string]any)
			if v, ok := storedHeaders[hm["key"].(string)]; ok && hm["value"] == client.MaskedHeaderValue {
				hm["value"] = v
			}
		}
		out["headers"] = hs
	} else {
		out["headers"] = stored["headers"]
	}
	return out
}

// patchAuthSettings mirrors mcp-s-app: the same auth type keeps the stored
// fields the caller left out, a new type replaces them all.
func patchAuthSettings(prev, next any) any {
	stored, _ := prev.(map[string]any)
	sent, _ := next.(map[string]any)
	if sent == nil || stored == nil || stored["authType"] != sent["authType"] {
		return next
	}
	out := map[string]any{}
	for k, v := range stored {
		out[k] = v
	}
	for k, v := range sent {
		out[k] = v
	}
	return out
}

func trimmed(v any) any {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return v
}

func cloneJSON(v map[string]any) map[string]any {
	b, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func prettify(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	var parsed any
	if json.Unmarshal([]byte(s), &parsed) != nil {
		return v
	}
	out, _ := json.MarshalIndent(parsed, "", "  ")
	return string(out)
}

func (f *fakeWillow) groupsRoute(w http.ResponseWriter, method string, q map[string][]string, body map[string]any) {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	byName := func(name string) map[string]any {
		for _, g := range f.groups {
			if g["name"] == name {
				return g
			}
		}
		return nil
	}
	validate := func(key string, store func(string) bool) bool {
		ids, _ := body[key].([]any)
		for _, id := range ids {
			if !store(id.(string)) {
				errJSON(w, 404, fmt.Sprintf("Not found: %v", id))
				return false
			}
		}
		return true
	}
	serverExists := func(id string) bool {
		for _, s := range f.servers {
			if s["id"] == id {
				return true
			}
		}
		return false
	}
	toolkitExists := func(id string) bool { _, ok := f.toolkits[id]; return ok }
	applyMembers := func(g map[string]any) {
		if v, ok := body["mcp_server_ids"]; ok {
			g["integration_ids"] = v
		}
		if v, ok := body["toolkit_ids"]; ok {
			g["toolkit_ids"] = v
		}
	}
	mergeSettings := func(g map[string]any) {
		s, _ := g["settings"].(map[string]any)
		if s == nil {
			s = map[string]any{}
		}
		if in, ok := body["settings"].(map[string]any); ok {
			for k, v := range in {
				s[k] = v
			}
		}
		g["settings"] = s
	}

	switch method {
	case http.MethodGet:
		out := []any{}
		for _, g := range f.groups {
			if id := get("id"); id != "" && g["id"] != id {
				continue
			}
			if s := get("search"); s != "" && !strings.Contains(strings.ToLower(g["name"].(string)), strings.ToLower(s)) {
				continue
			}
			out = append(out, g)
		}
		writeJSON(w, 200, map[string]any{"data": out})
	case http.MethodPost:
		if byName(body["name"].(string)) != nil {
			errJSON(w, 409, "A group with this name already exists")
			return
		}
		if !validate("mcp_server_ids", serverExists) || !validate("toolkit_ids", toolkitExists) {
			return
		}
		g := map[string]any{"id": newID(), "name": body["name"], "integration_ids": []any{}, "toolkit_ids": []any{}, "managed_by": body["managed_by"]}
		mergeSettings(g)
		applyMembers(g)
		f.groups[g["id"].(string)] = g
		writeJSON(w, 201, map[string]any{"data": g})
	case http.MethodPatch:
		g := byName(get("name"))
		if g == nil {
			errJSON(w, 404, "Group not found")
			return
		}
		if !validate("mcp_server_ids", serverExists) || !validate("toolkit_ids", toolkitExists) {
			return
		}
		if n, ok := body["name"]; ok {
			g["name"] = n
		}
		if m, ok := body["managed_by"]; ok {
			g["managed_by"] = m
		}
		mergeSettings(g)
		applyMembers(g)
		if f.groupGainsServerOnWrite {
			g["integration_ids"] = append(g["integration_ids"].([]any), newID())
		}
		writeJSON(w, 200, map[string]any{"data": g})
	case http.MethodDelete:
		g := byName(get("name"))
		if g == nil {
			errJSON(w, 404, "Group not found")
			return
		}
		if s, _ := g["settings"].(map[string]any); s["scimExternalId"] != nil {
			errJSON(w, 409, "This group is managed by your identity provider via SCIM.")
			return
		}
		delete(f.groups, g["id"].(string))
		writeJSON(w, 200, map[string]string{"message": "deleted"})
	}
}

// groupAccessRoute serves PUT and DELETE /api/groups/<name>/<kind>/<id>.
func (f *fakeWillow) groupAccessRoute(w http.ResponseWriter, method, rest string) {
	parts := strings.Split(rest, "/")
	if len(parts) < 3 {
		errJSON(w, 404, "no route")
		return
	}
	name := strings.Join(parts[:len(parts)-2], "/")
	kind, id := parts[len(parts)-2], parts[len(parts)-1]
	key := map[string]string{"integrations": "integration_ids", "toolkits": "toolkit_ids"}[kind]
	if key == "" {
		errJSON(w, 404, "no route")
		return
	}
	var g map[string]any
	for _, candidate := range f.groups {
		if candidate["name"] == name {
			g = candidate
		}
	}
	if g == nil {
		errJSON(w, 404, "Group not found: "+name)
		return
	}
	current, _ := g[key].([]any)
	kept := []any{}
	for _, v := range current {
		if v != id {
			kept = append(kept, v)
		}
	}
	switch method {
	case http.MethodPut:
		exists := false
		if kind == "toolkits" {
			_, exists = f.toolkits[id]
		} else {
			for _, s := range f.servers {
				exists = exists || s["id"] == id
			}
		}
		if !exists {
			errJSON(w, 404, "Not found: "+id)
			return
		}
		g[key] = append(kept, id)
	case http.MethodDelete:
		g[key] = kept
	default:
		errJSON(w, 405, "method not allowed")
		return
	}
	writeJSON(w, 200, map[string]any{"data": map[string]bool{"success": true}})
}

func (f *fakeWillow) toolkitsRoute(w http.ResponseWriter, method string, q map[string][]string, body map[string]any) {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	bySlug := func(slug string) map[string]any {
		for _, t := range f.toolkits {
			if t["slug"] == slug {
				return t
			}
		}
		return nil
	}
	wrap := func(t map[string]any, key string) {
		if v, ok := body[key]; ok {
			t[key] = map[string]any{"items": v}
		}
	}
	switch method {
	case http.MethodGet:
		out := []any{}
		for _, t := range f.toolkits {
			if id := get("id"); id != "" && t["id"] != id {
				continue
			}
			if s := get("search"); s != "" && !strings.Contains(t["slug"].(string), s) {
				continue
			}
			out = append(out, t)
		}
		writeJSON(w, 200, map[string]any{"data": out, "pagination": map[string]any{"hasMore": false}})
	case http.MethodPost:
		description, _ := body["description"].(string)
		t := map[string]any{
			"id": newID(), "slug": body["slug"], "name": trimmed(body["name"]), "description": strings.TrimSpace(description),
			"status": "draft", "integration_tools": body["integration_tools"], "managed_by": body["managed_by"],
		}
		wrap(t, "prompts")
		wrap(t, "resources")
		f.toolkits[t["id"].(string)] = t
		writeJSON(w, 201, map[string]any{"data": t})
	case http.MethodPatch:
		t := bySlug(get("slug"))
		if t == nil {
			errJSON(w, 404, "Toolkit not found")
			return
		}
		f.toolkitPatches = append(f.toolkitPatches, cloneJSON(body))
		if _, publishing := body["status"]; publishing && f.denyToolkitPublish {
			errJSON(w, 403, "Missing permission: toolkits:publish")
			return
		}
		for k, v := range body {
			if k == "prompts" || k == "resources" {
				continue
			}
			if k == "name" || k == "description" {
				v = trimmed(v)
			}
			t[k] = v
		}
		wrap(t, "prompts")
		wrap(t, "resources")
		writeJSON(w, 200, map[string]any{"data": t})
	case http.MethodDelete:
		t := bySlug(get("slug"))
		if t == nil {
			errJSON(w, 404, "Toolkit not found")
			return
		}
		delete(f.toolkits, t["id"].(string))
		writeJSON(w, 200, map[string]string{"message": "deleted"})
	}
}

func (f *fakeWillow) guardsRoute(w http.ResponseWriter, method string, q map[string][]string, body map[string]any) {
	id := ""
	if v := q["id"]; len(v) > 0 {
		id = v[0]
	}
	switch method {
	case http.MethodGet:
		out := []any{}
		for _, g := range f.guards {
			out = append(out, g)
		}
		writeJSON(w, 200, map[string]any{"data": out, "pagination": map[string]any{"hasMore": false}})
	case http.MethodPost:
		// Like mcp-s-app: a new guard is a draft that blocks at 5 unless the
		// caller says otherwise.
		g := map[string]any{"id": newID(), "scope": nil, "message": nil, "status": "draft", "action": "block", "threshold": float64(5), "description": ""}
		for k, v := range body {
			g[k] = v
		}
		g["name"], g["description"] = trimmed(g["name"]), trimmed(g["description"])
		numericAsString(g, "threshold")
		// The real API hydrates checks with fields the caller never sent.
		if checks, ok := g["checks"].([]any); ok {
			for _, c := range checks {
				c.(map[string]any)["disabled"] = false
			}
		}
		f.guards[g["id"].(string)] = g
		writeJSON(w, 201, map[string]any{"data": g})
	case http.MethodPatch:
		g, ok := f.guards[id]
		if !ok {
			errJSON(w, 404, "Guard not found")
			return
		}
		f.guardPatches = append(f.guardPatches, cloneJSON(body))
		for k, v := range body {
			if k == "name" || k == "description" {
				v = trimmed(v)
			}
			g[k] = v
		}
		numericAsString(g, "threshold")
		writeJSON(w, 200, map[string]any{"data": g})
	case http.MethodDelete:
		if _, ok := f.guards[id]; !ok {
			// Like mcp-s-app: deleting a missing guard is a 400.
			errJSON(w, 400, "Failed to delete guard")
			return
		}
		delete(f.guards, id)
		writeJSON(w, 200, map[string]string{"message": "deleted"})
	}
}

// numericAsString mimics Postgres numeric columns, which the API returns as strings.
func numericAsString(row map[string]any, key string) {
	if v, ok := row[key].(float64); ok {
		row[key] = strconv.FormatFloat(v, 'f', -1, 64)
	}
}

func (f *fakeWillow) publicGateway(g map[string]any) map[string]any {
	out := map[string]any{"is_default_run": g["id"] == f.defaultRun}
	for k, v := range g {
		if k != "auth_secret" {
			out[k] = v
		}
	}
	return out
}

// gatewaysRoute mimics /api/admin/gateway: the secret is returned only on
// create, URLs are stored without a trailing slash, and removing the default
// moves it to the first remaining gateway.
func (f *fakeWillow) gatewaysRoute(w http.ResponseWriter, method, rest string, body map[string]any) {
	id, action, _ := strings.Cut(rest, "/")
	index := -1
	for i, g := range f.gateways {
		if g["id"] == id {
			index = i
		}
	}
	if id != "" && index < 0 {
		errJSON(w, 404, "Gateway not found")
		return
	}
	switch {
	case id == "" && method == http.MethodGet:
		out := []any{}
		for _, g := range f.gateways {
			out = append(out, f.publicGateway(g))
		}
		writeJSON(w, 200, map[string]any{"data": out})
	case id == "" && method == http.MethodPost:
		g := map[string]any{"id": "gw_" + newID()[:8], "type": "external", "auth_secret": newID()}
		if body["tunnel"] == true {
			g["id"] = "gw_tun_" + newID()[:8]
			g["tunnel"] = true
			g["value"] = "https://acme.mcp-s.com/mcp/tunnel/" + g["id"].(string)
		} else {
			u, _ := body["url"].(string)
			g["value"] = strings.TrimRight(strings.TrimSpace(u), "/")
			for _, existing := range f.gateways {
				if existing["value"] == g["value"] {
					errJSON(w, 409, "A gateway with this URL already exists")
					return
				}
			}
			if body["isolated"] == true {
				g["isolated"] = true
			}
		}
		if l, _ := body["label"].(string); l != "" {
			g["label"] = l
		}
		f.gateways = append(f.gateways, g)
		if body["set_default"] == true {
			f.defaultRun = g["id"].(string)
		}
		out := f.publicGateway(g)
		out["auth_secret"] = g["auth_secret"]
		writeJSON(w, 201, map[string]any{"data": out})
	case action == "default" && method == http.MethodPost:
		f.defaultRun = id
		writeJSON(w, 200, map[string]any{"data": f.publicGateway(f.gateways[index])})
	case action == "" && method == http.MethodPatch:
		g := f.gateways[index]
		if l, _ := body["label"].(string); l != "" {
			g["label"] = l
		} else {
			delete(g, "label")
		}
		writeJSON(w, 200, map[string]any{"data": f.publicGateway(g)})
	case action == "" && method == http.MethodDelete:
		f.gateways = append(f.gateways[:index], f.gateways[index+1:]...)
		if len(f.gateways) == 0 {
			f.gateways = []map[string]any{{"id": "gw_" + newID()[:8], "type": "withwillow"}}
		}
		if f.defaultRun == id {
			f.defaultRun = f.gateways[0]["id"].(string)
		}
		writeJSON(w, 200, map[string]any{"data": map[string]any{"default_run_gateway_id": f.defaultRun}})
	default:
		errJSON(w, 405, "method not allowed")
	}
}

// agentsRoute mimics /api/background-agents: the secret is returned only on
// create, triggers come back with fields the caller never sent, settings
// merge, and each capabilities list sent replaces the stored one. Webhook and
// output destination secrets are write-only. With agentDrafts on, an edit
// to an agent without ?live=true goes to its draft, which reads show.
func (f *fakeWillow) agentsRoute(w http.ResponseWriter, method, rest string, live bool, body map[string]any) {
	live = live && !f.agentIgnoresLive
	public := func(a map[string]any) map[string]any {
		view := a
		var draftInfo map[string]any
		if d, _ := a["draft"].(map[string]any); d != nil && !live {
			view = cloneJSON(a)
			var changed []any
			for k, v := range d {
				view[k] = v
				changed = append(changed, k)
			}
			draftInfo = map[string]any{"changed_keys": changed}
		}
		out := cloneJSON(view)
		delete(out, "secret")
		delete(out, "draft")
		if draftInfo != nil {
			out["draft"] = draftInfo
		}
		if ts, ok := out["triggers"].([]any); ok {
			for _, t := range ts {
				if wh, _ := t.(map[string]any)["webhook"].(map[string]any); wh != nil {
					_, has := wh["secret"]
					delete(wh, "secret")
					wh["has_secret"] = has
				}
			}
		}
		if st, _ := out["settings"].(map[string]any); st != nil {
			if ds, ok := st["output_destinations"].([]any); ok {
				for _, d := range ds {
					dm := d.(map[string]any)
					_, has := dm["secret"]
					delete(dm, "secret")
					dm["has_secret"] = has
				}
			}
		}
		return out
	}
	keepSecrets := func(a map[string]any) {
		for _, k := range []string{"triggers", "settings"} {
			if v, ok := body[k]; ok {
				f.agentSecretWrites = append(f.agentSecretWrites, cloneJSON(map[string]any{k: v}))
			}
		}
		prior := map[string]any{}
		if ts, ok := a["triggers"].([]any); ok {
			for _, t := range ts {
				tm := t.(map[string]any)
				if wh, _ := tm["webhook"].(map[string]any); wh != nil && wh["secret"] != nil {
					prior[fmt.Sprint("trigger:", tm["id"])] = wh["secret"]
				}
			}
		}
		if ts, ok := body["triggers"].([]any); ok {
			for _, t := range ts {
				tm := t.(map[string]any)
				if wh, _ := tm["webhook"].(map[string]any); wh != nil {
					delete(wh, "has_secret")
					if wh["secret"] == nil && prior[fmt.Sprint("trigger:", tm["id"])] != nil {
						wh["secret"] = prior[fmt.Sprint("trigger:", tm["id"])]
					}
				}
			}
		}
	}
	hydrate := func(a map[string]any) {
		if ts, ok := a["triggers"].([]any); ok {
			for _, t := range ts {
				if tm := t.(map[string]any); tm["enabled"] == nil {
					tm["enabled"] = true
				}
			}
		}
	}
	merge := func(a map[string]any) {
		for k, v := range body {
			switch k {
			case "settings":
				s, _ := a["settings"].(map[string]any)
				for sk, sv := range v.(map[string]any) {
					s[sk] = sv
				}
			case "capabilities":
				c, _ := a["capabilities"].(map[string]any)
				for ck, cv := range v.(map[string]any) {
					c[ck] = cv
				}
			default:
				a[k] = v
			}
		}
		hydrate(a)
	}

	if slug, ok := strings.CutPrefix(rest, "by-slug/"); ok {
		for _, a := range f.agents {
			if a["slug"] == slug {
				writeJSON(w, 200, map[string]any{"data": public(a)})
				return
			}
		}
		errJSON(w, 404, "Background agent not found")
		return
	}
	if rest == "" && method == http.MethodPost {
		for _, a := range f.agents {
			if a["slug"] == body["slug"] {
				errJSON(w, 409, "slug taken")
				return
			}
		}
		a := map[string]any{
			"id": newID(), "status": "active", "platform": "custom", "owner_ids": []any{},
			"platform_config": map[string]any{}, "triggers": []any{}, "secret": "agent-secret-" + newID()[:6],
			"capabilities": map[string]any{"tools": []any{}, "skills": []any{}, "rules": []any{}},
			"settings":     map[string]any{"memory": map[string]any{"enabled": false}},
		}
		f.agentCreates = append(f.agentCreates, cloneJSON(body))
		keepSecrets(a)
		merge(a)
		if f.agentsNeedApproval {
			a["status"] = "pending_approval"
		}
		f.agents[a["id"].(string)] = a
		out := public(a)
		out["secret"] = a["secret"]
		writeJSON(w, 201, map[string]any{"data": out})
		return
	}
	a, ok := f.agents[rest]
	if !ok {
		errJSON(w, 404, "Background agent not found")
		return
	}
	switch method {
	case http.MethodGet:
		writeJSON(w, 200, map[string]any{"data": public(a)})
	case http.MethodPatch:
		if s, _ := body["slug"].(string); s != "" && s != a["slug"] {
			errJSON(w, 400, "slug can't be changed")
			return
		}
		if f.agentRunsOnWrite {
			if ts, ok := a["triggers"].([]any); ok {
				for _, t := range ts {
					t.(map[string]any)["last_run_at"] = time.Now().Format(time.RFC3339Nano)
				}
			}
		}
		if st, sent := body["status"]; sent && a["status"] == "pending_approval" && st != "pending_approval" {
			errJSON(w, 400, fmt.Sprintf("An agent can't move from pending_approval to %v here.", st))
			return
		}
		keepSecrets(a)
		if f.agentDrafts && !live {
			draft, _ := a["draft"].(map[string]any)
			if draft == nil {
				draft = map[string]any{}
				a["draft"] = draft
			}
			for k, v := range body {
				if k != "managed_by" {
					draft[k] = v
				}
			}
			writeJSON(w, 200, map[string]any{"data": public(a)})
			return
		}
		merge(a)
		writeJSON(w, 200, map[string]any{"data": public(a)})
	case http.MethodDelete:
		delete(f.agents, rest)
		writeJSON(w, 200, map[string]string{"message": "deleted"})
	}
}
