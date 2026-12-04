package provider

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

// The fake's users, auto-join domains and API keys. Their rules follow
// business_logic/external_api/admin/users.py and api_keys.py in the backend, and
// core/signup/domain_whitelist.py.

type fakeUser struct {
	Email, UID, AccountType, Status, InviteStatus string
}

type fakeUsers struct {
	users   []*fakeUser
	domains []string
	nextUID int
}

type fakeAPIKey struct {
	ID, Name   string
	Groups     []string
	Workspaces []string
	Workspace  string
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
}

// fakeKeys is the account's API keys, and what the calling key holds.
type fakeKeys struct {
	nextID  int
	company map[string]*fakeAPIKey
	// workspace holds the workspace keys, by id; each names its workspace.
	workspace map[string]*fakeAPIKey
	// callerExpiry is when the calling key expires; nil when it never does.
	callerExpiry *time.Time
	// callerLacks are the capability groups the calling key doesn't hold.
	callerLacks map[string]bool
}

func (f *fakeAPI) usersOf(ws *fakeWorkspace) *fakeUsers {
	return extState(ws, "users", func() *fakeUsers { return &fakeUsers{} })
}

// keys is the account's: kept with ws-1, which every fake has.
func (f *fakeAPI) keys() *fakeKeys {
	return extState(f.workspaces["ws-1"], "apiKeys", func() *fakeKeys {
		return &fakeKeys{
			company: map[string]*fakeAPIKey{}, workspace: map[string]*fakeAPIKey{},
			callerLacks: map[string]bool{"VIEW_AUDIT_LOGS": true},
		}
	})
}

// fakeGroupCapabilities are some groups' capabilities; the others get one named after them.
var fakeGroupCapabilities = map[string][]string{
	"MANAGE_USERS_ADMIN": {"users:admin:read", "users:admin:write"},
	"VIEW_USERS_ADMIN":   {"users:admin:read"},
	"VIEW_USAGE":         {"usage:read"},
	"MANAGE_API_KEYS":    {"api_keys:read", "api_keys:write"},
	"MANAGE_WORKSPACES":  {"workspaces:create", "workspaces:delete", "workspaces:list", "workspaces:update"},
}

var (
	fakeDomainLabel = regexp.MustCompile(`^[a-z0-9-]{1,63}$`)
	// fakeEmailRule is utils/email.py is_valid_email.
	fakeEmailRule = regexp.MustCompile(`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`)
)

func init() {
	fakeWorkspaceHandlers = append(fakeWorkspaceHandlers, (*fakeAPI).handleUsers)
	fakeAccountHandlers = append(fakeAccountHandlers, (*fakeAPI).handleAccountKeys)
}

