package client

import (
	"context"
	"encoding/json"
	"net/http"
)

// Organization-wide settings. Each is a single object per organization that
// GET reads and PUT replaces.

// SSO is how admins sign in. Secrets in OAuthConfig come back as hints.
type SSO struct {
	Provider        string          `json:"provider"`
	OAuthConfig     json.RawMessage `json:"oauth_config,omitempty"`
	EnforceSSO      bool            `json:"enforce_sso"`
	BreakGlassEmail *string         `json:"break_glass_email"`
}

func (c *Client) GetSSO(ctx context.Context) (*SSO, error) {
	return getSetting[SSO](ctx, c, "/api/admin/settings/auth")
}

func (c *Client) PutSSO(ctx context.Context, in SSO) (*SSO, error) {
	return putSetting[SSO](ctx, c, "/api/admin/settings/auth", in)
}

// AIProvider is the model provider Willow's AI features use. The API key is
// write-only; APIKeySet says whether one is stored.
type AIProvider struct {
	Provider    string   `json:"provider"`
	APIKeySet   bool     `json:"api_key_set"`
	BaseURL     *string  `json:"base_url"`
	FastModel   *string  `json:"fast_model"`
	LongModel   *string  `json:"long_model"`
	Temperature *float64 `json:"temperature"`
	MaxTokens   *int64   `json:"max_tokens"`
	Stream      *bool    `json:"stream"`
}

// AIProviderInput leaves the stored key alone when APIKey is unset, and
// removes it when ClearAPIKey is true.
type AIProviderInput struct {
	Provider    string
	APIKey      *string
	ClearAPIKey bool
	BaseURL     *string
	FastModel   *string
	LongModel   *string
	Temperature *float64
	MaxTokens   *int64
	Stream      *bool
}

func (in AIProviderInput) MarshalJSON() ([]byte, error) {
	body := map[string]any{
		"provider":    in.Provider,
		"base_url":    in.BaseURL,
		"fast_model":  in.FastModel,
		"long_model":  in.LongModel,
		"temperature": in.Temperature,
		"max_tokens":  in.MaxTokens,
		"stream":      in.Stream,
	}
	writeOnlyKey(body, "api_key", in.APIKey, in.ClearAPIKey)
	return json.Marshal(body)
}

func (c *Client) GetAIProvider(ctx context.Context) (*AIProvider, error) {
	return getSetting[AIProvider](ctx, c, "/api/admin/settings/ai")
}

func (c *Client) PutAIProvider(ctx context.Context, in AIProviderInput) (*AIProvider, error) {
	return putSetting[AIProvider](ctx, c, "/api/admin/settings/ai", in)
}

// LogProviders are the destinations audit logs stream to. Secrets in
// Transports come back as hints.
type LogProviders struct {
	Transports json.RawMessage `json:"transports"`
}

func (c *Client) GetLogProviders(ctx context.Context) (*LogProviders, error) {
	return getSetting[LogProviders](ctx, c, "/api/admin/settings/log-providers")
}

func (c *Client) PutLogProviders(ctx context.Context, in LogProviders) (*LogProviders, error) {
	return putSetting[LogProviders](ctx, c, "/api/admin/settings/log-providers", in)
}

// OTLPExport forwards the telemetry Willow collects to an OTLP/HTTP endpoint.
type OTLPExport struct {
	Enabled        bool              `json:"enabled"`
	Endpoint       *string           `json:"endpoint"`
	APIKeySet      bool              `json:"api_key_set"`
	Headers        map[string]string `json:"headers"`
	ForwardTraces  bool              `json:"forward_traces"`
	ForwardMetrics bool              `json:"forward_metrics"`
	ForwardLogs    bool              `json:"forward_logs"`
	Preset         *string           `json:"preset"`
}

type OTLPExportInput struct {
	Enabled        bool
	Endpoint       *string
	APIKey         *string
	ClearAPIKey    bool
	Headers        map[string]string
	ForwardTraces  bool
	ForwardMetrics bool
	ForwardLogs    bool
	Preset         *string
}

func (in OTLPExportInput) MarshalJSON() ([]byte, error) {
	headers := in.Headers
	if headers == nil {
		headers = map[string]string{}
	}
	body := map[string]any{
		"enabled":         in.Enabled,
		"endpoint":        in.Endpoint,
		"headers":         headers,
		"forward_traces":  in.ForwardTraces,
		"forward_metrics": in.ForwardMetrics,
		"forward_logs":    in.ForwardLogs,
		"preset":          in.Preset,
	}
	writeOnlyKey(body, "api_key", in.APIKey, in.ClearAPIKey)
	return json.Marshal(body)
}

func (c *Client) GetOTLPExport(ctx context.Context) (*OTLPExport, error) {
	return getSetting[OTLPExport](ctx, c, "/api/admin/settings/otlp-export")
}

func (c *Client) PutOTLPExport(ctx context.Context, in OTLPExportInput) (*OTLPExport, error) {
	return putSetting[OTLPExport](ctx, c, "/api/admin/settings/otlp-export", in)
}

func writeOnlyKey(body map[string]any, key string, value *string, clear bool) {
	switch {
	case value != nil:
		body[key] = *value
	case clear:
		body[key] = nil
	}
}

func getSetting[T any](ctx context.Context, c *Client, path string) (*T, error) {
	var out envelope[T]
	if err := c.do(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func putSetting[T any](ctx context.Context, c *Client, path string, in any) (*T, error) {
	var out envelope[T]
	if err := c.do(ctx, http.MethodPut, path, nil, in, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}
