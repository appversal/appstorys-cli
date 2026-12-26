package cli

import (
	"strings"
	"testing"
)

const (
	logAuthOK   = "Authentication successful — account 00000000-0000-0000-0000-000000000000 (client_id_src=key_id, 238ms)"
	logAuthing  = "Authenticating with AppStorys (v3, key FAKEKEY-not-real-000000000000, client_id=0000000000000000 src=key_id)..."
	logFailed   = "Failed to initialize AppStorys SDK: The operation couldn’t be completed. (AppStorys_iOS.KeychainError error 0.)"
	logComplete = "SDK auto-initialization complete"
	logEmptyKey = "AppStorys.initialize was given an empty API key"
)

func TestJudgeRun(t *testing.T) {
	for name, tc := range map[string]struct {
		log     []string
		stopped bool
		want    runState
		reason  string
		screens string
	}{
		"authenticated":              {[]string{logAuthing, logAuthOK, "S3 returned 403", logComplete, " Tracking screen (V2): Home", " Tracking screen (V2): Home", " Tracking screen (V2): Cart"}, false, runOK, "", "Home,Cart"},
		"nothing in the log":         {nil, false, runUnknown, "wrote nothing", ""},
		"complete isn't success":     {[]string{logAuthing, logComplete}, false, runUnknown, "didn't say", ""},
		"init failed":                {[]string{logAuthing, logFailed, logComplete}, false, runFailed, "KeychainError error 0", ""},
		"an empty key":               {[]string{logEmptyKey}, false, runFailed, "empty API key", ""},
		"failed after it succeeded":  {[]string{logAuthOK, logFailed}, false, runFailed, "KeychainError", ""},
		"succeeded on another try":   {[]string{logFailed, logAuthOK}, false, runOK, "", ""},
		"the app stopped":            {[]string{logAuthOK}, true, runFailed, "stopped", ""},
		"stopped before any log":     {nil, true, runFailed, "stopped", ""},
		"a screen before it started": {[]string{"Transition complete - tracking screen: Home"}, false, runUnknown, "didn't say", ""},
		"success quoted in an error": {[]string{"Failed to initialize AppStorys SDK: no 'Authentication successful' in reply"}, false, runFailed, "", ""},
	} {
		r := judgeRun(tc.log, tc.stopped)
		if r.State != tc.want || !strings.Contains(r.Reason, tc.reason) || strings.Join(r.Screens, ",") != tc.screens {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// What the SDK or the server put in an error can hold the key or a token.
func TestRunErrorsHideSecrets(t *testing.T) {
	for _, secret := range []string{
		"FAKEKEY-not-real-000000000000", "eyJhbGciOiJI.eyJzdWIiOiIxMjM0.SflKxwRJSMeKKF2QT4", "abc123def456", "Sh0rtkey",
		"00000000-0000-0000-0000-000000000000",
	} {
		r := judgeRun([]string{"Failed to initialize AppStorys SDK: 401 for key " + secret + ", token=" + secret + "\nBearer " + secret}, false)
		for _, part := range strings.Split(secret, ".") {
			if strings.Contains(r.Reason, part) {
				t.Errorf("the reason shows %s: %s", secret, r.Reason)
			}
		}
		if !strings.Contains(r.Reason, "401") {
			t.Errorf("nothing left of the error: %s", r.Reason)
		}
	}
}

// The words around it stay: they say what to do.
func TestRunErrorsStayReadable(t *testing.T) {
	const said = "Failed to initialize AppStorys SDK: Invalid API key. The apstr_live_… key is missing, revoked or expired — check the key passed to AppStorys.initialize"
	if r := judgeRun([]string{said}, false); r.Reason != said {
		t.Errorf("%s", r.Reason)
	}
}

func TestBuildLogHidesTheKey(t *testing.T) {
	log := "    export APPSTORYS_API_TOKEN\\=FAKEKEY-1\n    APPSTORYS_API_TOKEN = FAKEKEY-2\n-DX=1 APPSTORYS_API_TOKEN=\"FAKEKEY 3\" y\nerror: x"
	got := hideKey(log)
	if strings.Contains(got, "FAKEKEY") || !strings.Contains(got, "error: x") || strings.Count(got, "APPSTORYS_API_TOKEN") != 3 {
		t.Errorf("%s", got)
	}
}