func (f *fakeAPI) handleUsers(ws *fakeWorkspace, op string, variables map[string]any) (data any, ferr *fakeError, handled bool) {
	input, _ := variables["input"].(map[string]any)
	users := f.usersOf(ws)
	var user *fakeUser
	switch op {
	case "adminUsers":
		var statuses []any
		if s, ok := variables["status"].([]any); ok {
			statuses = s
		}
		edges := []any{}
		sorted := append([]*fakeUser{}, users.users...)
		sort.SliceStable(sorted, func(i, j int) bool {
			if sorted[i].Email != sorted[j].Email {
				return sorted[i].Email < sorted[j].Email
			}
			return sorted[i].Status < sorted[j].Status
		})
		for _, u := range sorted {
			if len(statuses) > 0 && !containsAny(statuses, u.Status) {
				continue
			}
			edges = append(edges, map[string]any{"node": u.node()})
		}
		return map[string]any{"users": map[string]any{
			"edges": edges, "totalCount": len(edges), "pageInfo": map[string]any{"endCursor": nil, "hasNextPage": false},
		}}, nil, true
	case "adminCreateUser":
		user, ferr = users.create(input)
	case "adminUpdateUser":
		if user, ferr = users.member(input); ferr == nil {
			role, _ := input["accountType"].(string)
			switch {
			case role == client.AccountTypeSandboxUser:
				ferr = &fakeError{client.CodeValidationFailed, "An API key can't give the SANDBOX_USER role in this workspace."}
			case user.Status != client.UserStatusActive:
				ferr = &fakeError{client.CodeConflict, "This user is deactivated; reactivate them with `reactivateUser` first."}
			default:
				user.AccountType = role
			}
		}
	case "adminDeactivateUser":
		if user, ferr = users.member(input); ferr == nil {
			user.Status = client.UserStatusDeactivated
		}
	case "adminReactivateUser":
		if user, ferr = users.member(input); ferr == nil {
			user.Status = client.UserStatusActive
		}
	case "adminSetAutoJoinDomains":
		raw, _ := input["domains"].([]any)
		set := map[string]bool{}
		for i, d := range raw {
			domain, ok := fakeNormaliseDomain(fmt.Sprint(d))
			if !ok {
				return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("'%v' is not a domain such as example.com. (field input.domains.%d)", d, i)}, true
			}
			set[domain] = true
		}
		users.domains = users.domains[:0]
		for d := range set {
			users.domains = append(users.domains, d)
		}
		sort.Strings(users.domains)
		return map[string]any{"setAutoJoinDomains": map[string]any{"workspace": map[string]any{
			"uid": ws.UID, "autoJoinDomains": append([]string{}, users.domains...),
		}}}, nil, true
	case "adminCreateApiKey":
		key, token, ferr := f.createKey(input, ws.UID)
		if ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"createApiKey": map[string]any{"apiKey": key.node(), "token": token}}, nil, true
	case "adminRevokeApiKey":
		id, _ := input["id"].(string)
		key := f.keys().workspace[id]
		if key == nil || key.Workspace != ws.UID {
			return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("No API key with id '%s' here.", id)}, true
		}
		// Revoking a workspace key makes it expire now.
		if key.ExpiresAt == nil || key.ExpiresAt.After(time.Now()) {
			key.ExpiresAt = ptr(time.Now().UTC())
		}
		return map[string]any{"revokeApiKey": map[string]any{"apiKey": key.node()}}, nil, true
	default:
		return nil, nil, false
	}
	if ferr != nil {
		return nil, ferr, true
	}
	field := strings.ToLower(op[5:6]) + op[6:]
	return map[string]any{field: map[string]any{"user": user.node()}}, nil, true
}

func containsAny(values []any, s string) bool {
	for _, v := range values {
		if v == s {
			return true
		}
	}
	return false
}

func (u *fakeUser) node() map[string]any {
	node := map[string]any{
		"email": u.Email, "uid": nil, "fullName": nil, "accountType": u.AccountType, "status": u.Status,
		"inviteStatus": nil, "invitedAt": nil, "lastLoginAt": nil,
	}
	if u.UID != "" {
		node["uid"] = u.UID
		node["fullName"] = "User " + u.UID
	}
	if u.Status == client.UserStatusInvited {
		node["inviteStatus"] = u.InviteStatus
		node["invitedAt"] = "2026-12-04T10:00:00+00:00"
	}
	return node
}

func (us *fakeUsers) create(input map[string]any) (*fakeUser, *fakeError) {
	email := strings.ToLower(strings.TrimSpace(fmt.Sprint(input["email"])))
	role, _ := input["accountType"].(string)
	if !fakeEmailRule.MatchString(email) {
		return nil, &fakeError{client.CodeValidationFailed, fmt.Sprintf("'%v' is not an email address such as name@example.com.", input["email"])}
	}
	if role == client.AccountTypeSandboxUser {
		return nil, &fakeError{client.CodeValidationFailed, "An API key can't give the SANDBOX_USER role in this workspace."}
	}
	kept := us.users[:0]
	for _, u := range us.users {
		if u.Email != email {
			kept = append(kept, u)
			continue
		}
		switch {
		case u.Status == client.UserStatusActive:
			return nil, &fakeError{client.CodeConflict, "A member of this workspace already has this email."}
		case u.Status == client.UserStatusDeactivated:
			return nil, &fakeError{client.CodeConflict, "A former member of this workspace has this email; reactivate them with `reactivateUser`."}
		case u.InviteStatus == client.InviteStatusPending:
			return nil, &fakeError{client.CodeConflict, "This email already has a pending invitation to this workspace."}
		}
		// An expired invitation gives way to the new one.
	}
	us.users = kept
	u := &fakeUser{Email: email, AccountType: role, Status: client.UserStatusInvited, InviteStatus: client.InviteStatusPending}
	us.users = append(us.users, u)
	return u, nil
}

