package kea_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vgropp/kea-roost/internal/kea"
	"github.com/vgropp/kea-roost/internal/keatest"
)

// seen keeps the arguments the fake control socket was sent, by command.
type seen struct {
	kea  *httptest.Server
	args map[string]map[string]any
}

// recorder answers every command with success and remembers its arguments.
func recorder(t *testing.T) *seen {
	t.Helper()
	s := &seen{args: map[string]map[string]any{}}
	s.kea = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Command   string         `json:"command"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		s.args[req.Command] = req.Arguments
		_, _ = w.Write([]byte(`[{"result":0,"text":"done"}]`))
	}))
	t.Cleanup(s.kea.Close)
	return s
}

func (s *seen) client(t *testing.T, target string) *kea.Client {
	t.Helper()
	c, err := kea.NewClient(kea.Options{URL: s.kea.URL, ReservationTarget: target})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// hostFake returns a fake Kea and a client that writes to the given source. With
// backend the fake has a hosts-database, without it every command for that source
// fails as that of a Kea without one.
func hostFake(t *testing.T, backend bool) (*keatest.Server, *kea.Client) {
	t.Helper()
	fake := keatest.New()
	fake.HostsDatabase = backend
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	c, err := kea.NewClient(kea.Options{URL: srv.URL, ReservationTarget: kea.TargetDatabase})
	if err != nil {
		t.Fatal(err)
	}
	return fake, c
}

// The reservation commands have to name the source Kea should work in: without a
// target Kea writes to the host database, so both sources need the name.
func TestReservationTargetSelection(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ name, target, want string }{
		{"unset stays in the configuration", "", "memory"},
		{"memory", kea.TargetMemory, "memory"},
		{"database", kea.TargetDatabase, "database"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := recorder(t)
			c := rec.client(t, tc.target)
			if c.ReservationTarget() != tc.want {
				t.Errorf("target: got %q", c.ReservationTarget())
			}
			host := kea.Host{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:01"}
			if err := c.AddReservation(ctx, host); err != nil {
				t.Fatal(err)
			}
			if err := c.UpdateReservation(ctx, host); err != nil {
				t.Fatal(err)
			}
			if err := c.DeleteReservation(ctx, 1, "hw-address", "aa:bb:cc:00:00:01"); err != nil {
				t.Fatal(err)
			}
			for _, command := range []string{"reservation-add", "reservation-update", "reservation-del"} {
				if got := rec.args[command]["operation-target"]; got != tc.want {
					t.Errorf("%s sent operation-target %v, want %q", command, got, tc.want)
				}
			}
		})
	}
}

// Reads name no target unless one is asked for: what Kea answers without one holds
// both sources, which is what a plain setup shows.
func TestReservationReadsNameNoTargetByDefault(t *testing.T) {
	ctx := context.Background()
	rec := recorder(t)
	c := rec.client(t, kea.TargetDatabase)
	if _, err := c.Reservations(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reservation(ctx, 1, "hw-address", "aa:bb:cc:00:00:01"); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"reservation-get-all", "reservation-get"} {
		if got, ok := rec.args[command]["operation-target"]; ok {
			t.Errorf("%s sent operation-target %v, want none", command, got)
		}
	}
	if _, err := c.ReservationsSource(ctx, 1, kea.TargetMemory); err != nil {
		t.Fatal(err)
	}
	if got := rec.args["reservation-get-all"]["operation-target"]; got != kea.TargetMemory {
		t.Errorf("reservation-get-all sent operation-target %v, want memory", got)
	}
}

// A Kea without host backend says so in its own words; what the operator has to do
// about it is what has to stand in the message.
func TestMissingHostBackendIsNamed(t *testing.T) {
	ctx := context.Background()
	_, db := hostFake(t, false)
	_, readErr := db.ReservationsSource(ctx, 1, kea.TargetDatabase)
	for name, err := range map[string]error{
		"add":    db.AddReservation(ctx, kea.Host{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:07"}),
		"update": db.UpdateReservation(ctx, kea.Host{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:07"}),
		"del":    db.DeleteReservation(ctx, 1, "hw-address", "aa:bb:cc:00:00:07"),
		"read":   readErr,
	} {
		var noBackend *kea.NoHostsBackendError
		if !errors.As(err, &noBackend) {
			t.Fatalf("%s: got %v", name, err)
		}
		if noBackend.Error() != "Kea has no hosts database configured" {
			t.Errorf("%s: %q", name, noBackend.Error())
		}
	}
	// the answer of Kea is not lost, only stepped aside for the message
	_, err := db.ReservationsSource(ctx, 1, kea.TargetDatabase)
	var command *kea.CommandError
	if !errors.As(err, &command) {
		t.Errorf("the answer of Kea is not reachable: %v", err)
	}
}

// Kea has no code of its own for the missing backend, so its words have to be
// recognized as they are. These are the ones Kea 3.0 uses.
func TestRealWordingOfKeaIsRecognized(t *testing.T) {
	fake, db := hostFake(t, true)
	host := kea.Host{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:07"}
	for _, text := range []string{
		"Host database not available, cannot add host.",
		"host database not available, cannot update host",
		"Unable to create host manager, host backend type is not configured",
		"there is no hosts-database configured",
	} {
		fake.Fail["reservation-add"] = keatest.Failure{Result: 1, Text: text}
		err := db.AddReservation(context.Background(), host)
		var noBackend *kea.NoHostsBackendError
		if !errors.As(err, &noBackend) {
			t.Errorf("%q was not recognized: %v", text, err)
		}
	}
	// a conflict with an existing host is not a missing backend
	fake.Fail["reservation-add"] = keatest.Failure{Result: 4, Text: "Host with hostname 'nas' already exists."}
	err := db.AddReservation(context.Background(), host)
	var noBackend *kea.NoHostsBackendError
	if errors.As(err, &noBackend) {
		t.Errorf("a conflict was turned into a missing backend: %v", err)
	}
}

// A different failure keeps its own message.
func TestOtherFailuresStayThemselves(t *testing.T) {
	fake, db := hostFake(t, true)
	fake.Fail["reservation-add"] = keatest.Failure{Result: 1, Text: "Host already exists with this address."}
	err := db.AddReservation(context.Background(), kea.Host{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:07"})
	var noBackend *kea.NoHostsBackendError
	if errors.As(err, &noBackend) {
		t.Fatalf("a plain conflict was turned into a missing backend: %v", err)
	}
}

// Kea checks each source on its own and merges them only for a read without a
// target.
func TestReservationsSourceSeparatesTheSources(t *testing.T) {
	ctx := context.Background()
	fake, c := setup(t)
	fake.HostsDatabase = true
	fake.Hosts = []map[string]any{{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:01", "ip-address": "192.0.2.10"}}
	fake.DBHosts = []map[string]any{{"subnet-id": 1, "hw-address": "aa:bb:cc:00:00:02", "ip-address": "192.0.2.11"}}

	config := source(t, c, kea.TargetMemory)
	database := source(t, c, kea.TargetDatabase)
	if len(config) != 1 || config[0].IP() != "192.0.2.10" {
		t.Fatalf("config: %+v", config)
	}
	if len(database) != 1 || database[0].IP() != "192.0.2.11" {
		t.Fatalf("database: %+v", database)
	}
	merged, err := c.Reservations(ctx, 1)
	if err != nil || len(merged) != 2 {
		t.Fatalf("merged: %+v %v", merged, err)
	}
	h, err := c.ReservationSource(ctx, 1, "hw-address", "aa:bb:cc:00:00:02", kea.TargetMemory)
	if err != nil || h != nil {
		t.Errorf("the configuration holds a host of the database: %+v %v", h, err)
	}
}

func source(t *testing.T, c *kea.Client, target string) []kea.Host {
	t.Helper()
	hosts, err := c.ReservationsSource(context.Background(), 1, target)
	if err != nil {
		t.Fatal(err)
	}
	return hosts
}
