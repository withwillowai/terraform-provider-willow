package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

type BackgroundAgent struct {
	ID               string          `json:"id"`
	Slug             string          `json:"slug"`
	Name             string          `json:"name"`
	Description      *string         `json:"description"`
	ShortDescription *string         `json:"short_description"`
	Icon             *string         `json:"icon"`
	Status           string          `json:"status"`
	OwnerIDs         []string        `json:"owner_ids"`
	Platform         string          `json:"platform"`
	PlatformConfig   json.RawMessage `json:"platform_config"`
	Capabilities     json.RawMessage `json:"capabilities"`
	Triggers         json.RawMessage `json:"triggers"`
	Settings         json.RawMessage `json:"settings"`
	// Secret is the agent's API secret, returned only on create.
	Secret string `json:"secret"`
	// Draft is set when the response shows the agent's Agent Drafts draft
	// instead of the deployed agent, as a Willow that ignores live does.
	Draft json.RawMessage `json:"draft,omitempty"`
}

// ShowsDraft reports whether a carries the agent's unpublished draft.
func (a *BackgroundAgent) ShowsDraft() bool {
	return len(a.Draft) > 0 && string(a.Draft) != "null"
}

type BackgroundAgentInput struct {
	Name             string          `json:"name,omitempty"`
	Slug             string          `json:"slug,omitempty"`
	Description      *string         `json:"description,omitempty"`
	ShortDescription *string         `json:"short_description,omitempty"`
	Icon             *string         `json:"icon,omitempty"`
	Status           string          `json:"status,omitempty"`
	OwnerIDs         *[]string       `json:"owner_ids,omitempty"`
	Platform         string          `json:"platform,omitempty"`
	PlatformConfig   json.RawMessage `json:"platform_config,omitempty"`
	Capabilities     json.RawMessage `json:"capabilities,omitempty"`
	Triggers         json.RawMessage `json:"triggers,omitempty"`
	Settings         json.RawMessage `json:"settings,omitempty"`
	ManagedBy        *string         `json:"managed_by,omitempty"`
}

func agentPath(id string) string {
	return "/api/background-agents/" + url.PathEscape(id)
}

// live reads and writes the deployed agent, not its Agent Drafts draft: a
// Terraform edit has no Publish step.
var live = url.Values{"live": {"true"}}

func (c *Client) GetBackgroundAgent(ctx context.Context, id string) (*BackgroundAgent, error) {
	var out envelope[BackgroundAgent]
	if err := c.do(ctx, http.MethodGet, agentPath(id), live, nil, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *Client) GetBackgroundAgentBySlug(ctx context.Context, slug string) (*BackgroundAgent, error) {
	var out envelope[BackgroundAgent]
	if err := c.do(ctx, http.MethodGet, "/api/background-agents/by-slug/"+url.PathEscape(slug), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *Client) CreateBackgroundAgent(ctx context.Context, in BackgroundAgentInput) (*BackgroundAgent, error) {
	managedBy := ManagedBy
	in.ManagedBy = &managedBy
	var out envelope[BackgroundAgent]
	if err := c.do(ctx, http.MethodPost, "/api/background-agents", nil, in, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *Client) UpdateBackgroundAgent(ctx context.Context, id string, in BackgroundAgentInput) (*BackgroundAgent, error) {
	managedBy := ManagedBy
	in.ManagedBy = &managedBy
	var out envelope[BackgroundAgent]
	if err := c.do(ctx, http.MethodPatch, agentPath(id), live, in, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *Client) DeleteBackgroundAgent(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, agentPath(id), nil, nil, nil)
}
