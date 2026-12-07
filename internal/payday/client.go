// Package payday is a small client for the Payday.is REST API
// (https://apidoc.payday.is/).
package payday

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	ProductionURL = "https://api.payday.is"
	SandboxURL    = "https://api.test.payday.is"

	// Tokens are valid for 24 hours; refresh a little early.
	tokenTTL = 23 * time.Hour
	// Payday sits behind Cloudflare, which rejects some default user agents.
	userAgent = "payday-mcp/1.0"
)

// APIError is a non-2xx response from Payday.
type APIError struct {
	Status int
	Method string
	Path   string
	Body   string
}

func (e *APIError) Error() string {
	body := strings.TrimSpace(e.Body)
	if len(body) > 1000 {
		body = body[:1000] + "…"
	}
	return fmt.Sprintf("payday %s %s: HTTP %d: %s", e.Method, e.Path, e.Status, body)
}

// Client talks to one Payday environment with one set of OAuth client credentials.
type Client struct {
	BaseURL      string
	ClientID     string
	ClientSecret string
	HTTP         *http.Client
	now          func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

func New(baseURL, clientID, clientSecret string) *Client {
	return &Client{
		BaseURL:      strings.TrimRight(baseURL, "/"),
		ClientID:     clientID,
		ClientSecret: clientSecret,
		HTTP: &http.Client{
			Timeout: 60 * time.Second,
			// Payday's API does not redirect. Following one would resend the
			// client secret (token request body) or bearer token elsewhere.
			CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirect },
		},
		now: time.Now,
	}
}

func (c *Client) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && c.now().Before(c.expires) {
		return c.token, nil
	}
	body := map[string]string{"clientId": c.ClientID, "clientSecret": c.ClientSecret}
	raw, err := c.send(ctx, http.MethodPost, "/auth/token", nil, body, "")
	if err != nil {
		return "", authError(err)
	}
	var tok struct {
		AccessToken string `json:"accessToken"`
	}
	if err := json.Unmarshal(raw, &tok); err != nil || tok.AccessToken == "" {
		return "", fmt.Errorf("authenticating with Payday: unexpected token response")
	}
	c.token, c.expires = tok.AccessToken, c.now().Add(tokenTTL)
	return c.token, nil
}

// errRedirect deliberately omits the target URL, which could carry secrets.
var errRedirect = errors.New("Payday answered with a redirect, which this client refuses")

// oauthCodes are the standard OAuth 2.0 token error codes (RFC 6749 §5.2);
// anything else in an error response is not echoed.
var oauthCodes = map[string]bool{
	"invalid_request": true, "invalid_client": true, "invalid_grant": true,
	"unauthorized_client": true, "unsupported_grant_type": true, "invalid_scope": true,
}

// authError reports a failed token request without echoing the response body,
// which could quote the submitted credentials. Only the HTTP status and a
// standard OAuth error code (e.g. invalid_client) are kept.
func authError(err error) error {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		if errors.Is(err, errRedirect) {
			return fmt.Errorf("authenticating with Payday: %w", errRedirect)
		}
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // drop the request URL from transport errors
		}
		return fmt.Errorf("authenticating with Payday: %v", err)
	}
	var body struct {
		Error string `json:"error"`
	}
	msg := fmt.Sprintf("authenticating with Payday: HTTP %d", apiErr.Status)
	if json.Unmarshal([]byte(apiErr.Body), &body) == nil && oauthCodes[body.Error] {
		msg += " (" + body.Error + ")"
	}
	if apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusBadRequest {
		msg += ": check the client ID and secret"
	}
	return errors.New(msg)
}

func (c *Client) invalidateToken() {
	c.mu.Lock()
	c.token = ""
	c.mu.Unlock()
}

// Do performs an authenticated request and returns the raw response body.
// body may be nil; otherwise it is JSON-encoded.
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		tok, err := c.accessToken(ctx)
		if err != nil {
			return nil, err
		}
		raw, err := c.send(ctx, method, path, query, body, tok)
		if apiErr, ok := err.(*APIError); ok && apiErr.Status == http.StatusUnauthorized && attempt == 0 {
			c.invalidateToken()
			continue
		}
		return raw, err
	}
}

// JSON performs an authenticated request and decodes the response into out (if non-nil).
func (c *Client) JSON(ctx context.Context, method, path string, query url.Values, body, out any) error {
	raw, err := c.Do(ctx, method, path, query, body)
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decoding payday %s %s response: %w", method, path, err)
	}
	return nil
}

// JSONOnce is for journaled non-idempotent writes. No 401 replay or redirects.
// Every error (including malformed/empty success response) is ambiguous to callers.
func (c *Client) JSONOnce(ctx context.Context, method, path string, query url.Values, body, out any) error {
	tok, err := c.accessToken(ctx)
	if err != nil {
		return err
	}
	h := *c.HTTP
	h.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	raw, err := c.sendUsing(ctx, method, path, query, body, tok, &h)
	if err != nil {
		if apiErr, ok := err.(*APIError); ok && apiErr.Status == http.StatusUnauthorized {
			c.invalidateToken() // not replayed, but the caller's next attempt gets a fresh token
		}
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return fmt.Errorf("empty write response; reconcile without retry")
	}
	return json.Unmarshal(raw, out)
}

func (c *Client) send(ctx context.Context, method, path string, query url.Values, body any, token string) ([]byte, error) {
	return c.sendUsing(ctx, method, path, query, body, token, c.HTTP)
}

func (c *Client) sendUsing(ctx context.Context, method, path string, query url.Values, body any, token string, h *http.Client) ([]byte, error) {
	u := c.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Api-Version", "alpha")
	req.Header.Set("User-Agent", userAgent)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := h.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &APIError{Status: resp.StatusCode, Method: method, Path: path, Body: string(raw)}
	}
	return raw, nil
}
