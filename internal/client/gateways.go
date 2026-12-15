package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// Gateway is a run gateway as the API shows it: a Willow-hosted one, a
// customer-hosted URL, or a Willow Tunnel the customer's run dials out to.
type Gateway struct {
	ID           string  `json:"id"`
	Type         string  `json:"type"`
	Label        *string `json:"label"`
	Value        *string `json:"value"`
	Isolated     *bool   `json:"isolated"`
	Tunnel       *bool   `json:"tunnel"`
	IsDefaultRun bool    `json:"is_default_run"`
}

// CreatedGateway carries the secret the gateway's run authenticates with.
// The API returns it only on create.
type CreatedGateway struct {
	Gateway
	AuthSecret string `json:"auth_secret"`
}

type GatewayInput struct {
	URL        string `json:"url,omitempty"`
	Tunnel     bool   `json:"tunnel,omitempty"`
	Isolated   bool   `json:"isolated,omitempty"`
	SetDefault bool   `json:"set_default,omitempty"`
	Label      string `json:"label,omitempty"`
}

func gatewayPath(id string) string {
	return "/api/admin/gateway/" + url.PathEscape(id)
}

func (c *Client) ListGateways(ctx context.Context) ([]Gateway, error) {
	var out struct {
		Data []Gateway `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/admin/gateway", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

func (c *Client) GetGateway(ctx context.Context, id string) (*Gateway, error) {
	gateways, err := c.ListGateways(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range gateways {
		if g.ID == id {
			return &g, nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("gateway %s not found", id)}
}

func (c *Client) CreateGateway(ctx context.Context, in GatewayInput) (*CreatedGateway, error) {
	var out envelope[CreatedGateway]
	if err := c.do(ctx, http.MethodPost, "/api/admin/gateway", nil, in, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// SetGatewayLabel renames a gateway; nil clears the label.
func (c *Client) SetGatewayLabel(ctx context.Context, id string, label *string) error {
	return c.do(ctx, http.MethodPatch, gatewayPath(id), nil, map[string]*string{"label": label}, nil)
}

func (c *Client) SetDefaultGateway(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, gatewayPath(id)+"/default", nil, struct{}{}, nil)
}

func (c *Client) DeleteGateway(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, gatewayPath(id), nil, nil, nil)
}
