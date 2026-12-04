package client

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrorCode is an Admin API error's `extensions.code`.
type ErrorCode string

const (
	CodeUnauthenticated      ErrorCode = "UNAUTHENTICATED"
	CodeMissingCapability    ErrorCode = "MISSING_CAPABILITY"
	CodeWorkspaceRequired    ErrorCode = "WORKSPACE_REQUIRED"
	CodeNotFound             ErrorCode = "NOT_FOUND"
	CodeValidationFailed     ErrorCode = "VALIDATION_FAILED"
	CodeConnectionTestFailed ErrorCode = "CONNECTION_TEST_FAILED"
	CodeConflict             ErrorCode = "CONFLICT"
	CodeRateLimited          ErrorCode = "RATE_LIMITED"
	CodePlanUpgradeRequired  ErrorCode = "PLAN_UPGRADE_REQUIRED"
	CodeInternal             ErrorCode = "INTERNAL"
)

// APIError is an error the API answered with.
type APIError struct {
	// Code is the error's code; empty when the server sent none.
	Code    ErrorCode
	Message string
	// Field is the input path the error is about, such as ["input", "slug"].
	Field      []string
	Extensions map[string]any
	// RetryAfter is how long to wait before retrying, when rate limited and the server said.
	RetryAfter   *time.Duration
	StatusCode   int
	ResponseText string
}

func (e *APIError) Error() string {
	var b strings.Builder
	if e.Code != "" {
		b.WriteString(string(e.Code))
		b.WriteString(": ")
	}
	b.WriteString(e.Message)
	if len(e.Field) > 0 {
		fmt.Fprintf(&b, " (field: %s)", strings.Join(e.Field, "."))
	}
	return b.String()
}

// ConnectionError is returned when the API can't be reached. Its message names the
// endpoint with the company token replaced by ***.
type ConnectionError struct {
	Message string
	cause   error
}

func (e *ConnectionError) Error() string { return e.Message }

// Unwrap returns the underlying error, so context cancellation can be detected. Its own
// message may name the company token: print this error, not the cause.
func (e *ConnectionError) Unwrap() error { return e.cause }

// HasCode reports whether err is an APIError with code.
func HasCode(err error, code ErrorCode) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Code == code
}

// IsNotFound reports whether err is a NOT_FOUND error.
func IsNotFound(err error) bool { return HasCode(err, CodeNotFound) }

func apiErrorFromErrors(errs []GraphQLError, retryAfterHeader string) *APIError {
	first := errs[0]
	ext := first.Extensions
	if ext == nil {
		ext = map[string]any{}
	}
	code, _ := ext["code"].(string)
	var field []string
	switch f := ext["field"].(type) {
	case string:
		field = []string{f}
	case []any:
		for _, part := range f {
			field = append(field, fmt.Sprint(part))
		}
	}
	retryAfter := parseRetryAfter(ext["retryAfter"])
	if retryAfter == nil {
		retryAfter = parseRetryAfter(retryAfterHeader)
	}
	message := first.Message
	if message == "" {
		message = fmt.Sprintf("%v", errs)
	}
	return &APIError{
		Code:       ErrorCode(code),
		Message:    message,
		Field:      field,
		Extensions: ext,
		RetryAfter: retryAfter,
	}
}

func parseRetryAfter(value any) *time.Duration {
	var seconds float64
	switch v := value.(type) {
	case float64:
		seconds = v
	case int:
		seconds = float64(v)
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return nil
		}
		seconds = parsed
	default:
		return nil
	}
	if seconds < 0 {
		return nil
	}
	d := time.Duration(seconds * float64(time.Second))
	return &d
}

// companyTokenPath matches the company token a company endpoint carries in its path.
var companyTokenPath = regexp.MustCompile(`(/api/v\d+/)([^/?#]+)`)

// RedactEndpoint replaces the company token in an endpoint's path with ***.
func RedactEndpoint(endpoint string) string {
	return companyTokenPath.ReplaceAllString(endpoint, "${1}***")
}

func redactCompanyToken(text, endpoint string) string {
	redacted := companyTokenPath.ReplaceAllString(text, "${1}***")
	if m := companyTokenPath.FindStringSubmatch(endpoint); m != nil {
		redacted = strings.ReplaceAll(redacted, m[2], "***")
	}
	return redacted
}
