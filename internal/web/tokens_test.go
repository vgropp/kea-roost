package web_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vgropp/kea-roost/internal/auth"
	"github.com/vgropp/kea-roost/internal/web"
)

// withToken sends a request like a program: with a token and without a session.
func withToken(t *testing.T, srv *httptest.Server, method, path, header string, cookies ...*http.Cookie) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", header)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

func newToken(t *testing.T, srv *httptest.Server, name, scope string) string {
	t.Helper()
	res, body := do(t, srv, "POST", "/api/tokens", fmt.Sprintf(`{"name":%q,"scope":%q}`, name, scope), true)
	var out struct{ Token string }
	if err := json.Unmarshal([]byte(body), &out); res.StatusCode != http.StatusOK || err != nil || out.Token == "" {
		t.Fatalf("create token: %d %s", res.StatusCode, body)
	}
	return out.Token
}

// dashboardServer runs the manager with an openwrt-ap-dashboard that has one client.
func dashboardServer(t *testing.T) (*httptest.Server, *int) {
	t.Helper()
	_, mgr := managerFor(t)
	kicked := 0
	dashboard := newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			kicked++
			w.WriteHeader(http.StatusNoContent)
			return
		}
		fmt.Fprintf(w, `[{"mac":"AA:BB:CC:00:00:03","name":"attic","iface":"home","last_seen":%q,"device_info":{"ipaddrs":["192.0.2.12"]}}]`, time.Now().Format(time.RFC3339))
	}))
	mgr.SetAPDashboard(dashboard.URL)
	mgr.SetAPDashboardToken("0123456789abcdef")
	return newServer(t, web.New(mgr, testAuth(t, login), "")), &kicked
}

const disconnectPath = "/api/wifi/aa:bb:cc:00:00:03/disconnect"

// A token opens the routes of its scope and no other, new ones included.
func TestTokensOpenOnlyTheirRoutes(t *testing.T) {
	srv, _ := dashboardServer(t)
	read, disconnect := "Bearer "+newToken(t, srv, "reader", "read"), "Bearer "+newToken(t, srv, "ha", "disconnect")
	allowed := map[string]bool{"GET /api/meta": true, "GET /api/dashboard": true, "GET /api/dhcp6/leases": true, "GET /api/devices": true, "GET /api/leases": true}
	source, err := os.ReadFile("web.go")
	if err != nil {
		t.Fatal(err)
	}
	fill := strings.NewReplacer("{mac}", "aa:bb:cc:00:00:03", "{subnet}", "1", "{type}", "hw-address", "{id}", "x", "{ip}", "192.0.2.10", "{name}", "x", "{action}", "sync")
	for _, m := range routePattern.FindAllStringSubmatch(string(source), -1) {
		route := m[1] + " " + m[2]
		for token, mayRun := range map[string]bool{read: allowed[route], disconnect: allowed[route] || route == disconnectRoute} {
			status, body := withToken(t, srv, m[1], fill.Replace(m[2]), token)
			// without a DHCPv6 server its leases are not found, for everybody
			ran := status/100 == 2 || route == "GET /api/dhcp6/leases" && status == http.StatusNotFound
			if ran != mayRun || !mayRun && status != http.StatusForbidden {
				t.Errorf("%s: %d %s, allowed %v", route, status, body, mayRun)
			}
		}
	}
	for _, path := range []string{"/", "/app.js", "/api/", "/api/nothing", "/api/devices/"} {
		if status, _ := withToken(t, srv, "GET", path, disconnect); status != http.StatusForbidden {
			t.Errorf("GET %s: %d", path, status)
		}
	}
}

// A token sees how the servers are, a session also how they are configured.
func TestTokenDashboardHasNoConfiguration(t *testing.T) {
	srv, _ := dashboardServer(t)
	secrets := []string{`"options"`, `"boot"`, `"inheritedBoot"`, `"additionalClasses"`, `"dnsServers"`, `"gateways"`, `"pools"`, `"url"`, `"error"`, `"recentLeases"`}
	_, full := do(t, srv, "GET", "/api/dashboard", "", true)
	status, body := withToken(t, srv, "GET", "/api/dashboard", "Bearer "+newToken(t, srv, "ha", "disconnect"))
	if status != http.StatusOK {
		t.Fatalf("%d %s", status, body)
	}
	for _, field := range secrets {
		if strings.Contains(body, field) {
			t.Errorf("a token sees %s", field)
		}
	}
	for _, field := range []string{`"options"`, `"url"`, `"recentLeases"`} {
		if !strings.Contains(full, field) {
			t.Errorf("a session does not see %s", field)
		}
	}
	type usage struct {
		Subnet   string
		Total    *int64
		Assigned *int64
		Percent  *float64
	}
	var want, got struct {
		Server struct {
			Name, Version string
			Reachable     bool
			Uptime        int64
		}
		ActiveLeases *int
		Subnets      []usage
		Warnings     []struct{ Severity, Message string }
	}
	if err := errors.Join(json.Unmarshal([]byte(full), &want), json.Unmarshal([]byte(body), &got)); err != nil {
		t.Fatal(err)
	}
	if len(got.Subnets) == 0 || !got.Server.Reachable || !reflect.DeepEqual(want, got) {
		t.Errorf("token %+v, session %+v", got, want)
	}
}