func (us *fakeUsers) member(input map[string]any) (*fakeUser, *fakeError) {
	uid, _ := input["uid"].(string)
	for _, u := range us.users {
		if u.UID != "" && u.UID == uid {
			return u, nil
		}
	}
	return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("No user with uid '%s' has been a member of this workspace.", uid)}
}

// acceptInvite makes the invitee with email in ws a member, as when they sign up; it
// returns their uid.
func (f *fakeAPI) acceptInvite(wsUID, email string) string {
	var uid string
	f.do(func() {
		users := f.usersOf(f.workspaces[wsUID])
		for _, u := range users.users {
			if u.Email == email && u.Status == client.UserStatusInvited {
				users.nextUID++
				uid = fmt.Sprintf("user-%d", users.nextUID)
				u.UID, u.Status, u.InviteStatus = uid, client.UserStatusActive, ""
			}
		}
	})
	if uid == "" {
		f.t.Fatalf("no invitation to %s in %s", email, wsUID)
	}
	return uid
}

// setUser changes the user with email in the provider's workspace, out of band.
func (f *fakeAPI) setUser(email string, change func(u *fakeUser)) {
	f.do(func() {
		for _, u := range f.usersOf(f.workspaces["ws-1"]).users {
			if u.Email == email {
				change(u)
				return
			}
		}
		f.t.Fatalf("no user %s", email)
	})
}

// addMember adds an active member to ws, out of band.
func (f *fakeAPI) addMember(wsUID, email, role string) {
	f.do(func() {
		users := f.usersOf(f.workspaces[wsUID])
		users.nextUID++
		users.users = append(users.users, &fakeUser{Email: email, UID: fmt.Sprintf("user-%d", users.nextUID), AccountType: role, Status: client.UserStatusActive})
	})
}

func (f *fakeAPI) user(wsUID, email string) *fakeUser {
	var found *fakeUser
	f.do(func() {
		for _, u := range f.usersOf(f.workspaces[wsUID]).users {
			if u.Email == email {
				copied := *u
				found = &copied
			}
		}
	})
	return found
}

func fakeNormaliseDomain(domain string) (string, bool) {
	candidate := strings.ToLower(strings.TrimSpace(domain))
	labels := strings.Split(candidate, ".")
	if len(candidate) > 253 || len(labels) < 2 {
		return "", false
	}
	for _, label := range labels {
		if !fakeDomainLabel.MatchString(label) || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", false
		}
	}
	if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return "", false
	}
	return candidate, true
}

