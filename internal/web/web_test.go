package web_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vgropp/kea-roost/internal/auth"
	"github.com/vgropp/kea-roost/internal/kea"
	"github.com/vgropp/kea-roost/internal/keatest"
	"github.com/vgropp/kea-roost/internal/manager"
	"github.com/vgropp/kea-roost/internal/web"
)

const payload = `{"subnetId":1,"identifierType":"hw-address","identifier":"aa:bb:cc:00:00:01","ipAddress":"192.0.2.10","hostname":"nas"}`

const (
	adminPassword  = "admin passphrase"
	viewerPassword = "viewer passphrase"
	usersFile      = "users.json" // as in package auth
)

// accountsFile is the users file with an admin and a viewer. It is made once, as
// hashing the passwords is slow on purpose.
var accountsFile = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "accounts")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	users, err := auth.LoadUsers(dir)
	if err != nil {
		return nil, err
	}
	if err := users.Add("admin", auth.RoleAdmin, adminPassword, time.Now()); err != nil {
		return nil, err
	}
	if err := users.Add("viewer", auth.RoleViewer, viewerPassword, time.Now()); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, usersFile))
})

// testAuth has an admin and a viewer account. A SetupCode leaves the accounts empty,
// for the onboarding.
func testAuth(t *testing.T, a web.Auth) web.Auth {
	t.Helper()
	if a.Users != nil {
		return a
	}
	dir := t.TempDir()
	if a.SetupCode == "" {
		accounts, err := accountsFile()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, usersFile), accounts, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	users, err := auth.LoadUsers(dir)
	if err != nil {
		t.Fatal(err)
	}
	a.Users = users
	if a.Tokens, err = auth.LoadTokens(dir); err != nil {
		t.Fatal(err)
	}
	return a
}

// cookies keeps the session of a server while the test that logged in runs. A
// later test can get a server on the same port, which must not inherit it.
var (
	cookiesMu sync.Mutex
	cookies   = map[string]*http.Cookie{}
)

