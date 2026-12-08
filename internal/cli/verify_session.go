package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/appversal/appstorys-cli/internal/api"
)

// verifySession lets several verify runs (an agent's one-shot snapshots)
// share one baseline: captures are judged against the dashboard as it
// was when screen capture was turned on, not as it was at each call. It
// lives in the user's cache directory, never in the repo, and is removed
// when verify turns screen capture off.
type verifySession struct {
	AppID     string            `json:"appId"`
	UserID    string            `json:"userId"`
	StartedAt time.Time         `json:"startedAt"`
	Images    map[string]string `json:"images"` // screen key -> image at start
}

// verifySessionDir is overridden in tests.
var verifySessionDir = func() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "appstorys-cli")
}

func verifySessionPath(appID string) string {
	return filepath.Join(verifySessionDir(), "verify-"+safeName(appID)+".json")
}

// loadVerifySession returns the open session for appID and userID, or nil.
func loadVerifySession(appID, userID string) *verifySession {
	data, err := os.ReadFile(verifySessionPath(appID))
	if err != nil {
		return nil
	}
	var s verifySession
	if json.Unmarshal(data, &s) != nil || s.AppID != appID || s.UserID != userID {
		return nil
	}
	return &s
}

func saveVerifySession(s verifySession) error {
	path := verifySessionPath(s.AppID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// endVerifySession removes the session. A leftover file only means the
// next session starts from an older baseline, so errors are ignored.
func endVerifySession(appID string) {
	_ = os.Remove(verifySessionPath(appID))
}

func safeName(s string) string {
	out := []rune{}
	for _, r := range s {
		if r == '-' || r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			out = append(out, r)
		} else {
			out = append(out, '_')
		}
	}
	return string(out)
}

func (s *verifySession) baseline() snapshot {
	b := snapshot{}
	for k, img := range s.Images {
		b[k] = api.Screen{Name: k, Image: img}
	}
	return b
}
