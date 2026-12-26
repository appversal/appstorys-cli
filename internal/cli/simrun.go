package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/appversal/appstorys-cli/internal/project"
)

// runLimit is how long a run waits for the SDK to say how it started, and
// runSettle how long it goes on after that: for the screens, and for a failure
// that follows.
var runLimit, runSettle = 30 * time.Second, 3 * time.Second

const (
	sdkLogSubsystem = "com.appversal.appstorys"
	sdkFramework    = "AppStorys_iOS.framework"
	helperTarget    = "ios16.0-simulator"
)

// The SDK logs next to nothing unless its log level is raised, which is set in
// code. This library sets it. It is loaded into the one launch the CLI makes, so
// the app's source, project and build stay as they are.
const (
	helperSwift = `import AppStorys_iOS
@_cdecl("appstorys_cli_debug_logs") public func debugLogs() { AppStorysLogger.logLevel = .debug }
`
	helperC = `extern void appstorys_cli_debug_logs(void);
__attribute__((constructor)) static void start(void) { appstorys_cli_debug_logs(); }
`
)

// runIOSApp installs the app that build made on a simulator, launches it and
// reads the SDK's log. simulator is a name or UDID, or "" for one that is on.
func runIOSApp(root, simulator string, build buildResult) runResult {
	switch {
	case build.Skipped != "":
		return runResult{Skipped: true, Reason: build.Skipped}
	case !build.OK:
		return runResult{Skipped: true, Reason: "the app doesn't build"}
	}
	var r runResult
	unknown := func(format string, args ...any) runResult {
		r.State, r.Reason = runUnknown, fmt.Sprintf(format, args...)
		return r
	}
	app, err := builtApp(root, build)
	if err != nil {
		return unknown("%v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(app), sdkFramework)); err != nil {
		return unknown("the build has no %s in it, so the app doesn't use the SDK yet", sdkFramework)
	}
	helper, err := buildLogHelper(filepath.Dir(app), build.derived)
	if err != nil {
		return unknown("the library that turns the SDK's log on didn't build: %v", err)
	}
	device, err := pickSimulator(simulator)
	if err != nil {
		return unknown("%v", err)
	}
	r.Simulator = device.Name
	if device.State != "Booted" {
		if _, err := xcrun(3*time.Minute, nil, "simctl", "bootstatus", device.UDID, "-b"); err != nil {
			return unknown("the simulator didn't start: %v", err)
		}
		r.Booted = true
	}
	before := installedApps(device.UDID)
	if _, err := xcrun(3*time.Minute, nil, "simctl", "install", device.UDID, app); err != nil {
		return unknown("the app didn't install: %v", err)
	}
	bundle, err := installedBundle(before, installedApps(device.UDID), filepath.Base(app))
	if err != nil {
		return unknown("%v", err)
	}

	log, err := readSDKLog(device.UDID)
	if err != nil {
		return unknown("the simulator's log can't be read: %v", err)
	}
	defer log.stop()
	out, err := xcrun(time.Minute, []string{"SIMCTL_CHILD_DYLD_INSERT_LIBRARIES=" + helper}, "simctl", "launch", "--terminate-running-process", device.UDID, bundle)
	if err != nil {
		return unknown("the app didn't launch: %v", err)
	}
	// The key is in what the SDK logs at this level: it isn't left running so.
	defer func() { _, _ = xcrun(time.Minute, nil, "simctl", "terminate", device.UDID, bundle) }()
	pid, err := strconv.Atoi(strings.TrimSpace(out[strings.LastIndex(out, ":")+1:]))
	if err != nil {
		return unknown("the app was launched but the simulator didn't say as which process")
	}

	stopped := false
	deadline, settled := time.Now().Add(runLimit), time.Time{}
	for time.Now().Before(deadline) {
		if !alive(pid) {
			stopped = true
			time.Sleep(runSettle) // for the log to arrive
			break
		}
		if judgeRun(log.from(pid), false).State == runUnknown {
			settled = time.Time{}
		} else if settled.IsZero() {
			settled = time.Now().Add(runSettle)
			deadline = maxTime(deadline, settled)
		} else if time.Now().After(settled) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	messages := log.from(pid)
	got := judgeRun(messages, stopped)
	r.State, r.Reason, r.Screens = got.State, got.Reason, got.Screens
	if r.State == runUnknown && log.ended() {
		return unknown("the simulator's log stopped being read during the run")
	}
	return r
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// alive reports whether a process of the simulator, which is one of the Mac's,
// is running.
func alive(pid int) bool {
	p, err := os.FindProcess(pid)
	return err == nil && p.Signal(syscall.Signal(0)) == nil
}

// xcrun runs a developer tool. The error is what the tool said, made safe.
func xcrun(limit time.Duration, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "xcrun", args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.WaitDelay = time.Second
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", fmt.Errorf("it took more than %s", limit)
	}
	if err != nil {
		if said := hideSecrets(strings.TrimSpace(errOut.String())); said != "" {
			return "", fmt.Errorf("%s", said)
		}
		return "", err
	}
	return out.String(), nil
}

// builtApp is the app the build made for the simulator: with several, the one
// the project's app target makes.
func builtApp(root string, build buildResult) (string, error) {
	apps, _ := filepath.Glob(filepath.Join(build.derived, "Build", "Products", "*-iphonesimulator", "*.app"))
	if len(apps) > 1 {
		if rel, _, ok := iosPrimaryProject(root); ok {
			if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
				src := string(data)
				target, _ := project.PBXAppTargetID(src)
				ref, _ := project.PBXObjectAttr(src, target, "productReference")
				name, _ := project.PBXObjectAttr(src, ref, "path")
				if i := slices.IndexFunc(apps, func(a string) bool { return filepath.Base(a) == path.Base(name) }); i >= 0 {
					return apps[i], nil
				}
			}
		}
		return "", fmt.Errorf("the build made %d apps and the CLI can't tell which is yours", len(apps))
	}
	if len(apps) == 0 {
		return "", fmt.Errorf("the build made no app for the simulator")
	}
	return apps[0], nil
}

// buildLogHelper compiles the library against the SDK in products and returns
// its path, in the CLI's own cache.
func buildLogHelper(products, derived string) (string, error) {
	dir := filepath.Join(derived, "appstorys-cli-run")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	swift, c := filepath.Join(dir, "level.swift"), filepath.Join(dir, "start.c")
	object, lib := filepath.Join(dir, "start.o"), filepath.Join(dir, "appstorys-log.dylib")
	for f, body := range map[string]string{swift: helperSwift, c: helperC} {
		if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
			return "", err
		}
	}
	arch := "arm64"
	if runtime.GOARCH == "amd64" {
		arch = "x86_64"
	}
	target := arch + "-apple-" + helperTarget
	sdk, err := xcrun(time.Minute, nil, "--sdk", "iphonesimulator", "--show-sdk-path")
	if err != nil {
		return "", err
	}
	sdk = strings.TrimSpace(sdk)
	for _, args := range [][]string{
		{"clang", "-target", target, "-isysroot", sdk, "-c", c, "-o", object},
		{"swiftc", "-target", target, "-sdk", sdk, "-F", products, "-framework", "AppStorys_iOS", "-parse-as-library",
			"-emit-library", swift, object, "-Xlinker", "-rpath", "-Xlinker", "@executable_path/Frameworks", "-o", lib},
		{"codesign", "-s", "-", "-f", lib},
	} {
		if _, err := xcrun(2*time.Minute, nil, args...); err != nil {
			return "", fmt.Errorf("%s: %w", args[0], err)
		}
	}
	return lib, nil
}