// sessionFor logs in once per server and account and returns the session cookie.
func sessionFor(t *testing.T, base, name, password string) *http.Cookie {
	t.Helper()
	cookiesMu.Lock()
	defer cookiesMu.Unlock()
	key := base + " " + name
	if c, ok := cookies[key]; ok {
		return c
	}
	body := fmt.Sprintf(`{"name":%q,"password":%q}`, name, password)
	res, err := http.Post(base+"/api/login", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	for _, c := range res.Cookies() {
		if c.Name == "kea_roost_session" {
			cookies[key] = c
			t.Cleanup(func() {
				cookiesMu.Lock()
				defer cookiesMu.Unlock()
				delete(cookies, key)
			})
			return c
		}
	}
	t.Fatalf("login as %s failed: %d", name, res.StatusCode)
	return nil
}

func addSession(t *testing.T, base string, req *http.Request) {
	t.Helper()
	req.AddCookie(sessionFor(t, base, "admin", adminPassword))
}

func setup(t *testing.T, a web.Auth) (*keatest.Server, *httptest.Server) {
	t.Helper()
	a = testAuth(t, a)
	fake := keatest.New()
	keaSrv := httptest.NewServer(fake)
	t.Cleanup(keaSrv.Close)
	client, err := kea.NewClient(kea.Options{URL: keaSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	store, err := manager.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(web.New(manager.New(client, store, "primary"), a, ""))
	t.Cleanup(srv.Close)
	return fake, srv
}

func do(t *testing.T, srv *httptest.Server, method, path, body string, login bool) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if login {
		base := srv.URL
		// below a subpath, the login goes there as well
		if strings.HasPrefix(path, "/kea-roost/") {
			base += "/kea-roost"
		}
		addSession(t, base, req)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res, string(data)
}

var login = web.Auth{}

func TestCrossOriginWriteRejected(t *testing.T) {
	fake, srv := setup(t, login)
	req, _ := http.NewRequest("POST", srv.URL+"/api/reservations", strings.NewReader(payload))
	addSession(t, srv.URL, req)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || fake.HasCall("reservation-add") {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestReverseProxyHostHeader(t *testing.T) {
	_, srv := setup(t, login)
	post := func(host string) *http.Response {
		req, _ := http.NewRequest("POST", srv.URL+"/api/reservations", strings.NewReader(payload))
		addSession(t, srv.URL, req)
		req.Host = host
		// plain HTTP on a LAN address is not a secure context, so browsers send no Sec-Fetch-Site
		req.Header.Set("Origin", "http://192.0.2.1")
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}
	if res := post("127.0.0.1:8323"); res.StatusCode != http.StatusForbidden {
		t.Errorf("rewritten host: %d", res.StatusCode)
	}
	if res := post("192.0.2.1"); res.StatusCode != http.StatusOK {
		t.Errorf("preserved host: %d", res.StatusCode)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/reservations", strings.NewReader(`{}`))
	addSession(t, srv.URL, req)
	req.Host = "127.0.0.1:8323"
	req.Header.Set("Origin", "http://192.0.2.1")
	req.Header.Set("X-Forwarded-Host", "192.0.2.1")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode == http.StatusForbidden {
		t.Errorf("forwarded host: %d", res.StatusCode)
	}
}

func subpathProxy(t *testing.T, backend, stripped string) *httptest.Server {
	t.Helper()
	target, err := url.Parse(backend)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target) // rewrites Host like a default proxy setup
		r.Out.URL.Path = strings.TrimPrefix(r.Out.URL.Path, stripped)
		r.Out.Header.Set("X-Forwarded-Host", r.In.Host)
	}})
	t.Cleanup(proxy.Close)
	return proxy
}

func TestSubpathBehindReverseProxy(t *testing.T) {
	cases := map[string]struct{ base, stripped string }{
		"proxy strips the path":   {"", "/kea-roost"},
		"manager strips the path": {"/kea-roost", ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			fake := keatest.New()
			keaSrv := httptest.NewServer(fake)
			defer keaSrv.Close()
			client, _ := kea.NewClient(kea.Options{URL: keaSrv.URL})
			store, _ := manager.NewStore(t.TempDir())
			backend := httptest.NewServer(web.New(manager.New(client, store, "primary"), testAuth(t, login), c.base))
			defer backend.Close()
			proxy := subpathProxy(t, backend.URL, c.stripped)

			res, body := do(t, proxy, "GET", "/kea-roost/", "", true)
			if res.StatusCode != 200 {
				t.Fatalf("index: %d", res.StatusCode)
			}
			// every reference has to stay relative to work below a subpath
			for _, attr := range []string{`href="/`, `src="/`} {
				if strings.Contains(body, attr) {
					t.Errorf("index.html has an absolute reference: %s", attr)
				}
			}
			for _, path := range []string{"app.js", "logic.js", "style.css", "theme.js", "theme-modern.css", "api/dashboard"} {
				if res, _ := do(t, proxy, "GET", "/kea-roost/"+path, "", true); res.StatusCode != 200 {
					t.Errorf("%s: %d", path, res.StatusCode)
				}
			}
			_, js := do(t, proxy, "GET", "/kea-roost/app.js", "", true)
			if strings.Contains(js, "fetch('/") || strings.Contains(js, "href: '/") {
				t.Error("app.js has an absolute URL")
			}

			req, _ := http.NewRequest("POST", proxy.URL+"/kea-roost/api/reservations", strings.NewReader(payload))
			addSession(t, proxy.URL+"/kea-roost", req)
			req.Header.Set("Origin", proxy.URL)
			res, err := proxy.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != 200 || !fake.HasCall("reservation-add") {
				t.Errorf("write through proxy: %d", res.StatusCode)
			}
		})
	}
}

func TestBasePathKeepsHealthCheckAtRoot(t *testing.T) {
	client, _ := kea.NewClient(kea.Options{URL: "http://127.0.0.1:1"})
	store, _ := manager.NewStore(t.TempDir())
	srv := httptest.NewServer(web.New(manager.New(client, store, "x"), testAuth(t, web.Auth{}), "/kea-roost"))
	defer srv.Close()
	if res, _ := do(t, srv, "GET", "/healthz", "", false); res.StatusCode != 200 {
		t.Errorf("healthz: %d", res.StatusCode)
	}
	if res, _ := do(t, srv, "GET", "/kea-roost/", "", false); res.StatusCode != 200 {
		t.Errorf("index: %d", res.StatusCode)
	}
	if res, _ := do(t, srv, "GET", "/app.js", "", false); res.StatusCode != 404 {
		t.Errorf("outside the base path: %d", res.StatusCode)
	}
}

func TestReservationLifecycle(t *testing.T) {
	fake, srv := setup(t, login)
	res, body := do(t, srv, "POST", "/api/reservations", payload, true)
	if res.StatusCode != 200 || !strings.Contains(body, `"status":"ok"`) {
		t.Fatalf("create: %d %s", res.StatusCode, body)
	}
	path := "/api/reservations/1/hw-address/" + url.PathEscape("aa:bb:cc:00:00:01")
	res, body = do(t, srv, "PUT", path, `{"ipAddress":"192.0.2.11","hostname":"nas2"}`, true)
	if res.StatusCode != 200 {
		t.Fatalf("update: %d %s", res.StatusCode, body)
	}
	_, body = do(t, srv, "GET", "/api/reservations", "", true)
	if !strings.Contains(body, "192.0.2.11") || !strings.Contains(body, "nas2") {
		t.Fatalf("list: %s", body)
	}
	res, body = do(t, srv, "DELETE", path, "", true)
	if res.StatusCode != 200 || len(fake.Hosts) != 0 {
		t.Fatalf("delete: %d %s", res.StatusCode, body)
	}
	_, body = do(t, srv, "GET", "/api/audit", "", true)
	var entries []manager.AuditEntry
	if err := json.Unmarshal([]byte(body), &entries); err != nil {
		t.Fatalf("audit: %s", body)
	}
	// the login is an entry of its own
	entries = slices.DeleteFunc(entries, func(e manager.AuditEntry) bool { return e.Action == "login" })
	if len(entries) != 3 {
		t.Fatalf("audit: %+v", entries)
	}
	if entries[0].User != "admin" || entries[0].Action != "reservation-del" {
		t.Errorf("audit: %+v", entries[0])
	}
}

func TestErrorMapping(t *testing.T) {
	fake, srv := setup(t, login)
	res, body := do(t, srv, "POST", "/api/reservations", `{"subnetId":1,"identifierType":"hw-address","identifier":"x"}`, true)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "MAC") {
		t.Errorf("validation: %d %s", res.StatusCode, body)
	}
	if res, _ = do(t, srv, "POST", "/api/reservations", "{", true); res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad json: %d", res.StatusCode)
	}
	if res, _ = do(t, srv, "DELETE", "/api/leases/192.0.2.9", "", true); res.StatusCode != http.StatusNotFound {
		t.Errorf("lease: %d", res.StatusCode)
	}
	if res, _ = do(t, srv, "DELETE", "/api/reservations/x/hw-address/aa", "", true); res.StatusCode != http.StatusBadRequest {
		t.Errorf("subnet: %d", res.StatusCode)
	}

	fake.Fail["config-write"] = keatest.Failure{Result: 1, Text: "disk"}
	res, body = do(t, srv, "POST", "/api/reservations", payload, true)
	if res.StatusCode != http.StatusBadGateway || !strings.Contains(body, `"status":"partial"`) {
		t.Errorf("partial: %d %s", res.StatusCode, body)
	}
	delete(fake.Fail, "config-write")
	if res, _ = do(t, srv, "POST", "/api/config/write", "", true); res.StatusCode != 200 {
		t.Errorf("persist: %d", res.StatusCode)
	}
}

