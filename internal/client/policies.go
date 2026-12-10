package client

import (
	"context"
	"net/http"
	"net/url"
)

// Policy is an MCP server, skill or plugin policy, as the Admin API lists
// them for organizations that manage their rules as policies.
type Policy struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Audience PolicyAudience `json:"audience"`
	Targets  []PolicyTarget `json:"targets"`
	Value    PolicyValue    `json:"value"`
	Enabled  bool           `json:"enabled"`
	InDryRun bool           `json:"in_dry_run"`
}

// PolicyAudience is who a policy applies to. Name is its title on the
// Policies page.
type PolicyAudience struct {
	Include PolicyMembers `json:"include"`
	Name    string        `json:"name"`
}

type PolicyMembers struct {
	All     bool     `json:"all"`
	Groups  []string `json:"groups"`
	Users   []string `json:"users"`
	Devices []string `json:"devices"`
}

type PolicyTarget struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type PolicyValue struct {
	Action string `json:"action"`
}

// ListPolicies lists the org's policies, of one type when policyType is set.
func (c *Client) ListPolicies(ctx context.Context, policyType string) ([]Policy, error) {
	q := url.Values{}
	if policyType != "" {
		q.Set("type", policyType)
	}
	var out struct {
		Data []Policy `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/unified-policies", q, nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

func policyUserPath(policyID, email string) string {
	return "/api/unified-policies/" + url.PathEscape(policyID) + "/users/" + url.PathEscape(email)
}

// HasPolicyUser reports whether the user is one of the policy's users. A
// policy or user that no longer exists counts as not.
func (c *Client) HasPolicyUser(ctx context.Context, policyID, email string) (bool, error) {
	err := c.do(ctx, http.MethodGet, policyUserPath(policyID, email), nil, nil, nil)
	if IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// AddPolicyUser adds one user to the people a policy applies to and leaves
// the rest of them alone.
func (c *Client) AddPolicyUser(ctx context.Context, policyID, email string) error {
	return c.do(ctx, http.MethodPut, policyUserPath(policyID, email), nil, nil, nil)
}

func (c *Client) RemovePolicyUser(ctx context.Context, policyID, email string) error {
	return c.do(ctx, http.MethodDelete, policyUserPath(policyID, email), nil, nil, nil)
}
