package provider

import (
	"net/http"
	"slices"
	"strings"
)

// policiesRoute serves GET /api/unified-policies and GET, PUT and DELETE
// /api/unified-policies/<id>/users/<email>, the way the Admin API does: only
// that user changes, repeating a change is a no-op, and a policy for
// everyone has no users to change.
func (f *fakeWillow) policiesRoute(w http.ResponseWriter, method, rest, policyType string) {
	if rest == "" {
		if method != http.MethodGet {
			errJSON(w, 405, "method not allowed")
			return
		}
		out := []any{}
		for _, p := range f.policies {
			if policyType == "" || p["type"] == policyType {
				out = append(out, p)
			}
		}
		writeJSON(w, 200, map[string]any{"data": out})
		return
	}

	id, email, ok := strings.Cut(rest, "/users/")
	if !ok {
		errJSON(w, 404, "no route")
		return
	}
	p, ok := f.policies[id]
	if !ok {
		errJSON(w, 404, "Policy not found: "+id)
		return
	}
	userID, ok := f.userIDs[email]
	if !ok {
		errJSON(w, 404, "User not found: "+email)
		return
	}
	include := p["audience"].(map[string]any)["include"].(map[string]any)
	users, _ := include["users"].([]any)
	member := slices.Contains(users, any(userID))

	switch method {
	case http.MethodGet:
		if !member {
			errJSON(w, 404, email+" is not one of the policy's users")
			return
		}
	case http.MethodPut, http.MethodDelete:
		if include["all"] == true {
			errJSON(w, 409, "This policy is for everyone in the organization, so it has no users to change")
			return
		}
		if method == http.MethodPut && !member {
			include["users"] = append(users, userID)
		}
		if method == http.MethodDelete && member {
			include["users"] = slices.DeleteFunc(slices.Clone(users), func(u any) bool { return u == userID })
		}
	default:
		errJSON(w, 405, "method not allowed")
		return
	}
	writeJSON(w, 200, map[string]any{"data": p})
}