// Another spelling of a path leads to a redirect, whose target is checked again.
func TestTokenCannotBypassRoutesByPath(t *testing.T) {
	srv, _ := dashboardServer(t)
	token := "Bearer " + newToken(t, srv, "ha", "disconnect")
	for _, path := range []string{"/api//users", "/api/devices/../users", "/api/devices/%2e%2e/users", "/api/wifi/x%2f..%2f..%2fusers/disconnect"} {
		if status, body := withToken(t, srv, "GET", path, token); status/100 == 2 {
			t.Errorf("GET %s: %d %s", path, status, body)
		}
	}
}

func TestInvalidTokenIsRefusedEvenWithASession(t *testing.T) {
	srv, _ := dashboardServer(t)
	session := sessionFor(t, srv.URL, "admin", adminPassword)
	read := newToken(t, srv, "reader", "read")
	for _, header := range []string{"Bearer kr_", "Bearer kr_wrong", "bearer " + read + "x"} {
		for _, path := range []string{"/api/devices", "/api/session"} {
			if status, _ := withToken(t, srv, "GET", path, header, session); status != http.StatusUnauthorized {
				t.Errorf("%q on %s: %d", header, path, status)
			}
		}
	}
	// the session does not add to what the token may do
	if status, _ := withToken(t, srv, "GET", "/api/users", "Bearer "+read, session); status != http.StatusForbidden {
		t.Errorf("users with a session next to the token: %d", status)
	}
	// the login of a proxy in front is no token: the session counts, or its absence
	for _, header := range []string{"Basic eDp5", "Bearer", "Bearer eyJhbGciOi.of.proxy"} {
		if status, _ := withToken(t, srv, "GET", "/api/users", header, session); status != http.StatusOK {
			t.Errorf("session with %q: %d", header, status)
		}
		if status, _ := withToken(t, srv, "GET", "/api/devices", header); status != http.StatusUnauthorized {
			t.Errorf("only %q: %d", header, status)
		}
	}
}

func TestDisconnectNeedsAdminOrScope(t *testing.T) {
	srv, kicked := dashboardServer(t)
	viewer, admin := browserClient(t), browserClient(t)
	call(t, viewer, srv, "POST", "/api/login", loginBody("viewer", viewerPassword))
	call(t, admin, srv, "POST", "/api/login", loginBody("admin", adminPassword))
	if res, _ := call(t, viewer, srv, "POST", disconnectPath, ""); res.StatusCode != http.StatusForbidden || *kicked != 0 {
		t.Errorf("viewer: %d", res.StatusCode)
	}
	if res, body := call(t, admin, srv, "POST", disconnectPath, ""); res.StatusCode != http.StatusNoContent || *kicked != 1 {
		t.Errorf("admin: %d %s", res.StatusCode, body)
	}
	token := "Bearer " + newToken(t, srv, "ha", "disconnect")
	if status, body := withToken(t, srv, "POST", disconnectPath, token); status != http.StatusNoContent || *kicked != 2 {
		t.Errorf("token: %d %s", status, body)
	}
	if status, _ := withToken(t, srv, "POST", "/api/wifi/aa:bb:cc:00:00:99/disconnect", token); status != http.StatusNotFound {
		t.Errorf("unknown client: %d", status)
	}
	if _, body := do(t, srv, "GET", "/api/audit", "", true); !strings.Contains(body, `"user":"token:ha","action":"wifi-disconnect"`) {
		t.Errorf("audit: %s", body)
	}
	for who, want := range map[string]bool{"admin": true, "viewer": false} {
		c := map[string]*http.Client{"admin": admin, "viewer": viewer}[who]
		if _, body := call(t, c, srv, "GET", "/api/meta", ""); strings.Contains(body, `"disconnect":true`) != want {
			t.Errorf("meta of %s: %s", who, body)
		}
	}
}

func TestManageTokens(t *testing.T) {
	srv, _ := dashboardServer(t)
	secret := newToken(t, srv, "ha", "read")
	for body, want := range map[string]int{
		`{"name":"HA","scope":"read"}`:   http.StatusConflict,
		`{"name":"a b","scope":"read"}`:  http.StatusUnprocessableEntity,
		`{"name":"new","scope":"admin"}`: http.StatusUnprocessableEntity,
		`{`:                              http.StatusBadRequest,
	} {
		if res, text := do(t, srv, "POST", "/api/tokens", body, true); res.StatusCode != want {
			t.Errorf("%s: %d %s", body, res.StatusCode, text)
		}
	}
	if _, body := do(t, srv, "GET", "/api/tokens", "", true); !strings.Contains(body, `"name":"ha"`) || strings.Contains(body, "hash") || strings.Contains(body, secret) {
		t.Errorf("list: %s", body)
	}
	if res, _ := do(t, srv, "DELETE", "/api/tokens/nobody", "", true); res.StatusCode != http.StatusNotFound {
		t.Errorf("delete unknown: %d", res.StatusCode)
	}
	if res, _ := do(t, srv, "DELETE", "/api/tokens/ha", "", true); res.StatusCode != http.StatusNoContent {
		t.Errorf("delete: %d", res.StatusCode)
	}
	if status, _ := withToken(t, srv, "GET", "/api/devices", "Bearer "+secret); status != http.StatusUnauthorized {
		t.Errorf("deleted token: %d", status)
	}
}

func TestTokenThatCannotBeSavedIsNoInvalidInput(t *testing.T) {
	_, mgr := managerFor(t)
	a := testAuth(t, login)
	var err error
	if a.Tokens, err = auth.LoadTokens(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatal(err)
	}
	srv := newServer(t, web.New(mgr, a, ""))
	if res, body := do(t, srv, "POST", "/api/tokens", `{"name":"ha","scope":"read"}`, true); res.StatusCode < 500 {
		t.Errorf("got %d %s", res.StatusCode, body)
	}
}
