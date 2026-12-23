package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// RedactedValue replaces a credential inside the mcp_proxy the API returns.
const RedactedValue = "[redacted]"

// MaskedHeaderValue is what the API returns for every header value. Sent
// back, it keeps the stored value.
const MaskedHeaderValue = "********"

const secretHintMask = "••••••••"

// SecretHint is what older API versions return instead of a secret header or
// setting: the mask, plus the last 4 characters of a secret of 16 or more.
func SecretHint(secret string) string {
	r := []rune(strings.TrimSpace(secret))
	if len(r) >= 16 {
		return secretHintMask + string(r[len(r)-4:])
	}
	return secretHintMask
}

func IsSecretHint(v string) bool {
	return strings.HasPrefix(v, secretHintMask)
}

type Header struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ProxySettings fields left nil are not sent; read back, nil is the default.
type ProxySettings struct {
	DisableTools     *bool `json:"disableTools,omitempty"`
	DisableResources *bool `json:"disableResources,omitempty"`
	DisablePrompts   *bool `json:"disablePrompts,omitempty"`
	AutoSyncTools    *bool `json:"autoSyncTools,omitempty"`
	LocalMcp         *bool `json:"localMcp,omitempty"`
}

type RequestSettings struct {
	// Nil is not sent, so Willow keeps the stored headers; empty clears them.
	Headers          *[]Header          `json:"headers,omitempty"`
	BaseURL          *string            `json:"baseUrl,omitempty"`
	Settings         *map[string]string `json:"settings,omitempty"`
	ProxySettings    *ProxySettings     `json:"proxySettings,omitempty"`
	TimeoutMs        *int64             `json:"timeoutMs,omitempty"`
	MaxResponseChars *int64             `json:"maxResponseChars,omitempty"`
}

type AuthSettings struct {
	AuthType      string  `json:"authType"`
	ClientID      *string `json:"clientId,omitempty"`
	AuthURL       *string `json:"authUrl,omitempty"`
	TokenURL      *string `json:"tokenUrl,omitempty"`
	HowtoMarkdown *string `json:"howtoMarkdown,omitempty"`
	// Nil is not sent, so Willow keeps the stored scopes; empty clears them.
	Scopes *[]string       `json:"scopes,omitempty"`
	Client json.RawMessage `json:"client,omitempty"`
	// A connector's org-shared key (apiKey). Write-only: left out, Willow keeps
	// the stored one.
	APIKey              *string `json:"apiKey,omitempty"`
	APIKeyResetDeadline *string `json:"apiKeyResetDeadline,omitempty"`
}

// ProxyConnectorID is the connector of a custom (proxied) MCP server; any
// other connector is a built-in one such as kubernetes.
const ProxyConnectorID = "proxy-mcp"

type McpServer struct {
	ID              string           `json:"id"`
	Slug            string           `json:"slug"`
	Name            string           `json:"name"`
	Description     string           `json:"description"`
	LogoURL         *string          `json:"logo_url"`
	Status          string           `json:"status"`
	ConnectorID     string           `json:"connector_id"`
	McpProxy        *string          `json:"mcp_proxy"`
	AuthSettings    *AuthSettings    `json:"auth_settings"`
	RequestSettings *RequestSettings `json:"request_settings"`
	Metadata        json.RawMessage  `json:"metadata"`
	ManagedBy       *string          `json:"managed_by"`
	// The run gateway the server is pinned to; nil is the organization default.
	GatewayID      *string `json:"gateway_id"`
	OAuthOnGateway bool    `json:"oauth_on_gateway"`
	// A published server has dashboard edits that aren't published yet.
	DraftPending bool `json:"draft_pending"`
	// What code sets for each tool: only the tools and fields it sets.
	ToolSettings map[string]ToolSetting `json:"tool_settings"`
}

// ToolSetting is what the org sets for one tool. A field left out is not
// managed; ForceApproval holds JSON null for "no approval", set explicitly.
type ToolSetting struct {
	Enabled       *bool           `json:"enabled,omitempty"`
	ForceApproval json.RawMessage `json:"force_approval,omitempty"`
}

