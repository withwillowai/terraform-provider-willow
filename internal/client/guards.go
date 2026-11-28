package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

type Guard struct {
	ID          string          `json:"id"`
	Slug        string          `json:"slug"`
	Name        string          `json:"name"`
	Description *string         `json:"description"`
	Checks      json.RawMessage `json:"checks"`
	Threshold   Number          `json:"threshold"`
	Action      string          `json:"action"`
	Message     *string         `json:"message"`
	Status      string          `json:"status"`
	Scope       *string         `json:"scope"`
	ManagedBy   *string         `json:"managed_by"`
}

// Number decodes a JSON number or a numeric string: Postgres numeric columns
// reach the API as strings.
type Number float64

func (n *Number) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		b = []byte(s)
	}
	var f float64
	if err := json.Unmarshal(b, &f); err != nil {
		return fmt.Errorf("invalid number %s: %w", b, err)
	}
	*n = Number(f)
	return nil
}

type GuardInput struct {
	Name        string          `json:"name,omitempty"`
	Slug        string          `json:"slug,omitempty"`
	Description *string         `json:"description,omitempty"`
	Checks      json.RawMessage `json:"checks,omitempty"`
	Threshold   *float64        `json:"threshold,omitempty"`
	Action      string          `json:"action,omitempty"`
	Message     *string         `json:"message,omitempty"`
	Status      string          `json:"status,omitempty"`
	Scope       *string         `json:"scope,omitempty"`
	ManagedBy   *string         `json:"managed_by"`
}

// listGuards pages through every guard; the API has no single-guard read.
func (c *Client) listGuards(ctx context.Context) ([]Guard, error) {
	const limit = 200
	var all []Guard
	for skip := 0; ; skip += limit {
		var out struct {
			Data       []Guard `json:"data"`
			Pagination struct {
				HasMore bool `json:"hasMore"`
			} `json:"pagination"`
		}
		q := url.Values{"skip": {fmt.Sprint(skip)}, "limit": {fmt.Sprint(limit)}}
		if err := c.do(ctx, http.MethodGet, "/api/guards", q, nil, &out); err != nil {
			return nil, err
		}
		all = append(all, out.Data...)
		if !out.Pagination.HasMore {
			return all, nil
		}
	}
}

func (c *Client) findGuard(ctx context.Context, match func(Guard) bool, what string) (*Guard, error) {
	guards, err := c.listGuards(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range guards {
		if match(g) {
			return &g, nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("guard %s not found", what)}
}

func (c *Client) GetGuard(ctx context.Context, id string) (*Guard, error) {
	return c.findGuard(ctx, func(g Guard) bool { return g.ID == id }, id)
}

func (c *Client) GetGuardBySlug(ctx context.Context, slug string) (*Guard, error) {
	return c.findGuard(ctx, func(g Guard) bool { return g.Slug == slug }, fmt.Sprintf("%q", slug))
}

func (c *Client) CreateGuard(ctx context.Context, in GuardInput) (*Guard, error) {
	managedBy := ManagedBy
	in.ManagedBy = &managedBy
	var out envelope[Guard]
	if err := c.do(ctx, http.MethodPost, "/api/guards", nil, in, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *Client) UpdateGuard(ctx context.Context, id string, in GuardInput) error {
	managedBy := ManagedBy
	in.ManagedBy = &managedBy
	return c.do(ctx, http.MethodPatch, "/api/guards", url.Values{"id": {id}}, in, nil)
}

func (c *Client) DeleteGuard(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/guards", url.Values{"id": {id}}, nil, nil)
}