type simulatorDevice struct {
	Name, UDID, State string
	IsAvailable       bool
}

var iosRuntime = regexp.MustCompile(`SimRuntime\.iOS-(\d+)-(\d+)`)

// pickSimulator is the simulator called want; without one, an iPhone that is on,
// else the first of the newest iOS.
func pickSimulator(want string) (simulatorDevice, error) {
	var none simulatorDevice
	out, err := xcrun(time.Minute, nil, "simctl", "list", "devices", "available", "-j")
	if err != nil {
		return none, fmt.Errorf("the simulators can't be listed: %w", err)
	}
	var listed struct {
		Devices map[string][]simulatorDevice `json:"devices"`
	}
	if err := json.Unmarshal([]byte(out), &listed); err != nil {
		return none, fmt.Errorf("the list of simulators can't be read")
	}
	version := func(runtime string) int {
		m := iosRuntime.FindStringSubmatch(runtime)
		if m == nil {
			return -1
		}
		major, _ := strconv.Atoi(m[1])
		minor, _ := strconv.Atoi(m[2])
		return major*1000 + minor
	}
	var runtimes []string
	for r := range listed.Devices {
		if version(r) >= 0 {
			runtimes = append(runtimes, r)
		}
	}
	slices.SortFunc(runtimes, func(a, b string) int { return version(b) - version(a) })
	var found []simulatorDevice
	for _, r := range runtimes {
		for _, d := range listed.Devices[r] {
			if want == "" && strings.HasPrefix(d.Name, "iPhone") || want != "" && (strings.EqualFold(d.Name, want) || strings.EqualFold(d.UDID, want)) {
				found = append(found, d)
			}
		}
	}
	if i := slices.IndexFunc(found, func(d simulatorDevice) bool { return d.State == "Booted" }); i >= 0 {
		return found[i], nil
	}
	switch {
	case len(found) > 0:
		return found[0], nil
	case want != "":
		return none, fmt.Errorf("there is no iOS simulator called %q (`xcrun simctl list devices available` lists them)", want)
	}
	return none, fmt.Errorf("there is no iPhone simulator; add one in Xcode (Window > Devices and Simulators)")
}