func TestUnreachableKea(t *testing.T) {
	client, _ := kea.NewClient(kea.Options{URL: "http://127.0.0.1:1"})
	store, _ := manager.NewStore(t.TempDir())
	srv := httptest.NewServer(web.New(manager.New(client, store, "x"), testAuth(t, web.Auth{}), ""))
	defer srv.Close()
	res, body := do(t, srv, "GET", "/api/leases", "", true)
	if res.StatusCode != http.StatusBadGateway || !strings.Contains(body, "unreachable") {
		t.Errorf("leases: %d %s", res.StatusCode, body)
	}
	res, body = do(t, srv, "GET", "/api/dashboard", "", true)
	if res.StatusCode != 200 || !strings.Contains(body, `"reachable":false`) {
		t.Errorf("dashboard: %d %s", res.StatusCode, body)
	}
}

func TestConfigSecretsStayInside(t *testing.T) {
	_, srv := setup(t, login)
	for _, path := range []string{"/api/dashboard", "/api/subnets", "/api/reservations", "/api/leases", "/api/meta"} {
		if _, body := do(t, srv, "GET", path, "", true); strings.Contains(body, "s3cret") {
			t.Errorf("%s leaks the Kea password", path)
		}
	}
}

func TestBackupDownload(t *testing.T) {
	_, srv := setup(t, login)
	_, body := do(t, srv, "POST", "/api/reservations", payload, true)
	var result manager.Result
	if err := json.Unmarshal([]byte(body), &result); err != nil || result.Backup == "" {
		t.Fatalf("result: %s", body)
	}
	res, body := do(t, srv, "GET", "/api/backups/"+result.Backup, "", true)
	if res.StatusCode != 200 || !strings.Contains(body, "subnet4") {
		t.Fatalf("download: %d", res.StatusCode)
	}
	if res, _ := do(t, srv, "GET", "/api/backups/"+url.PathEscape("../audit.log"), "", true); res.StatusCode != http.StatusBadRequest {
		t.Errorf("traversal: %d", res.StatusCode)
	}
}

