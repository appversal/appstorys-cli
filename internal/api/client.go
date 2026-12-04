package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"golang.org/x/oauth2"
)

// DeviceLogin runs the RFC 8628 device-code flow: it asks for a code,
// hands it to prompt (which tells the developer where to approve it),
// then polls until they approve, deny, or the code expires.
func DeviceLogin(ctx context.Context, e Endpoints, prompt func(*oauth2.DeviceAuthResponse)) (*oauth2.Token, error) {
	cfg := e.oauth()
	da, err := cfg.DeviceAuth(ctx)
	if err != nil {
		return nil, fmt.Errorf("starting login: %w", err)
	}
	prompt(da)
	tok, err := cfg.DeviceAccessToken(ctx, da)
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.ErrorCode == "access_denied" {
			return nil, errors.New("login was denied in the browser")
		}
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &re) && re.ErrorCode == "expired_token") {
			return nil, errors.New("the login code expired before it was approved; run link again")
		}
		return nil, fmt.Errorf("finishing login: %w", err)
	}
	return tok, nil
}

// DefaultRetryWait is the first retry delay; tests shorten it.
var DefaultRetryWait = time.Second

// Client calls the backend with the CLI token, refreshing it when it
// expires and saving the refreshed token back to the store.
type Client struct {
	e    Endpoints
	http *http.Client
	// Retries is how many times a failed request is retried on a network
	// error or 5xx. Backoff doubles from RetryWait.
	Retries   int
	RetryWait time.Duration
}

// NewClient builds a client from a stored token.
func NewClient(ctx context.Context, e Endpoints, store *TokenStore) (*Client, error) {
	tok, err := store.Load()
	if err != nil {
		return nil, err
	}
	src := &savingSource{
		inner: e.oauth().TokenSource(ctx, tok),
		store: store,
		last:  tok.AccessToken,
	}
	return &Client{
		e:         e,
		http:      oauth2.NewClient(ctx, oauth2.ReuseTokenSource(tok, src)),
		Retries:   2,
		RetryWait: DefaultRetryWait,
	}, nil
}

// savingSource persists a token whenever the refresh produced a new one,
// so the next run doesn't start from an expired access token.
type savingSource struct {
	inner oauth2.TokenSource
	store *TokenStore
	last  string
}

func (s *savingSource) Token() (*oauth2.Token, error) {
	tok, err := s.inner.Token()
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) {
			return nil, fmt.Errorf("%w (%s)", ErrLoginExpired, re.ErrorCode)
		}
		return nil, err
	}
	if tok.AccessToken != s.last {
		s.last = tok.AccessToken
		_, _ = s.store.Save(tok) // best effort: a failed save only costs a refresh next run
	}
	return tok, nil
}

// ErrLoginExpired means the stored login can't be refreshed any more.
var ErrLoginExpired = errors.New("the CLI login has expired or was revoked; run `appstorys-cli link` again")

// Identity is who the token belongs to. One account has exactly one app.
type Identity struct {
	AppID   string `json:"app_id"`
	AppName string `json:"app_name"`
}

// WhoAmI returns the app the token belongs to.
func (c *Client) WhoAmI(ctx context.Context) (Identity, error) {
	var id Identity
	err := c.do(ctx, http.MethodGet, pathWhoAmI, nil, nil, &id)
	if err == nil && id.AppID == "" {
		err = errors.New("whoami returned no app_id")
	}
	return id, err
}

// PushResult is the backend's answer to a report upload.
type PushResult struct {
	ID           string `json:"id"`
	DashboardURL string `json:"dashboard_url"`
}

// PushReport uploads one integration report. idempotencyKey makes a
// retried upload of the same report a no-op on the backend.
func (c *Client) PushReport(ctx context.Context, body []byte, idempotencyKey string) (PushResult, error) {
	var res PushResult
	err := c.do(ctx, http.MethodPost, pathIntegrationReports, body,
		map[string]string{"Idempotency-Key": idempotencyKey}, &res)
	return res, err
}

// HTTPError is a non-2xx answer.
type HTTPError struct {
	Status int
	Body   string
}

func (e *HTTPError) Error() string {
	if e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden {
		return fmt.Sprintf("the backend refused the CLI login (HTTP %d); run `appstorys-cli link` again", e.Status)
	}
	return fmt.Sprintf("HTTP %d: %s", e.Status, e.Body)
}

func (c *Client) do(ctx context.Context, method, path string, body []byte, headers map[string]string, out any) error {
	wait := c.RetryWait
	var lastErr error
	for attempt := 0; attempt <= c.Retries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			wait *= 2
		}
		retry, err := c.once(ctx, method, path, body, headers, out)
		if err == nil || !retry {
			return err
		}
		lastErr = err
	}
	return lastErr
}

func (c *Client) once(ctx context.Context, method, path string, body []byte, headers map[string]string, out any) (retry bool, err error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.e.APIURL+path, rd)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// A refresh failure is final; anything else on the wire is worth a retry.
		return !errors.Is(err, ErrLoginExpired), err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		herr := &HTTPError{Status: resp.StatusCode, Body: truncate(string(data), 300)}
		return resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests, herr
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return false, fmt.Errorf("unexpected response from %s: %w", path, err)
		}
	}
	return false, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