// handleAccountKeys answers the company API key operations, and the reads of a workspace
// by uid: its auto-join domains and API keys.
func (f *fakeAPI) handleAccountKeys(op, header string, variables map[string]any) (data any, ferr *fakeError, handled bool) {
	input, _ := variables["input"].(map[string]any)
	keys := f.keys()
	switch op {
	case "adminAutoJoinDomains", "adminApiKeys":
		ws, ferr := f.workspaceByUID(variables, header)
		if ferr != nil {
			return nil, ferr, true
		}
		if op == "adminAutoJoinDomains" {
			return map[string]any{"workspace": map[string]any{
				"uid": ws.UID, "autoJoinDomains": append([]string{}, f.usersOf(ws).domains...),
			}}, nil, true
		}
		ids := sortedKeyIDs(keys.workspace)
		edges := []any{}
		for _, id := range ids {
			key := keys.workspace[id]
			if key.Workspace == ws.UID && (key.ExpiresAt == nil || key.ExpiresAt.After(time.Now())) {
				edges = append(edges, map[string]any{"node": key.node()})
			}
		}
		return map[string]any{"workspace": map[string]any{"apiKeys": map[string]any{
			"edges": edges, "totalCount": len(edges), "pageInfo": map[string]any{"endCursor": nil, "hasNextPage": false},
		}}}, nil, true
	case "adminCompanyApiKeys", "adminCreateCompanyApiKey", "adminRevokeCompanyApiKey":
		if header != "" {
			f.t.Errorf("fake API: %s sent %s: %s", op, client.WorkspaceHeader, header)
		}
	default:
		return nil, nil, false
	}
	switch op {
	case "adminCompanyApiKeys":
		edges := []any{}
		for _, id := range sortedKeyIDs(keys.company) {
			if key := keys.company[id]; key.RevokedAt == nil {
				edges = append(edges, map[string]any{"node": key.node()})
			}
		}
		return map[string]any{"companyApiKeys": map[string]any{
			"edges": edges, "totalCount": len(edges), "pageInfo": map[string]any{"endCursor": nil, "hasNextPage": false},
		}}, nil, true
	case "adminCreateCompanyApiKey":
		key, token, ferr := f.createKey(input, "")
		if ferr != nil {
			return nil, ferr, true
		}
		return map[string]any{"createCompanyApiKey": map[string]any{"companyApiKey": key.node(), "token": token}}, nil, true
	default: // adminRevokeCompanyApiKey
		id, _ := input["id"].(string)
		key := keys.company[id]
		if key == nil {
			return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("No API key with id '%s' here.", id)}, true
		}
		if key.RevokedAt == nil {
			key.RevokedAt = ptr(time.Now().UTC())
		}
		return map[string]any{"revokeCompanyApiKey": map[string]any{"companyApiKey": key.node()}}, nil, true
	}
}

// workspaceByUID finds the workspace a read names in workspaceUid, else in the header, else
// the provider's; NOT_FOUND when it doesn't exist.
func (f *fakeAPI) workspaceByUID(variables map[string]any, header string) (*fakeWorkspace, *fakeError) {
	uid, _ := variables["workspaceUid"].(string)
	if uid == "" {
		uid = header
	}
	if uid == "" {
		uid = "ws-1"
	}
	ws := f.workspaces[uid]
	if ws == nil || ws.Deleted {
		return nil, &fakeError{client.CodeNotFound, fmt.Sprintf("This API key has no workspace with uid '%s'.", uid)}
	}
	return ws, nil
}

func sortedKeyIDs(keys map[string]*fakeAPIKey) []string {
	ids := make([]string, 0, len(keys))
	for id := range keys {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		return len(ids[i]) < len(ids[j]) || (len(ids[i]) == len(ids[j]) && ids[i] < ids[j])
	})
	return ids
}

