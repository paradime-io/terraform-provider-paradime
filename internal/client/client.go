// Package client is a Go client for the Paradime Admin GraphQL API.
//
// It mirrors the transport of the Paradime Python SDK (paradime/apis/admin/transport.py):
// the same authentication headers, the same typed error codes, the same retries on
// RATE_LIMITED, and the same redaction of the company token that can sit in the API
// endpoint's path.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	// CompanyTokenPrefix marks a company-level bearer token, valid across workspaces.
	CompanyTokenPrefix = "prdm_cmp_"
	// WorkspaceTokenPrefix marks a workspace-level bearer token.
	WorkspaceTokenPrefix = "prdm_wsp_"

	// WorkspaceHeader selects the workspace a request targets.
	WorkspaceHeader = "X-Paradime-Workspace"

	// RuntimeHeader names the client's runtime in the API's usage records.
	RuntimeHeader = "X-PARADIME-RUNTIME"
	// Runtime is what the provider sends in RuntimeHeader.
	Runtime = "terraform"

	// DefaultMaxRateLimitRetries is how many times a rate-limited request is retried.
	DefaultMaxRateLimitRetries = 3
	// DefaultMaxRetryWait is the longest wait the client retries after.
	DefaultMaxRetryWait = 60 * time.Second
	// DefaultRetryWait is the wait when the server names none.
	DefaultRetryWait = time.Second
	// DefaultTimeout is the timeout of one HTTP request.
	DefaultTimeout = 60 * time.Second

	// MaxPageSize is the largest page the API serves.
	MaxPageSize = 500
)

// Config holds what a Client needs.
type Config struct {
	// Endpoint is the GraphQL endpoint, as shown in the workspace's API settings.
	Endpoint string
	// APIKey is the legacy API key. Not needed with a bearer token.
	APIKey string
	// APISecret is the legacy API secret, or a bearer token (prdm_wsp_... or prdm_cmp_...).
	APISecret string
	// WorkspaceUID selects the workspace for a company token.
	WorkspaceUID string
	// UserAgent is sent as the User-Agent header.
	UserAgent string

	// HTTPClient sends the requests. A client with DefaultTimeout when nil.
	HTTPClient *http.Client
	// MaxRateLimitRetries overrides DefaultMaxRateLimitRetries when not nil.
	MaxRateLimitRetries *int
	// MaxRetryWait overrides DefaultMaxRetryWait when not zero.
	MaxRetryWait time.Duration
	// Sleep waits between retries. Waits on a timer, or until ctx is done, when nil.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Client sends Admin API requests.
type Client struct {
	endpoint            string
	apiKey              string
	apiSecret           string
	workspaceUID        string
	userAgent           string
	httpClient          *http.Client
	maxRateLimitRetries int
	maxRetryWait        time.Duration
	sleep               func(ctx context.Context, d time.Duration) error
}

// New checks cfg and returns a Client.
func New(cfg Config) (*Client, error) {
	if cfg.Endpoint == "" {
		return nil, errors.New("the API endpoint is required")
	}
	if cfg.APISecret == "" {
		return nil, errors.New("the API secret or token is required")
	}
	if !IsBearerToken(cfg.APISecret) && cfg.APIKey == "" {
		return nil, fmt.Errorf(
			"an API key is required when the API secret is a legacy secret (one that does not start with %q or %q)",
			WorkspaceTokenPrefix, CompanyTokenPrefix,
		)
	}
	c := &Client{
		endpoint:            cfg.Endpoint,
		apiKey:              cfg.APIKey,
		apiSecret:           cfg.APISecret,
		workspaceUID:        cfg.WorkspaceUID,
		userAgent:           cfg.UserAgent,
		httpClient:          cfg.HTTPClient,
		maxRateLimitRetries: DefaultMaxRateLimitRetries,
		maxRetryWait:        DefaultMaxRetryWait,
		sleep:               cfg.Sleep,
	}
	if c.httpClient == nil {
		c.httpClient = &http.Client{Timeout: DefaultTimeout}
	}
	if cfg.MaxRateLimitRetries != nil {
		c.maxRateLimitRetries = *cfg.MaxRateLimitRetries
	}
	if cfg.MaxRetryWait > 0 {
		c.maxRetryWait = cfg.MaxRetryWait
	}
	if c.sleep == nil {
		c.sleep = sleepContext
	}
	return c, nil
}

// IsBearerToken reports whether secret is a bearer token rather than a legacy secret.
func IsBearerToken(secret string) bool {
	return strings.HasPrefix(secret, CompanyTokenPrefix) || strings.HasPrefix(secret, WorkspaceTokenPrefix)
}

// IsCompanyToken reports whether the client authenticates with a company-level token.
func (c *Client) IsCompanyToken() bool {
	return strings.HasPrefix(c.apiSecret, CompanyTokenPrefix)
}

// WorkspaceUID is the workspace the client targets by default; empty for a workspace
// token or legacy key, which are bound to one workspace.
func (c *Client) WorkspaceUID() string {
	return c.workspaceUID
}

// Workspace returns uid when set, else the client's own workspace.
func (c *Client) Workspace(uid string) string {
	if uid != "" {
		return uid
	}
	return c.workspaceUID
}

// Request is one GraphQL document to run.
type Request struct {
	Query     string
	Variables map[string]any
	// WorkspaceUID is sent in X-Paradime-Workspace in place of the client's.
	WorkspaceUID string
	// AccountWide sends no X-Paradime-Workspace: the operation acts on the account, such as
	// createWorkspace.
	AccountWide bool
	// LinkedFields are fields that link another object. A MISSING_CAPABILITY or
	// PLAN_UPGRADE_REQUIRED error on one, when it reads null and the object holding it was
	// read, leaves it null in place of failing: the key can read the object but not the
	// one it links to.
	LinkedFields []string
}

// Execute runs req, retrying while rate limited, and decodes its data into out.
func (c *Client) Execute(ctx context.Context, req Request, out any) error {
	retries := 0
	for {
		err := c.executeOnce(ctx, req, out)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != CodeRateLimited {
			return err
		}
		wait := DefaultRetryWait
		if apiErr.RetryAfter != nil {
			wait = *apiErr.RetryAfter
		}
		if retries >= c.maxRateLimitRetries || wait > c.maxRetryWait {
			return err
		}
		retries++
		if sleepErr := c.sleep(ctx, wait); sleepErr != nil {
			return sleepErr
		}
	}
}

type graphQLResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []GraphQLError  `json:"errors"`
}

