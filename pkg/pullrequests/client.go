package pullrequests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

// requestTimeout bounds one request: the shared client has no limit of its own.
const requestTimeout = 60 * time.Second

// maxFailures is how many requests in a row may fail before the count is given up: the
// server is then down or out of reach, and not just slow to answer some of them.
const maxFailures = 20

// maxDetail is how many characters of a platform's own message are kept for the reports.
const maxDetail = 200

// errGaveUp marks the error of the last of those failures.
var errGaveUp = errors.New("too many requests failed, the last one because")

// RequestError is a reply other than 200.
type RequestError struct {
	Status      int
	Detail      string // the platform's own message, when it gave one
	RateLimited bool
}

func (e *RequestError) Error() string {
	reason := "the server refused the request"
	switch {
	case e.RateLimited:
		reason = "the platform's API limit was reached"
	case e.Status == http.StatusUnauthorized:
		reason = "the access token was rejected"
	case e.Status == http.StatusForbidden:
		reason = "the access token cannot read pull requests"
	case e.Status == http.StatusNotFound:
		reason = "not found, or the access token cannot read it"
	case e.Status >= http.StatusInternalServerError:
		reason = "the server failed"
	}
	if e.Detail == "" {
		return fmt.Sprintf("%s (HTTP %d)", reason, e.Status)
	}
	return fmt.Sprintf("%s (HTTP %d: %s)", reason, e.Status, e.Detail)
}

// StopsCounting reports whether every further request would fail in the same way: the
// token is rejected or lacks a permission, the API limit is reached, or the count was
// cancelled. Asking again would only use up requests the platform is already refusing.
func StopsCounting(err error) bool {
	if errors.Is(err, context.Canceled) || GaveUp(err) {
		return true
	}
	var refused *RequestError
	if !errors.As(err, &refused) {
		return false
	}
	return refused.RateLimited || refused.Status == http.StatusUnauthorized ||
		(refused.Status == http.StatusForbidden && strings.Contains(strings.ToLower(refused.Detail), "scope"))
}

// GaveUp reports whether the error ends the count because too many requests failed.
func GaveUp(err error) bool { return errors.Is(err, errGaveUp) }

// Client sends the requests of one count.
type Client struct {
	// Authorize adds the credentials to a request.
	Authorize func(req *http.Request)

	failures atomic.Int32 // in a row
}

// failingReply is a reply that can say that the request failed although its status is 200,
// as GraphQL ones do.
type failingReply interface{ Failure() error }

// Get reads a JSON reply into result.
func (c *Client) Get(ctx context.Context, address string, result any) error {
	return c.send(ctx, http.MethodGet, address, nil, result)
}

// Query sends a GraphQL query and reads its reply into result.
func (c *Client) Query(ctx context.Context, address, query string, variables map[string]any, result any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	return c.send(ctx, http.MethodPost, address, body, result)
}

// send makes the request, and once more when the server or the network failed. It never
// tries again, nor waits, after a refusal.
func (c *Client) send(ctx context.Context, method, address string, body []byte, result any) error {
	err := c.sendOnce(ctx, method, address, body, result)
	if err != nil && ctx.Err() == nil && worthRepeating(err) {
		err = c.sendOnce(ctx, method, address, body, result)
	}
	if err == nil {
		if reply, ok := result.(failingReply); ok {
			err = reply.Failure()
		}
	}
	return c.giveUp(err)
}

// worthRepeating reports whether a request may succeed the second time. One that took the
// whole time allowed would only take it again.
func worthRepeating(err error) bool {
	var refused *RequestError
	if errors.As(err, &refused) {
		return !refused.RateLimited && refused.Status >= http.StatusInternalServerError
	}
	return !errors.Is(err, context.DeadlineExceeded)
}

// giveUp counts the failures in a row, and makes the last one allowed stop the count. A
// refusal of one repository is an answer, not a failure.
func (c *Client) giveUp(err error) error {
	var refused *RequestError
	answered := errors.As(err, &refused) && refused.Status < http.StatusInternalServerError && refused.Status != http.StatusUnauthorized
	if err == nil || answered {
		c.failures.Store(0)
		return err
	}
	if c.failures.Add(1) >= maxFailures {
		return fmt.Errorf("%w: %w", errGaveUp, err)
	}
	return err
}

func (c *Client) sendOnce(ctx context.Context, method, address string, body []byte, result any) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.Authorize(req)

	resp, err := utils.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	reply, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		detail := messageIn(reply)
		return &RequestError{Status: resp.StatusCode, Detail: detail, RateLimited: isRateLimit(resp, detail)}
	}
	if err := json.Unmarshal(reply, result); err != nil {
		// A sign-in page instead of data, which some servers send with a 200.
		return fmt.Errorf("the server's reply was not readable: %w", err)
	}
	return nil
}

// isRateLimit recognizes a refusal for sending too many requests. GitHub answers 403 for
// those too.
func isRateLimit(resp *http.Response, detail string) bool {
	if resp.StatusCode == http.StatusTooManyRequests {
		return true
	}
	return resp.StatusCode == http.StatusForbidden &&
		(resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0" ||
			NamesRateLimit(detail))
}

// NamesRateLimit reports whether a platform's message is about its API limit.
func NamesRateLimit(message string) bool {
	return strings.Contains(strings.ToLower(message), "rate limit")
}

// messageIn finds the platform's message in an error reply: each one has its own shape.
func messageIn(reply []byte) string {
	var body struct {
		Message string `json:"message"` // GitHub, GitLab, Azure DevOps
		Error   any    `json:"error"`   // Bitbucket Cloud (an object), GitLab (a text)
		Errors  []struct {
			Message string `json:"message"` // Bitbucket Data Center
		} `json:"errors"`
	}
	if json.Unmarshal(reply, &body) != nil {
		return ""
	}
	message := body.Message
	switch failure := body.Error.(type) {
	case string:
		message = failure
	case map[string]any:
		message, _ = failure["message"].(string)
	}
	if message == "" && len(body.Errors) > 0 {
		message = body.Errors[0].Message
	}
	if runes := []rune(strings.TrimSpace(message)); len(runes) > maxDetail {
		return string(runes[:maxDetail]) + "..."
	}
	return strings.TrimSpace(message)
}
