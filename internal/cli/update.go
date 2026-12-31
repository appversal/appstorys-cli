package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/appversal/appstorys-cli/internal/update"
)

// updateTimeout is the most a command waits for the update check. The check
// starts with the command and goes over the network once a day.
const updateTimeout = 1500 * time.Millisecond

// startUpdateCheck looks for a newer release while the command runs. The
// function it returns waits for the answer: one sentence that names the new
// version and how to get it, or "".
func startUpdateCheck(quiet bool) func() string {
	if quiet || !update.IsVersion(Version) || os.Getenv("CI") != "" || os.Getenv("APPSTORYS_CLI_NO_UPDATE_CHECK") != "" {
		return func() string { return "" }
	}
	current, checker := Version, update.New()
	found := make(chan string, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateTimeout)
		defer cancel()
		found <- checker.Latest(ctx)
	}()
	return sync.OnceValue(func() string {
		latest := <-found
		if !update.Newer(latest, current) {
			return ""
		}
		exe, _ := os.Executable()
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		return fmt.Sprintf("Update available: appstorys-cli %s (this is %s). To update: %s", latest, current, update.Command(runtime.GOOS, exe))
	})
}
