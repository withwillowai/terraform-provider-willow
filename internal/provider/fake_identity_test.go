package provider

import (
	"net/http"
	"strings"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

// Admins, roles and organization settings, with the API's guards: the last
// owner can't be removed, an assigned role can't be deleted, enforcing SSO
// needs an SSO provider, and secrets are hinted.

func isOwnerAdmin(a map[string]any) bool {
	return a["role"] == "owner" && a["role_id"] == nil
}

func (f *fakeWillow) findAdmin(email string) (int, map[string]any) {
	for i, a := range f.admins {
		if strings.EqualFold(a["email"].(string), email) {
			return i, a
		}
	}
	return -1, nil
}

func (f *fakeWillow) ownerRemovalBlocked(email string) string {
	_, a := f.findAdmin(email)
	if a == nil || !isOwnerAdmin(a) {
		return ""
	}
	for _, o := range f.admins {
		if isOwnerAdmin(o) && !strings.EqualFold(o["email"].(string), email) {
			return ""
		}
	}
	return email + " is the last owner"
}

func publicAdmin(a map[string]any) map[string]any {
	out := map[string]any{"id": a["id"], "name": a["name"], "email": a["email"], "role": a["role"], "role_id": a["role_id"]}
	if a["role_id"] != nil {
		out["role"] = nil
	}
	return out
}

func (f *fakeWillow) adminsRoute(w http.ResponseWriter, method, email string, body map[string]any) {
	switch method {
	case http.MethodGet:
		out := []map[string]any{}
		for _, a := range f.admins {
			out = append(out, publicAdmin(a))
		}
		writeJSON(w, 200, map[string]any{"data": out})
	case http.MethodPost:
		// Like mcp-s-db-service: emails are unique as written, so another
		// case is a second admin, and names are trimmed.
		for _, a := range f.admins {
			if a["email"] == body["email"] {
				errJSON(w, 409, "admin exists")
				return
			}
		}
		a := map[string]any{"id": newID(), "name": trimmed(body["name"]), "email": body["email"], "role": body["role"], "role_id": body["role_id"]}
		if a["role_id"] != nil {
			a["role"] = "readonly"
		}
		f.admins = append(f.admins, a)
		writeJSON(w, 201, map[string]any{"data": publicAdmin(a)})
	case http.MethodPatch:
		_, a := f.findAdmin(body["email"].(string))
		if a == nil {
			errJSON(w, 404, "Admin not found")
			return
		}
		role, roleID := a["role"], a["role_id"]
		if v, ok := body["role_id"]; ok {
			roleID = v
			if v != nil {
				role = "readonly"
			}
		}
		if v, ok := body["role"]; ok && v != nil {
			role = v
		}
		if !(role == "owner" && roleID == nil) {
			if msg := f.ownerRemovalBlocked(a["email"].(string)); msg != "" {
				errJSON(w, 409, msg)
				return
			}
		}
		a["name"], a["role"], a["role_id"] = trimmed(body["name"]), role, roleID
		writeJSON(w, 200, map[string]any{"data": publicAdmin(a)})
	case http.MethodDelete:
		i, a := f.findAdmin(email)
		if a == nil {
			errJSON(w, 404, "Admin not found")
			return
		}
		// Like mcp-s-db-service: the delete matches the email exactly and
		// answers success when no row matched.
		if a["email"] != email {
			writeJSON(w, 200, map[string]any{"data": map[string]any{"success": true}})
			return
		}
		if msg := f.ownerRemovalBlocked(email); msg != "" {
			errJSON(w, 409, msg)
			return
		}
		f.admins = append(f.admins[:i], f.admins[i+1:]...)
		writeJSON(w, 200, map[string]any{"data": map[string]any{"success": true}})
	}
}

func (f *fakeWillow) rolesRoute(w http.ResponseWriter, method, id string, body map[string]any) {
	switch {
	case method == http.MethodGet && id == "":
		out := []map[string]any{{"id": "owner", "name": "Owner", "scopes": []string{"*"}, "is_template": true}}
		for _, r := range f.roles {
			out = append(out, r)
		}
		writeJSON(w, 200, map[string]any{"data": out})
	case method == http.MethodPost && id == "":
		r := map[string]any{"id": newID(), "name": trimmed(body["name"]), "description": body["description"], "scopes": body["scopes"], "is_template": false}
		f.roles[r["id"].(string)] = r
		writeJSON(w, 201, map[string]any{"data": r})
	case method == http.MethodPatch:
		r, ok := f.roles[id]
		if !ok {
			errJSON(w, 404, "Role not found")
			return
		}
		for k, v := range body {
			if k == "name" {
				v = trimmed(v)
			}
			r[k] = v
		}
		writeJSON(w, 200, map[string]any{"data": r})
	case method == http.MethodDelete:
		if _, ok := f.roles[id]; !ok {
			errJSON(w, 404, "Role not found")
			return
		}
		for _, a := range f.admins {
			if a["role_id"] == id {
				errJSON(w, 409, "Role is still assigned to admins")
				return
			}
		}
		delete(f.roles, id)
		writeJSON(w, 200, map[string]any{"data": map[string]any{"success": true}})
	default:
		errJSON(w, 405, "method not allowed")
	}
}

var settingDefaults = map[string]map[string]any{
	"/api/admin/settings/auth":          {"provider": "default", "oauth_config": map[string]any{}, "enforce_sso": false},
	"/api/admin/settings/ai":            {"provider": "default", "api_key": nil},
	"/api/admin/settings/log-providers": {"transports": []any{}},
	"/api/admin/settings/otlp-export":   {"enabled": false, "api_key": nil, "headers": map[string]any{}, "forward_traces": true, "forward_metrics": true, "forward_logs": true},
}

func hintSecrets(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range t {
			if s, ok := val.(string); ok && (k == "clientSecret" || k == "token" || k == "secretAccessKey") && s != "" {
				out[k] = client.SecretHint(s)
				continue
			}
			out[k] = hintSecrets(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = hintSecrets(t[i])
		}
		return out
	}
	return v
}

func restoreHints(incoming, stored any) any {
	switch t := incoming.(type) {
	case string:
		if s, ok := stored.(string); ok && s != "" && t == client.SecretHint(s) && t != s {
			return s
		}
	case map[string]any:
		sm, _ := stored.(map[string]any)
		out := map[string]any{}
		for k, v := range t {
			out[k] = restoreHints(v, sm[k])
		}
		return out
	case []any:
		sl, _ := stored.([]any)
		out := make([]any, len(t))
		for i := range t {
			var si any
			if i < len(sl) {
				si = sl[i]
			}
			out[i] = restoreHints(t[i], si)
		}
		return out
	}
	return incoming
}

func (f *fakeWillow) publicSettingRaw(path string) map[string]any {
	if stored, ok := f.settings[path]; ok {
		return stored
	}
	return settingDefaults[path]
}

func (f *fakeWillow) publicSetting(path string) map[string]any {
	stored := f.publicSettingRaw(path)
	out := map[string]any{}
	for k, v := range stored {
		switch k {
		case "api_key":
			out["api_key_set"] = v != nil
		default:
			out[k] = hintSecrets(v)
		}
	}
	return out
}

func (f *fakeWillow) settingsRoute(w http.ResponseWriter, method, path string, body map[string]any) {
	if _, ok := settingDefaults[path]; !ok {
		errJSON(w, 404, "no route")
		return
	}
	switch method {
	case http.MethodGet:
		writeJSON(w, 200, map[string]any{"data": f.publicSetting(path)})
	case http.MethodPut:
		if path == "/api/admin/settings/auth" && body["enforce_sso"] == true && body["provider"] == "default" {
			errJSON(w, 400, "enforce_sso needs an SSO provider")
			return
		}
		// A PUT replaces the setting: what it leaves out goes back to the
		// default, and a secret sent back as its hint keeps the stored one.
		next := map[string]any{}
		for k, v := range settingDefaults[path] {
			next[k] = v
		}
		stored := f.publicSettingRaw(path)
		for k, v := range body {
			next[k] = restoreHints(v, stored[k])
		}
		if _, sent := body["api_key"]; !sent {
			if _, has := settingDefaults[path]["api_key"]; has {
				next["api_key"] = f.publicSettingRaw(path)["api_key"]
			}
		}
		f.settings[path] = next
		writeJSON(w, 200, map[string]any{"data": f.publicSetting(path)})
	default:
		errJSON(w, 405, "method not allowed")
	}
}
