package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Admin is a person who can sign in to the Willow console. Role is a built-in
// template (owner, security, it, readonly); RoleID is a custom role instead.
type Admin struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Email  string  `json:"email"`
	Role   *string `json:"role"`
	RoleID *string `json:"role_id"`
}

type AdminInput struct {
	Name       string  `json:"name"`
	Email      string  `json:"email"`
	Role       *string `json:"role,omitempty"`
	RoleID     *string `json:"role_id,omitempty"`
	SendInvite *bool   `json:"send_invite,omitempty"`
}

// AdminUpdate sets RoleID to null when moving an admin back to a template.
type AdminUpdate struct {
	Name   string
	Email  string
	Role   *string
	RoleID *string
}

func (u AdminUpdate) MarshalJSON() ([]byte, error) {
	body := map[string]any{"name": u.Name, "email": u.Email}
	if u.RoleID != nil {
		body["role_id"] = *u.RoleID
	} else if u.Role != nil {
		body["role"] = *u.Role
		body["role_id"] = nil
	}
	return json.Marshal(body)
}

func (c *Client) ListAdmins(ctx context.Context) ([]Admin, error) {
	var out envelope[[]Admin]
	if err := c.do(ctx, http.MethodGet, "/api/admin/admin-users", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// GetAdmin finds an admin by ID, or by email when key contains "@".
func (c *Client) GetAdmin(ctx context.Context, key string) (*Admin, error) {
	admins, err := c.ListAdmins(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range admins {
		if a.ID == key || (strings.Contains(key, "@") && strings.EqualFold(a.Email, key)) {
			return &a, nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("admin %s not found", key)}
}

func (c *Client) CreateAdmin(ctx context.Context, in AdminInput) (*Admin, error) {
	var out envelope[Admin]
	if err := c.do(ctx, http.MethodPost, "/api/admin/admin-users", nil, in, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *Client) UpdateAdmin(ctx context.Context, in AdminUpdate) error {
	return c.do(ctx, http.MethodPatch, "/api/admin/admin-users", nil, in, nil)
}

func (c *Client) DeleteAdmin(ctx context.Context, email string) error {
	return c.do(ctx, http.MethodDelete, "/api/admin/admin-users", url.Values{"email": {email}}, nil, nil)
}

// AdminRole is a custom admin role: a named set of console permissions.
type AdminRole struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description *string  `json:"description"`
	Scopes      []string `json:"scopes"`
	IsTemplate  bool     `json:"is_template"`
}

type AdminRoleInput struct {
	Name        string   `json:"name"`
	Description *string  `json:"description"`
	Scopes      []string `json:"scopes"`
}

func adminRolePath(id string) string {
	return "/api/org-roles/" + url.PathEscape(id)
}

func (c *Client) GetAdminRole(ctx context.Context, id string) (*AdminRole, error) {
	var out envelope[[]AdminRole]
	if err := c.do(ctx, http.MethodGet, "/api/org-roles", nil, nil, &out); err != nil {
		return nil, err
	}
	for _, r := range out.Data {
		if r.ID == id && !r.IsTemplate {
			return &r, nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("admin role %s not found", id)}
}

func (c *Client) CreateAdminRole(ctx context.Context, in AdminRoleInput) (*AdminRole, error) {
	var out envelope[AdminRole]
	if err := c.do(ctx, http.MethodPost, "/api/org-roles", nil, in, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *Client) UpdateAdminRole(ctx context.Context, id string, in AdminRoleInput) (*AdminRole, error) {
	var out envelope[AdminRole]
	if err := c.do(ctx, http.MethodPatch, adminRolePath(id), nil, in, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *Client) DeleteAdminRole(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, adminRolePath(id), nil, nil, nil)
}
