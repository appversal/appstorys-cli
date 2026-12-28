package api

import (
	"context"
	"encoding/json"
	"net/http"
)

// APIKey is one SDK API key. Token is only set on the answer to
// CreateAPIKey: the backend returns the secret once and keeps only its
// hash, so a list row never carries it. The rows are the same ApiKey
// records the dashboard's API keys page shows, scoped to the user the
// CLI login belongs to.
type APIKey struct {
	ID         string   `json:"id"`
	KeyID      string   `json:"key_id"`
	Name       string   `json:"name"`
	Scopes     []string `json:"scopes"`
	CreatedAt  string   `json:"created_at"`
	LastUsedAt *string  `json:"last_used_at"`
	ExpiresAt  *string  `json:"expires_at"`
	RevokedAt  *string  `json:"revoked_at"`
	IsActive   bool     `json:"is_active"`
	Token      string   `json:"token,omitempty"`
}

// CreateAPIKey mints an SDK API key named name. scopes and expiresAt
// (RFC 3339) are optional; empty strings send neither.
//
// The request is sent ONCE, not through the retrying Client.do: a mint is
// not idempotent, so a retry after the key committed would mint a second
// key and the first key's token would be lost (only its hash is kept, and
// only this response ever carries the secret).
func (c *Client) CreateAPIKey(ctx context.Context, name string, scopes []string, expiresAt string) (APIKey, error) {
	body := map[string]any{"name": name}
	if len(scopes) > 0 {
		body["scopes"] = scopes
	}
	if expiresAt != "" {
		body["expires_at"] = expiresAt
	}
	b, err := json.Marshal(body)
	if err != nil {
		return APIKey{}, err
	}
	var key APIKey
	_, err = c.once(ctx, http.MethodPost, pathAPIKeys, b, nil, &key)
	return key, err
}

// ListAPIKeys returns the account's keys, newest first.
func (c *Client) ListAPIKeys(ctx context.Context) ([]APIKey, error) {
	keys := []APIKey{}
	err := c.do(ctx, http.MethodGet, pathAPIKeys, nil, nil, &keys)
	return keys, err
}

// RevokeAPIKey revokes one key by its id. The backend answers with the
// key, its revoked_at set.
func (c *Client) RevokeAPIKey(ctx context.Context, id string) (APIKey, error) {
	var key APIKey
	err := c.do(ctx, http.MethodPost, pathAPIKeys+id+"/revoke/", nil, nil, &key)
	return key, err
}

// ResolveAPIKeyID maps what the developer typed — the key's id or the
// key_id shown in a `token list` row — to the id the revoke route takes.
func ResolveAPIKeyID(keys []APIKey, ref string) (string, bool) {
	for _, k := range keys {
		if ref != "" && (ref == k.ID || ref == k.KeyID) {
			return k.ID, true
		}
	}
	return "", false
}
