package client

import (
	"context"
	"fmt"
	"strings"
)

// User statuses: where a user stands in a workspace.
const (
	UserStatusActive      = "ACTIVE"
	UserStatusInvited     = "INVITED"
	UserStatusDeactivated = "DEACTIVATED"
)

// Invitation statuses, for an INVITED user.
const (
	InviteStatusPending = "PENDING"
	InviteStatusExpired = "EXPIRED"
)

// AccountTypeSandboxUser is the role an API key can never give.
const AccountTypeSandboxUser = "SANDBOX_USER"

// AccountTypes are the roles a workspace user can have (UserAccountType). Companies without
// role-based access control can give only ADMIN, DEVELOPER and BUSINESS; no API key can give
// SANDBOX_USER.
var AccountTypes = []string{
	"ADMIN", "DEVELOPER", "BUSINESS", "BILLING_ADMIN", "SECURITY_ADMIN",
	"WORKSPACE_SETTINGS_ADMIN", "WORKSPACE_ADMIN", "ANALYST", AccountTypeSandboxUser,
}

// userFields selects what USER_FIELDS selects in the SDK.
const userFields = `
	email
	uid
	fullName
	accountType
	status
	inviteStatus
	invitedAt
	lastLoginAt
`

// User is a member of a workspace, a former member, or an invitee.
type User struct {
	// Email is lowercase; nil when the sign-in provider no longer knows a member.
	Email *string `json:"email"`
	// UID is nil for an invitee.
	UID         *string `json:"uid"`
	FullName    *string `json:"fullName"`
	AccountType *string `json:"accountType"`
	Status      string  `json:"status"`
	// InviteStatus is PENDING or EXPIRED for an INVITED user, nil otherwise.
	InviteStatus *string `json:"inviteStatus"`
	InvitedAt    *string `json:"invitedAt"`
	LastLoginAt  *string `json:"lastLoginAt"`
}

// HoldsEmail reports whether u holds the email as Paradime counts it when inviting: an
// expired invitation holds nothing.
func (u *User) HoldsEmail() bool {
	return u.Status != UserStatusInvited || u.InviteStatus == nil || *u.InviteStatus != InviteStatusExpired
}

// ListUsers reads a workspace's members, former members and invitees, ordered by email,
// then status. statuses filters by status when not empty.
func (c *Client) ListUsers(ctx context.Context, workspaceUID string, statuses []string) ([]User, error) {
	query := `
		query adminUsers($status: [UserStatus!], $first: Int, $after: String) {
			users(status: $status, first: $first, after: $after) {
				edges {
					node {` + userFields + `}
				}` + connectionFields + `
			}
		}`
	var status any
	if len(statuses) > 0 {
		status = statuses
	}
	return collect(ctx, func(ctx context.Context, after *string) (*Connection[User], error) {
		var data struct {
			Users *Connection[User] `json:"users"`
		}
		err := c.Execute(ctx, Request{
			Query:        query,
			Variables:    map[string]any{"status": status, "first": MaxPageSize, "after": after},
			WorkspaceUID: workspaceUID,
		}, &data)
		return data.Users, err
	})
}

// FindUser finds the user with email, ignoring case: the active member, else the invitee
// (a pending invitation before an expired one), else the former member. Nil when there is
// none.
func (c *Client) FindUser(ctx context.Context, workspaceUID, email string) (*User, error) {
	users, err := c.ListUsers(ctx, workspaceUID, nil)
	if err != nil {
		return nil, err
	}
	var found *User
	for i := range users {
		u := &users[i]
		if u.Email == nil || !strings.EqualFold(*u.Email, email) {
			continue
		}
		if found == nil || userRank(u) < userRank(found) {
			found = u
		}
	}
	return found, nil
}

func userRank(u *User) int {
	switch {
	case u.Status == UserStatusActive:
		return 0
	case u.Status == UserStatusInvited && u.HoldsEmail():
		return 1
	case u.Status == UserStatusInvited:
		return 2
	default:
		return 3
	}
}

// CreateUser invites a person by email with a role, and sends them the invitation email.
// An email that belongs to a user or to a pending invitation is a CONFLICT.
func (c *Client) CreateUser(ctx context.Context, workspaceUID, email, accountType string) (*User, error) {
	return c.mutateUser(ctx, workspaceUID, "createUser", map[string]any{"email": email, "accountType": accountType})
}

