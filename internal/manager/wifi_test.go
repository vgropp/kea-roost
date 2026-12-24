package manager

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestDisconnectWifi(t *testing.T) {
	const token = "0123456789abcdef"
	e := setup(t)
	if err := e.mgr.DisconnectWifi(context.Background(), "admin", "aa:bb:cc:00:00:03"); !errors.Is(err, ErrDisconnectDisabled) {
		t.Fatalf("not configured: %v", err)
	}
	var posted []string
	answer := http.StatusNoContent
	withDashboard(t, e, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			if r.Header.Get("Authorization") != "" {
				t.Error("the token was sent with a read")
			}
			w.Write([]byte(apClients))
			return
		}
		posted = append(posted, r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("Authorization %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(answer)
	})
	if e.mgr.DisconnectEnabled() {
		t.Error("enabled without a token")
	}
	e.mgr.SetAPDashboardToken(token)

	// any notation of the MAC finds the client, which the dashboard gets in its own
	if err := e.mgr.DisconnectWifi(context.Background(), "admin", "AA-BB-CC-00-00-03"); err != nil {
		t.Fatal(err)
	}
	if len(posted) != 1 || posted[0] != "/api/clients/AA:BB:CC:00:00:03/disconnect" {
		t.Errorf("posted %q", posted)
	}
	// a client that left long ago is still in the list of the dashboard
	e.mgr.now = func() time.Time { return time.Date(2099, 1, 1, 1, 0, 0, 0, time.UTC) }
	if err := e.mgr.DisconnectWifi(context.Background(), "admin", "aa:bb:cc:00:00:03"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("client that left: %v", err)
	}
	e.mgr.now = time.Now
	var invalid *ValidationError
	for _, mac := range []string{"", "../clients", "00:00:5e:00:53:00:00:01"} {
		if err := e.mgr.DisconnectWifi(context.Background(), "admin", mac); !errors.As(err, &invalid) {
			t.Errorf("MAC %q: %v", mac, err)
		}
	}
	if err := e.mgr.DisconnectWifi(context.Background(), "admin", "aa:bb:cc:00:00:99"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("unknown client: %v", err)
	}
	// a redirect is not followed, so the token does not leave the configured address
	for _, status := range []int{http.StatusUnauthorized, http.StatusBadGateway, http.StatusTemporaryRedirect} {
		answer = status
		if err := e.mgr.DisconnectWifi(context.Background(), "token:ha", "aa:bb:cc:00:00:03"); err == nil {
			t.Errorf("HTTP %d counts as success", status)
		}
	}
	if len(posted) != 4 {
		t.Errorf("posted %q", posted)
	}
	log, err := e.mgr.Store().AuditTail(10)
	if err != nil || len(log) != 4 {
		t.Fatalf("audit: %+v %v", log, err)
	}
	if first := log[3]; first.Action != "wifi-disconnect" || first.Target != "aa:bb:cc:00:00:03 (attic)" || first.Status != StatusOK || first.User != "admin" {
		t.Errorf("audit: %+v", first)
	}
	if last := log[0]; last.Status != StatusFailed || last.User != "token:ha" {
		t.Errorf("audit: %+v", last)
	}
}