// installedApps maps the bundle ids on a simulator to where each app is.
func installedApps(udid string) map[string]string {
	out, err := xcrun(time.Minute, nil, "simctl", "listapps", udid)
	if err != nil {
		return nil
	}
	cmd := exec.Command("plutil", "-convert", "json", "-o", "-", "-")
	cmd.Stdin = strings.NewReader(out)
	data, err := cmd.Output()
	if err != nil {
		return nil
	}
	var apps map[string]struct{ Path string }
	if json.Unmarshal(data, &apps) != nil {
		return nil
	}
	paths := map[string]string{}
	for id, a := range apps {
		paths[id] = a.Path
	}
	return paths
}

// installedBundle is the bundle id of the app just installed as name: the one
// that is new, or at a new place. The app's Info.plist would say, but it can hold
// the key and the CLI doesn't open it.
func installedBundle(before, after map[string]string, name string) (string, error) {
	var all, moved []string
	for id, p := range after {
		if path.Base(strings.TrimSuffix(p, "/")) == name {
			all = append(all, id)
			if before[id] != p {
				moved = append(moved, id)
			}
		}
	}
	switch {
	case len(moved) == 1:
		return moved[0], nil
	case len(all) == 1:
		return all[0], nil
	}
	return "", fmt.Errorf("the app was installed but the CLI can't tell which of the simulator's apps it is")
}

// sdkLog reads what the SDK logs on a simulator, by the process that logged it.
type sdkLog struct {
	cmd      *exec.Cmd
	mu       sync.Mutex
	messages map[int][]string
	done     chan struct{}
}

// readSDKLog starts reading and returns once the reader says it is listening:
// what the app logs as it starts is what matters, so an app launched before that
// would look silent.
func readSDKLog(udid string) (*sdkLog, error) {
	l := &sdkLog{messages: map[int][]string{}, done: make(chan struct{})}
	l.cmd = exec.Command("xcrun", "simctl", "spawn", udid, "log", "stream", "--level", "debug", "--style", "ndjson",
		"--predicate", `subsystem == "`+sdkLogSubsystem+`"`)
	out, err := l.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := l.cmd.Start(); err != nil {
		return nil, err
	}
	listening := make(chan struct{})
	go func() {
		defer close(l.done)
		lines := bufio.NewReader(out)
		for first := true; ; first = false {
			line, err := lines.ReadString('\n')
			if err != nil {
				return
			}
			if first {
				close(listening)
			}
			var entry struct {
				ProcessID    int    `json:"processID"`
				EventMessage string `json:"eventMessage"`
			}
			if json.Unmarshal([]byte(line), &entry) == nil && entry.EventMessage != "" {
				l.mu.Lock()
				l.messages[entry.ProcessID] = append(l.messages[entry.ProcessID], entry.EventMessage)
				l.mu.Unlock()
			}
		}
	}()
	select {
	case <-listening:
		return l, nil
	case <-l.done:
		_ = l.cmd.Wait()
		return nil, fmt.Errorf("the reader ended at once")
	case <-time.After(20 * time.Second):
		l.stop()
		return nil, fmt.Errorf("the reader didn't start")
	}
}

func (l *sdkLog) from(pid int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.messages[pid])
}

func (l *sdkLog) ended() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

func (l *sdkLog) stop() {
	_ = l.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-l.done:
	case <-time.After(2 * time.Second):
		_ = l.cmd.Process.Kill()
	}
	_ = l.cmd.Wait()
}