// McpServerInput is a create, or an update of only the fields it sets: Willow
// keeps every field an update leaves out.
type McpServerInput struct {
	Slug        string  `json:"slug,omitempty"`
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	LogoURL     *string `json:"logo_url,omitempty"`
	Status      string  `json:"status,omitempty"`
	// A built-in connector such as kubernetes; left out, a custom server.
	// Only a create sends it.
	ConnectorID     string           `json:"connector_id,omitempty"`
	McpProxy        string           `json:"mcp_proxy,omitempty"`
	AuthSettings    *AuthSettings    `json:"auth_settings,omitempty"`
	RequestSettings *RequestSettings `json:"request_settings,omitempty"`
	Metadata        json.RawMessage  `json:"metadata,omitempty"`
	ManagedBy       *string          `json:"managed_by"`
	SlugConflict    string           `json:"slug_conflict,omitempty"`
	Publish         bool             `json:"publish,omitempty"`
	// An update sends it only to pin the gateway the server already runs on:
	// a published server can't move to another one.
	GatewayID      *string `json:"gateway_id,omitempty"`
	OAuthOnGateway *bool   `json:"oauth_on_gateway,omitempty"`
	// The complete tools map; nil leaves the tools to the dashboard. Only an
	// update sends it: a new server has no tools until they are listed.
	ToolSettings *map[string]ToolSetting `json:"tool_settings,omitempty"`
}

func (c *Client) GetMcpServer(ctx context.Context, slug string) (*McpServer, error) {
	var out envelope[McpServer]
	err := c.do(ctx, http.MethodGet, "/api/mcp-servers", url.Values{"slug": {slug}}, nil, &out)
	if err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *Client) CreateMcpServer(ctx context.Context, in McpServerInput) (string, error) {
	managedBy := ManagedBy
	in.ManagedBy = &managedBy
	in.SlugConflict = "error"
	var out envelope[struct {
		Slug string `json:"slug"`
	}]
	if err := c.do(ctx, http.MethodPost, "/api/mcp-servers", nil, in, &out); err != nil {
		return "", err
	}
	return out.Data.Slug, nil
}

func (c *Client) UpdateMcpServer(ctx context.Context, slug string, in McpServerInput) error {
	managedBy := ManagedBy
	in.ManagedBy = &managedBy
	in.Slug = ""
	in.ConnectorID = ""
	// A published server keeps content edits in a draft until it is
	// published. Willow refuses to publish a draft someone else left pending.
	in.Publish = in.Name != nil || in.Description != nil || in.LogoURL != nil ||
		in.McpProxy != "" || in.RequestSettings != nil
	return c.do(ctx, http.MethodPatch, "/api/mcp-servers", url.Values{"slug": {slug}}, in, nil)
}

// SetMcpServerStatus changes only the publication state.
func (c *Client) SetMcpServerStatus(ctx context.Context, slug, status string) error {
	return c.do(ctx, http.MethodPatch, "/api/mcp-servers", url.Values{"slug": {slug}},
		map[string]string{"status": status, "managed_by": ManagedBy}, nil)
}

// DeleteMcpServer deletes the server, remembering status as the status it had
// for DeletedMcpServerStatus.
func (c *Client) DeleteMcpServer(ctx context.Context, slug, status string) error {
	if err := c.do(ctx, http.MethodDelete, "/api/mcp-servers", url.Values{"slug": {slug}}, nil, nil); err != nil {
		return err
	}
	c.deletedMcpServerStatus.Store(slug, status)
	return nil
}

// DeletedMcpServerStatus returns the status of the server this client deleted
// under slug, if it did.
func (c *Client) DeletedMcpServerStatus(slug string) (string, bool) {
	v, ok := c.deletedMcpServerStatus.Load(slug)
	if !ok {
		return "", false
	}
	return v.(string), true
}
