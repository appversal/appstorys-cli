package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// Endpoints `verify` drives. They are the CLI-namespaced aliases of the
// dashboard's test-user / screen-capture views (asb cli/urls.py): the CLI
// uses the /api/v1/cli/ paths so the edge can bypass bot checks for the CLI
// without exempting the dashboard's own routes.
const (
	pathListScreens          = "/api/v1/cli/list-screens/"
	pathListTestUsers        = "/api/v1/cli/list-test-users/"
	pathAddTestUsers         = "/api/v1/cli/add-test-users/"
	pathEnableScreenCapture  = "/api/v1/cli/enable-screen-capture/"
	pathDisableScreenCapture = "/api/v1/cli/disable-screen-capture/"
)

// Screen is one screen on the dashboard. Image changes on every capture
// (the backend has no timestamps), so a changed Image means "captured
// again".
type Screen struct {
	ID    json.Number `json:"screen_id"`
	Name  string      `json:"screen_name"`
	Image string      `json:"image"`
}

// ListScreens returns the app's screens.
func (c *Client) ListScreens(ctx context.Context) ([]Screen, error) {
	var res struct {
		ScreenList []Screen `json:"screenList"`
	}
	err := c.do(ctx, http.MethodGet, pathListScreens, nil, nil, &res)
	return res.ScreenList, err
}

// TestUser is a user the SDK treats as a tester (and can show the capture
// button to). ID is the app's own user id.
type TestUser struct {
	ID                   FlexString `json:"id"`
	Name                 string     `json:"name"`
	ScreenCaptureEnabled bool       `json:"screen_capture_enabled"`
}

// ListTestUsers returns the account's test users.
func (c *Client) ListTestUsers(ctx context.Context) ([]TestUser, error) {
	var res struct {
		TestUsers []TestUser `json:"test_users"`
	}
	err := c.do(ctx, http.MethodGet, pathListTestUsers, nil, nil, &res)
	return res.TestUsers, err
}

// AddTestUser makes userID a test user.
func (c *Client) AddTestUser(ctx context.Context, userID, name string) error {
	body, _ := json.Marshal(map[string]any{"user_data": []map[string]string{{"user_id": userID, "name": name}}})
	return c.do(ctx, http.MethodPost, pathAddTestUsers, body, nil, nil)
}

// SetScreenCapture shows (or hides) the SDK's "Capture screen" button for
// userID. The app picks the change up on its next screen navigation.
func (c *Client) SetScreenCapture(ctx context.Context, userID string, enabled bool) error {
	path := pathDisableScreenCapture
	if enabled {
		path = pathEnableScreenCapture
	}
	body, _ := json.Marshal(map[string]any{"user_ids": []string{userID}})
	// 200 {"success": ...} when every user changed; 207 {"warning", "updated",
	// "expected"} when only some did. With one user, a 207 means it didn't.
	var res struct {
		Warning  string `json:"warning"`
		Updated  int    `json:"updated"`
		Expected int    `json:"expected"`
	}
	if err := c.do(ctx, http.MethodPost, path, body, nil, &res); err != nil {
		return err
	}
	if res.Warning != "" && res.Updated < res.Expected {
		return fmt.Errorf("the backend didn't update test user %s: %s", userID, res.Warning)
	}
	return nil
}

// FlexString accepts a JSON string or number, since user ids can be either.
type FlexString string

func (f *FlexString) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = FlexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = FlexString(n.String())
	return nil
}
