package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

const keyringService = "appstorys-cli"

// ErrNotLoggedIn means no token is stored for this backend.
var ErrNotLoggedIn = errors.New("not linked: run `appstorys-cli link` first")

// TokenStore keeps the CLI token. It uses the OS keychain, and falls
// back to a 0600 file in the user's config directory only where no
// keychain is available (a headless Linux box without Secret Service).
type TokenStore struct {
	account string // which backend the token belongs to
	// FileDir overrides the fallback directory (tests).
	FileDir string
}

// NewTokenStore returns the store for the backend at authURL. Tokens for
// different backends (production, staging) never overwrite each other.
func NewTokenStore(authURL string) *TokenStore {
	return &TokenStore{account: authURL}
}

// Load returns the stored token, or ErrNotLoggedIn.
func (s *TokenStore) Load() (*oauth2.Token, error) {
	raw, err := keyring.Get(keyringService, s.account)
	switch {
	case err == nil:
	case errors.Is(err, keyring.ErrNotFound) || keyringUnavailable(err):
		raw, err = s.readFile()
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotLoggedIn
		}
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("reading the CLI token from the keychain: %w", err)
	}
	if raw == "" {
		return nil, ErrNotLoggedIn
	}
	var tok oauth2.Token
	if err := json.Unmarshal([]byte(raw), &tok); err != nil {
		return nil, fmt.Errorf("stored CLI token is unreadable (run `appstorys-cli link` again): %w", err)
	}
	return &tok, nil
}

// Save stores tok. usedFile reports whether the file fallback was used,
// so the caller can tell the developer.
func (s *TokenStore) Save(tok *oauth2.Token) (usedFile bool, err error) {
	raw, err := json.Marshal(tok)
	if err != nil {
		return false, err
	}
	err = keyring.Set(keyringService, s.account, string(raw))
	if err == nil {
		_ = os.Remove(s.filePath()) // a stale fallback must not shadow the keychain
		return false, nil
	}
	if !keyringUnavailable(err) {
		return false, fmt.Errorf("saving the CLI token to the keychain: %w", err)
	}
	path := s.filePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, raw, 0o600)
}

// Delete removes the token from the keychain and the fallback file.
func (s *TokenStore) Delete() error {
	err := keyring.Delete(keyringService, s.account)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) && !keyringUnavailable(err) {
		return err
	}
	if err := os.Remove(s.filePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *TokenStore) readFile() (string, error) {
	data, err := os.ReadFile(s.filePath())
	return string(data), err
}

func (s *TokenStore) filePath() string {
	dir := s.FileDir
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			base = os.TempDir()
		}
		dir = filepath.Join(base, "appstorys-cli")
	}
	sum := sha256.Sum256([]byte(s.account))
	return filepath.Join(dir, "token-"+hex.EncodeToString(sum[:6])+".json")
}

// keyringUnavailable reports whether err means "there is no keychain
// here" rather than "the keychain refused".
func keyringUnavailable(err error) bool {
	if errors.Is(err, keyring.ErrUnsupportedPlatform) {
		return true
	}
	// go-keyring surfaces a missing Secret Service as a D-Bus error.
	msg := err.Error()
	for _, sub := range []string{"org.freedesktop", "dbus", "DBUS_SESSION_BUS_ADDRESS"} {
		if strings.Contains(msg, sub) {
			return true
		}
	}
	return false
}