func TestDevicesWithoutMonitor(t *testing.T) {
	_, srv := setup(t, login)
	if res, _ := do(t, srv, "GET", "/api/devices", "", true); res.StatusCode != http.StatusNotFound {
		t.Errorf("devices: %d", res.StatusCode)
	}
	if _, body := do(t, srv, "GET", "/api/meta", "", true); !strings.Contains(body, `"devices":false`) {
		t.Errorf("meta: %s", body)
	}
}

func TestSecurityHeadersAndAssets(t *testing.T) {
	_, srv := setup(t, web.Auth{})
	for _, path := range []string{"/", "/app.js", "/logic.js", "/style.css", "/theme.js", "/theme-modern.css"} {
		res, _ := do(t, srv, "GET", path, "", false)
		if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'self'") {
			t.Errorf("%s: %d %v", path, res.StatusCode, res.Header)
		}
	}
	for _, path := range []string{"/app.js", "/logic.js"} {
		_, js := do(t, srv, "GET", path, "", false)
		if strings.Contains(strings.ReplaceAll(js, "must never assign innerHTML", ""), "innerHTML") {
			t.Errorf("%s must not use innerHTML: hostnames come from DHCP clients", path)
		}
	}
}

func TestFrontendIsAlwaysRevalidated(t *testing.T) {
	_, srv := setup(t, web.Auth{})
	res, _ := do(t, srv, "GET", "/app.js", "", false)
	if got := res.Header.Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control: %q", got)
	}
}

func TestMetaNamesTheVersion(t *testing.T) {
	_, srv := setup(t, web.Auth{})
	if _, body := do(t, srv, "GET", "/api/meta", "", true); !strings.Contains(body, `"version"`) {
		t.Fatalf("meta: %s", body)
	}
}