// GraphQLError is one entry of a response's `errors`.
type GraphQLError struct {
	Message    string         `json:"message"`
	Path       []any          `json:"path"`
	Extensions map[string]any `json:"extensions"`
}

func (c *Client) executeOnce(ctx context.Context, req Request, out any) error {
	variables := req.Variables
	if variables == nil {
		variables = map[string]any{}
	}
	payload, err := json.Marshal(map[string]any{"query": req.Query, "variables": variables})
	if err != nil {
		return fmt.Errorf("encoding the request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return c.connectionError(err)
	}
	c.setHeaders(httpReq, req.WorkspaceUID, req.AccountWide)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return c.connectionError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return c.connectionError(err)
	}

	var body graphQLResponse
	bodyErr := json.Unmarshal(raw, &body)
	retryAfterHeader := resp.Header.Get("Retry-After")

	if bodyErr == nil && len(body.Errors) > 0 {
		errs := body.Errors
		if len(req.LinkedFields) > 0 {
			errs = withoutUnreadableLinks(errs, body.Data, req.LinkedFields)
		}
		if len(errs) > 0 {
			apiErr := apiErrorFromErrors(errs, retryAfterHeader)
			apiErr.StatusCode = resp.StatusCode
			apiErr.Message = redactCompanyToken(apiErr.Message, c.endpoint)
			return apiErr
		}
	}
	text := redactCompanyToken(string(raw), c.endpoint)
	if resp.StatusCode == http.StatusTooManyRequests {
		return &APIError{
			Code:         CodeRateLimited,
			Message:      "Too many requests.",
			RetryAfter:   parseRetryAfter(retryAfterHeader),
			StatusCode:   resp.StatusCode,
			ResponseText: text,
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || bodyErr != nil || isNull(body.Data) {
		return &APIError{
			Message:      fmt.Sprintf("Error: %d - %s", resp.StatusCode, text),
			StatusCode:   resp.StatusCode,
			ResponseText: text,
		}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body.Data, out); err != nil {
		return fmt.Errorf("decoding the response: %w", err)
	}
	return nil
}

func (c *Client) setHeaders(req *http.Request, workspaceUID string, accountWide bool) {
	req.Header.Set("Content-Type", "application/json")
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	// The API records this header with each request's usage, as it does the Python SDK's
	// runtime; it is not checked.
	req.Header.Set(RuntimeHeader, Runtime)
	if IsBearerToken(c.apiSecret) {
		req.Header.Set("Authorization", "Bearer "+c.apiSecret)
	} else {
		req.Header.Set("X-API-KEY", c.apiKey)
		req.Header.Set("X-API-SECRET", c.apiSecret)
	}
	if uid := c.Workspace(workspaceUID); uid != "" && !accountWide {
		req.Header.Set(WorkspaceHeader, uid)
	}
}

func (c *Client) connectionError(err error) error {
	// A *url.Error names the endpoint, company token included: redact it from the message.
	reason := redactCompanyToken(err.Error(), c.endpoint)
	return &ConnectionError{
		Message: fmt.Sprintf("could not reach the Paradime API at %s (%s)", RedactEndpoint(c.endpoint), reason),
		cause:   err,
	}
}

func isNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// withoutUnreadableLinks drops the errors on linked fields the key can't read, when the
// object holding the field was read and the field reads null.
func withoutUnreadableLinks(errs []GraphQLError, data json.RawMessage, linkedFields []string) []GraphQLError {
	var tree any
	if err := json.Unmarshal(data, &tree); err != nil {
		return errs
	}
	if _, ok := tree.(map[string]any); !ok {
		return errs
	}
	linked := map[string]bool{}
	for _, f := range linkedFields {
		linked[f] = true
	}
	kept := errs[:0:0]
	for _, e := range errs {
		if !isUnreadableLink(e, tree, linked) {
			kept = append(kept, e)
		}
	}
	return kept
}

func isUnreadableLink(e GraphQLError, tree any, linked map[string]bool) bool {
	code, _ := e.Extensions["code"].(string)
	if code != string(CodeMissingCapability) && code != string(CodePlanUpgradeRequired) {
		return false
	}
	if len(e.Path) < 2 {
		return false
	}
	last, ok := e.Path[len(e.Path)-1].(string)
	if !ok || !linked[last] {
		return false
	}
	parent, ok := valueAt(tree, e.Path[:len(e.Path)-1]).(map[string]any)
	if !ok {
		return false
	}
	value, present := parent[last]
	return present && value == nil
}

func valueAt(data any, path []any) any {
	for _, part := range path {
		switch p := part.(type) {
		case string:
			m, ok := data.(map[string]any)
			if !ok {
				return nil
			}
			data = m[p]
		case float64:
			l, ok := data.([]any)
			i := int(p)
			if !ok || i < 0 || i >= len(l) {
				return nil
			}
			data = l[i]
		default:
			return nil
		}
	}
	return data
}