// UpdateUser changes an active member's role.
func (c *Client) UpdateUser(ctx context.Context, workspaceUID, uid, accountType string) (*User, error) {
	return c.mutateUser(ctx, workspaceUID, "updateUser", map[string]any{"uid": uid, "accountType": accountType})
}

// DeactivateUser deactivates a member. Deactivating a former member is not an error.
func (c *Client) DeactivateUser(ctx context.Context, workspaceUID, uid string) (*User, error) {
	return c.mutateUser(ctx, workspaceUID, "deactivateUser", map[string]any{"uid": uid})
}

// ReactivateUser brings a former member back with the role they had. Reactivating an
// active member is not an error.
func (c *Client) ReactivateUser(ctx context.Context, workspaceUID, uid string) (*User, error) {
	return c.mutateUser(ctx, workspaceUID, "reactivateUser", map[string]any{"uid": uid})
}

func (c *Client) mutateUser(ctx context.Context, workspaceUID, mutation string, input map[string]any) (*User, error) {
	query := fmt.Sprintf(`
		mutation admin%[1]s($input: %[1]sInput!) {
			%[2]s(input: $input) {
				user {%[3]s}
			}
		}`, upperFirst(mutation), mutation, userFields)
	var data map[string]*struct {
		User *User `json:"user"`
	}
	err := c.Execute(ctx, Request{Query: query, Variables: map[string]any{"input": input}, WorkspaceUID: workspaceUID}, &data)
	if err != nil {
		return nil, err
	}
	if data[mutation] == nil || data[mutation].User == nil {
		return nil, fmt.Errorf("the API returned no user for %s", mutation)
	}
	return data[mutation].User, nil
}

// AutoJoinDomains are a workspace's auto-join domains, and the workspace's uid.
type AutoJoinDomains struct {
	WorkspaceUID string   `json:"uid"`
	Domains      []string `json:"autoJoinDomains"`
}

// GetAutoJoinDomains reads the email domains whose users join a workspace on sign-in
// without an invitation, lowercase and sorted. uid empty reads the key's workspace, or the
// one a company token targets. A workspace that no longer exists is NOT_FOUND.
func (c *Client) GetAutoJoinDomains(ctx context.Context, uid string) (*AutoJoinDomains, error) {
	uid = c.Workspace(uid)
	var data struct {
		Workspace *AutoJoinDomains `json:"workspace"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			query adminAutoJoinDomains($workspaceUid: String) {
				workspace(workspaceUid: $workspaceUid) {
					uid
					autoJoinDomains
				}
			}`,
		Variables: map[string]any{"workspaceUid": nullable(uid)},
		// As GetWorkspace: a uid sent as an argument makes a deleted workspace NOT_FOUND.
		AccountWide: uid != "",
	}, &data)
	if err != nil {
		return nil, err
	}
	if data.Workspace == nil {
		return nil, fmt.Errorf("the API returned no workspace")
	}
	if data.Workspace.Domains == nil {
		data.Workspace.Domains = []string{}
	}
	return data.Workspace, nil
}

// SetAutoJoinDomains replaces a workspace's auto-join domains; none turns auto-join off.
// Paradime trims and lowercases them.
func (c *Client) SetAutoJoinDomains(ctx context.Context, workspaceUID string, domains []string) (*AutoJoinDomains, error) {
	if domains == nil {
		domains = []string{}
	}
	var data struct {
		SetAutoJoinDomains *struct {
			Workspace *AutoJoinDomains `json:"workspace"`
		} `json:"setAutoJoinDomains"`
	}
	err := c.Execute(ctx, Request{
		Query: `
			mutation adminSetAutoJoinDomains($input: SetAutoJoinDomainsInput!) {
				setAutoJoinDomains(input: $input) {
					workspace {
						uid
						autoJoinDomains
					}
				}
			}`,
		Variables:    map[string]any{"input": map[string]any{"domains": domains}},
		WorkspaceUID: workspaceUID,
	}, &data)
	if err != nil {
		return nil, err
	}
	if data.SetAutoJoinDomains == nil || data.SetAutoJoinDomains.Workspace == nil {
		return nil, fmt.Errorf("the API returned no workspace for setAutoJoinDomains")
	}
	result := data.SetAutoJoinDomains.Workspace
	if result.Domains == nil {
		result.Domains = []string{}
	}
	return result, nil
}