func TestSettingsNeedALoginToChange(t *testing.T) {
	_, srv := setup(t, login)
	if res, _ := do(t, srv, "PUT", "/api/settings", `{"reviewDays":90}`, false); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without login: %d", res.StatusCode)
	}
	if res, body := do(t, srv, "PUT", "/api/settings", `{"reviewDays":90}`, true); res.StatusCode != http.StatusOK || !strings.Contains(body, `"reviewDays"`) {
		t.Fatalf("with login: %d %s", res.StatusCode, body)
	}
	if res, _ := do(t, srv, "PUT", "/api/settings", `{"reviewDays":0}`, true); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid: %d", res.StatusCode)
	}
}

func TestAPIAnswersAreNotCached(t *testing.T) {
	_, srv := setup(t, login)
	for _, path := range []string{"/api/meta", "/api/backups"} {
		if res, _ := do(t, srv, "GET", path, "", true); res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %q", path, res.Header.Get("Cache-Control"))
		}
	}
}

func TestMetricsAreOpenWithoutTheirOwnLogin(t *testing.T) {
	_, srv := setup(t, login)
	res, body := do(t, srv, "GET", "/metrics", "", false)
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") || !strings.Contains(body, "roost_server_up") {
		t.Fatalf("got %d %s", res.StatusCode, body)
	}
	if res, _ := do(t, srv, "GET", "/api/dashboard", "", false); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the interface stays closed: %d", res.StatusCode)
	}
}

func TestMetricsHaveTheirOwnLogin(t *testing.T) {
	_, srv := setup(t, web.Auth{MetricsUser: "prometheus", MetricsPassword: "scrape"})
	get := func(path, user, password string) int {
		t.Helper()
		req, err := http.NewRequest("GET", srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth(user, password)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if got := get("/metrics", "prometheus", "scrape"); got != http.StatusOK {
		t.Errorf("metrics login: %d", got)
	}
	if got := get("/metrics", "admin", adminPassword); got != http.StatusUnauthorized {
		t.Errorf("admin on metrics: %d", got)
	}
	if got := get("/metrics", "prometheus", "wrong"); got != http.StatusUnauthorized {
		t.Errorf("wrong password: %d", got)
	}
	for _, path := range []string{"/api/dashboard", "/api/settings", "/api/backups"} {
		if got := get(path, "prometheus", "scrape"); got != http.StatusUnauthorized {
			t.Errorf("metrics login on %s: %d", path, got)
		}
	}
}

func TestMetricsCanBeTurnedOff(t *testing.T) {
	_, srv := setup(t, web.Auth{MetricsOff: true})
	if res, _ := do(t, srv, "GET", "/metrics", "", true); res.StatusCode != http.StatusNotFound {
		t.Fatalf("got %d", res.StatusCode)
	}
}

// A page asks Kea each read once, however many parts of it need the answer,
// while each page load reads afresh.
func TestPageReadsKeaOnce(t *testing.T) {
	fake, srv := setup(t, login)
	// one subnet: its reservations and the global ones
	limits := map[string]int{"config-get": 1, "lease4-get-all": 1, "status-get": 1, "reservation-get-all": 2}
	for _, path := range []string{"/api/dashboard", "/api/reservations", "/api/subnets", "/api/dashboard"} {
		fake.Lock()
		fake.Calls = nil
		fake.Unlock()
		if res, body := do(t, srv, "GET", path, "", true); res.StatusCode != 200 {
			t.Fatalf("%s: %d %s", path, res.StatusCode, body)
		}
		for command, limit := range limits {
			if n := fake.CallCount(command); n > limit {
				t.Errorf("%s sent %s %d times", path, command, n)
			}
		}
		if fake.CallCount("config-get") == 0 {
			t.Errorf("%s was answered from an earlier page", path)
		}
	}
}
