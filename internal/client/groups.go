package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

type GroupSettings struct {
	AutoAssignUsers        *bool `json:"auto_assign_users,omitempty"`
	AutoAssignMachineUsers *bool `json:"auto_assign_machine_users,omitempty"`
	AutoAssignMcps         *bool `json:"auto_assign_mcps,omitempty"`
	ShowDraftMcps          *bool `json:"show_draft_mcps,omitempty"`
	AutoAssignToolkits     *bool `json:"auto_assign_toolkits,omitempty"`
	ShowDraftToolkits      *bool `json:"show_draft_toolkits,omitempty"`
	AutoAssignSkills       *bool `json:"auto_assign_skills,omitempty"`
	ShowDraftSkills        *bool `json:"show_draft_skills,omitempty"`
	AutoAssignPlugins      *bool `json:"auto_assign_plugins,omitempty"`
}

type Group struct {
	ID             string        `json:"id"`
	Name           string        `json:"name"`
	IntegrationIDs []string      `json:"integration_ids"`
	ToolkitIDs     []string      `json:"toolkit_ids"`
	Settings       GroupSettings `json:"settings"`
	ManagedBy      *string       `json:"managed_by"`
}

type GroupInput struct {
	Name         string         `json:"name,omitempty"`
	Settings     *GroupSettings `json:"settings,omitempty"`
	McpServerIDs []string       `json:"mcp_server_ids,omitempty"`
	ToolkitIDs   []string       `json:"toolkit_ids,omitempty"`
	ManagedBy    *string        `json:"managed_by"`
}

// groupInputBody keeps an empty membership list as `[]` (clear the set) while
// a nil list is left out (keep the set).
func groupInputBody(in GroupInput) map[string]any {
	body := map[string]any{"managed_by": in.ManagedBy}
	if in.Name != "" {
		body["name"] = in.Name
	}
	if in.Settings != nil {
		body["settings"] = in.Settings
	}
	if in.McpServerIDs != nil {
		body["mcp_server_ids"] = in.McpServerIDs
	}
	if in.ToolkitIDs != nil {
		body["toolkit_ids"] = in.ToolkitIDs
	}
	return body
}

func (c *Client) GetGroup(ctx context.Context, id string) (*Group, error) {
	var out envelope[[]Group]
	if err := c.do(ctx, http.MethodGet, "/api/groups", url.Values{"id": {id}}, nil, &out); err != nil {
		return nil, err
	}
	for _, g := range out.Data {
		if g.ID == id {
			return &g, nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("group %s not found", id)}
}

func (c *Client) GetGroupByName(ctx context.Context, name string) (*Group, error) {
	var out envelope[[]Group]
	q := url.Values{"search": {name}, "limit": {"1000"}}
	if err := c.do(ctx, http.MethodGet, "/api/groups", q, nil, &out); err != nil {
		return nil, err
	}
	for _, g := range out.Data {
		if g.Name == name {
			return &g, nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("group %q not found", name)}
}

func (c *Client) CreateGroup(ctx context.Context, in GroupInput) (*Group, error) {
	managedBy := ManagedBy
	in.ManagedBy = &managedBy
	var out envelope[Group]
	if err := c.do(ctx, http.MethodPost, "/api/groups", nil, groupInputBody(in), &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// UpdateGroup addresses the group by its current name.
func (c *Client) UpdateGroup(ctx context.Context, currentName string, in GroupInput) error {
	managedBy := ManagedBy
	in.ManagedBy = &managedBy
	return c.do(ctx, http.MethodPatch, "/api/groups", url.Values{"name": {currentName}}, groupInputBody(in), nil)
}

func (c *Client) DeleteGroup(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/api/groups", url.Values{"name": {name}}, nil, nil)
}

// GroupAccessKind is what a group grants access to, as named in the API path.
type GroupAccessKind string

const (
	GroupMcpServers GroupAccessKind = "integrations"
	GroupToolkits   GroupAccessKind = "toolkits"
)

func groupAccessPath(groupName string, kind GroupAccessKind, id string) string {
	return "/api/groups/" + url.PathEscape(groupName) + "/" + string(kind) + "/" + url.PathEscape(id)
}

// AddGroupAccess gives the group one MCP server or toolkit and leaves the
// rest of its list alone. The group is addressed by its current name.
func (c *Client) AddGroupAccess(ctx context.Context, groupName string, kind GroupAccessKind, id string) error {
	return c.do(ctx, http.MethodPut, groupAccessPath(groupName, kind, id), nil, nil, nil)
}

func (c *Client) RemoveGroupAccess(ctx context.Context, groupName string, kind GroupAccessKind, id string) error {
	return c.do(ctx, http.MethodDelete, groupAccessPath(groupName, kind, id), nil, nil, nil)
}
