// Package update finds out whether a newer release of the CLI is out. It asks
// GitHub for the latest release's page and sends nothing about the user, the
// app or the installed version.
package update

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Variables, so that tests can stay off the network and the user's cache.
var (
	// URL redirects to the latest release's tag. Pre-releases are left out.
	URL      = "https://github.com/appversal/appstorys-cli/releases/latest"
	CacheDir = os.UserCacheDir
)

const (
	fresh = 24 * time.Hour // how long an answer is good for
	retry = time.Hour      // how long to wait after a failed check
)

// Checker looks up the latest release, at most once a day.
type Checker struct {
	URL       string
	CacheFile string // empty: ask every time
	Now       func() time.Time
}

// New is a Checker with the user's cache.
func New() Checker {
	c := Checker{URL: URL, Now: time.Now}
	if dir, err := CacheDir(); err == nil {
		c.CacheFile = filepath.Join(dir, "appstorys-cli", "latest.json")
	}
	return c
}

type cached struct {
	Latest  string    `json:"latest"`
	Checked time.Time `json:"checked"`
	Failed  bool      `json:"failed,omitempty"`
}

// Latest is the latest release's version, without the "v", or "" when it isn't
// known. A failure is never reported: the check must not get in the way.
func (c Checker) Latest(ctx context.Context) string {
	var known cached
	if data, err := os.ReadFile(c.CacheFile); err == nil {
		if json.Unmarshal(data, &known) != nil || !releaseRe.MatchString(known.Latest) {
			known.Latest = ""
		}
	}
	ttl := fresh
	if known.Failed {
		ttl = retry
	}
	// A time in the future (the clock was changed) doesn't count.
	if age := c.Now().Sub(known.Checked); age >= 0 && age < ttl {
		return known.Latest
	}
	latest := c.fetch(ctx)
	known.Checked, known.Failed = c.Now(), latest == ""
	if latest != "" {
		known.Latest = latest
	}
	c.save(known)
	return known.Latest
}

func (c Checker) fetch(ctx context.Context) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.URL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "appstorys-cli")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	resp.Body.Close()
	to, err := resp.Location()
	if err != nil || path.Base(path.Dir(to.Path)) != "tag" {
		return ""
	}
	tag := path.Base(to.Path)
	if !releaseRe.MatchString(tag) {
		return ""
	}
	return strings.TrimPrefix(tag, "v")
}

// save replaces the cache in one step, since commands can run side by side.
func (c Checker) save(v cached) {
	data, err := json.Marshal(v)
	if c.CacheFile == "" || err != nil {
		return
	}
	dir := filepath.Dir(c.CacheFile)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "latest-*")
	if err != nil {
		return
	}
	_, err = tmp.Write(data)
	if tmp.Close() != nil || err != nil || os.Rename(tmp.Name(), c.CacheFile) != nil {
		os.Remove(tmp.Name())
	}
}

var (
	releaseRe = regexp.MustCompile(`^v?(\d{1,6})\.(\d{1,6})\.(\d{1,6})$`)
	versionRe = regexp.MustCompile(`^v?(\d{1,6})\.(\d{1,6})\.(\d{1,6})(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
)

// IsVersion reports whether v is a version, not a build from source ("dev").
func IsVersion(v string) bool { return versionRe.MatchString(v) }

// Newer reports whether the release latest is newer than current. It is false
// when either isn't a version.
func Newer(latest, current string) bool {
	l, c := releaseRe.FindStringSubmatch(latest), versionRe.FindStringSubmatch(current)
	if l == nil || c == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		a, _ := strconv.Atoi(l[i])
		b, _ := strconv.Atoi(c[i])
		if a != b {
			return a > b
		}
	}
	return c[4] != "" // the release comes after its pre-releases
}

// Command is how the CLI at exe, with its links followed, is updated.
func Command(goos, exe string) string {
	p := strings.ToLower(strings.ReplaceAll(exe, `\`, "/"))
	switch {
	case strings.Contains(p, "/caskroom/"):
		return "brew upgrade --cask appstorys-cli"
	case strings.Contains(p, "/scoop/"):
		return "scoop update appstorys-cli"
	case goos == "darwin" || goos == "linux":
		return "curl -fsSL https://get.appstorys.com/install.sh | sh"
	default:
		return "download it from https://github.com/appversal/appstorys-cli/releases/latest"
	}
}