// createKey creates a company key, or a workspace key of workspace when not empty.
func (f *fakeAPI) createKey(input map[string]any, workspace string) (*fakeAPIKey, string, *fakeError) {
	keys := f.keys()
	company := workspace == ""
	rawGroups, _ := input["capabilityGroups"].([]any)
	if len(rawGroups) == 0 {
		return nil, "", &fakeError{client.CodeValidationFailed, "Give the key at least one capability group."}
	}
	var groups []string
	for _, g := range rawGroups {
		group := fmt.Sprint(g)
		known := false
		for _, name := range client.CapabilityGroups {
			known = known || name == group
		}
		if !known || (!company && group == client.CapabilityGroupManageWorkspaces) {
			kind := map[bool]string{true: "a company API key", false: "a workspace API key"}[company]
			return nil, "", &fakeError{client.CodeValidationFailed, fmt.Sprintf("'%s' is not a capability group %s can be given.", strings.ToLower(group), kind)}
		}
		if keys.callerLacks[group] {
			return nil, "", &fakeError{client.CodeMissingCapability, fmt.Sprintf("This API key does not hold the '%s' capability group, so it cannot grant it.", strings.ToLower(group))}
		}
		groups = append(groups, group)
	}
	var workspaces []string
	if company {
		raw, _ := input["workspaceUids"].([]any)
		if len(raw) == 0 {
			return nil, "", &fakeError{client.CodeValidationFailed, "Give the key at least one workspace."}
		}
		for _, w := range raw {
			uid := fmt.Sprint(w)
			if ws := f.workspaces[uid]; ws == nil || ws.Deleted {
				return nil, "", &fakeError{client.CodeMissingCapability, fmt.Sprintf("This API key cannot reach workspace '%s', so it cannot grant it.", uid)}
			}
			workspaces = append(workspaces, uid)
		}
		sort.Strings(workspaces)
	}
	var expiresAt *time.Time
	if raw, ok := input["expiresAt"].(string); ok {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil, "", &fakeError{"", fmt.Sprintf("Variable '$input' got invalid value '%s' at 'input.expiresAt'; DateTime cannot represent value", raw)}
		}
		t = t.UTC()
		expiresAt = &t
		if !t.After(time.Now()) {
			return nil, "", &fakeError{client.CodeValidationFailed, "`expiresAt` must be in the future."}
		}
	}
	if limit := keys.callerExpiry; limit != nil && (expiresAt == nil || expiresAt.After(*limit)) {
		return nil, "", &fakeError{client.CodeValidationFailed, fmt.Sprintf("This API key expires at %sZ; a key it creates must expire no later.", limit.UTC().Format("2006-01-02T15:04:05"))}
	}
	name := strings.TrimSpace(fmt.Sprint(input["name"]))
	if name == "" {
		return nil, "", &fakeError{client.CodeValidationFailed, "An API key name cannot be blank."}
	}
	existing := keys.company
	if !company {
		existing = keys.workspace
	}
	for _, k := range existing {
		if k.Name == name && k.Workspace == workspace && k.RevokedAt == nil && (k.ExpiresAt == nil || k.ExpiresAt.After(time.Now())) {
			holder := map[bool]string{true: "company API key", false: "API key of this workspace"}[company]
			return nil, "", &fakeError{client.CodeConflict, fmt.Sprintf("An active %s already has this name; its token can't be shown again. Create the key under another name, or revoke the old one first.", holder)}
		}
	}
	keys.nextID++
	key := &fakeAPIKey{ID: fmt.Sprint(keys.nextID), Name: name, Groups: groups, Workspaces: workspaces, Workspace: workspace, ExpiresAt: expiresAt}
	existing[key.ID] = key
	prefix := map[bool]string{true: "prdm_cmp_", false: "prdm_wsp_"}[company]
	return key, prefix + "fake-secret-" + key.ID, nil
}

// fakeTime writes a time as the API writes an API key's: UTC, without an offset.
func fakeTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format("2006-01-02T15:04:05.999999")
}

func (k *fakeAPIKey) node() map[string]any {
	set := map[string]bool{}
	for _, g := range k.Groups {
		caps, ok := fakeGroupCapabilities[g]
		if !ok {
			caps = []string{strings.ToLower(g)}
		}
		for _, c := range caps {
			set[c] = true
		}
	}
	capabilities := []string{}
	for c := range set {
		capabilities = append(capabilities, c)
	}
	sort.Strings(capabilities)
	node := map[string]any{
		"id": k.ID, "name": k.Name, "capabilities": capabilities, "createdAt": "2026-12-04T10:00:00.123456",
		"expiresAt": fakeTime(k.ExpiresAt),
	}
	if k.Workspace == "" {
		edges := []any{}
		if k.RevokedAt == nil {
			for _, uid := range k.Workspaces {
				edges = append(edges, map[string]any{"node": map[string]any{"uid": uid}})
			}
		}
		node["revokedAt"] = fakeTime(k.RevokedAt)
		node["workspaces"] = map[string]any{"edges": edges}
	}
	return node
}
