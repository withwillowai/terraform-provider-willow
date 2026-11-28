package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

type Toolkit struct {
	ID               string          `json:"id"`
	Slug             string          `json:"slug"`
	Name             string          `json:"name"`
	Description      string          `json:"description"`
	Status           string          `json:"status"`
	IntegrationTools json.RawMessage `json:"integration_tools"`
	Prompts          *struct {
		Items json.RawMessage `json:"items"`
	} `json:"prompts"`
	Resources *struct {
		Items json.RawMessage `json:"items"`
	} `json:"resources"`
	ManagedBy *string `json:"managed_by"`
}

type ToolkitInput struct {
	Name             string          `json:"name,omitempty"`
	Slug             string          `json:"slug,omitempty"`
	Description      *string         `json:"description,omitempty"`
	Status           string          `json:"status,omitempty"`
	IntegrationTools json.RawMessage `json:"integration_tools,omitempty"`
	Prompts          json.RawMessage `json:"prompts,omitempty"`
	Resources        json.RawMessage `json:"resources,omitempty"`
	ManagedBy        *string         `json:"managed_by"`
}

func (c *Client) GetToolkit(ctx context.Context, id string) (*Toolkit, error) {
	var out envelope[[]Toolkit]
	if err := c.do(ctx, http.MethodGet, "/api/toolkits", url.Values{"id": {id}}, nil, &out); err != nil {
		return nil, err
	}
	for _, t := range out.Data {
		if t.ID == id {
			return &t, nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("toolkit %s not found", id)}
}

func (c *Client) GetToolkitBySlug(ctx context.Context, slug string) (*Toolkit, error) {
	var out envelope[[]Toolkit]
	q := url.Values{"search": {slug}, "limit": {"200"}}
	if err := c.do(ctx, http.MethodGet, "/api/toolkits", q, nil, &out); err != nil {
		return nil, err
	}
	for _, t := range out.Data {
		if t.Slug == slug {
			return &t, nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("toolkit %q not found", slug)}
}

// CreateToolkit always lands a draft; publish with UpdateToolkit.
func (c *Client) CreateToolkit(ctx context.Context, in ToolkitInput) (*Toolkit, error) {
	managedBy := ManagedBy
	in.ManagedBy = &managedBy
	in.Status = ""
	var out envelope[Toolkit]
	if err := c.do(ctx, http.MethodPost, "/api/toolkits", nil, in, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// UpdateToolkit addresses the toolkit by its current slug.
func (c *Client) UpdateToolkit(ctx context.Context, currentSlug string, in ToolkitInput) error {
	managedBy := ManagedBy
	in.ManagedBy = &managedBy
	return c.do(ctx, http.MethodPatch, "/api/toolkits", url.Values{"slug": {currentSlug}}, in, nil)
}

func (c *Client) DeleteToolkit(ctx context.Context, slug string) error {
	return c.do(ctx, http.MethodDelete, "/api/toolkits", url.Values{"slug": {slug}}, nil, nil)
}
