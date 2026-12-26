package manager

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/vgropp/kea-roost/internal/keatest"
)

func setSockets(fake *keatest.Server, interfaces []any, errors ...any) {
	fake.Lock()
	defer fake.Unlock()
	fake.Config["interfaces-config"] = map[string]any{"interfaces": interfaces}
	fake.Sockets = map[string]any{"status": "failed", "errors": errors}
}

func socketCheck(t *testing.T, r *HealthReport, server string) HealthCheck {
	t.Helper()
	i := slices.IndexFunc(r.Checks, func(c HealthCheck) bool { return c.Name == "DHCP sockets" && c.Server == server })
	if i < 0 {
		t.Fatalf("no socket check of %s in %+v", server, r.Checks)
	}
	return r.Checks[i]
}

func TestSocketErrorsAreGradedByInterface(t *testing.T) {
	const foreign = "the interface veth0 is down"
	for name, c := range map[string]struct {
		interfaces []any
		errors     []any
		want       Severity
	}{
		"foreign interface":       {[]any{"lan"}, []any{foreign}, SeverityInfo},
		"configured interface":    {[]any{"lan"}, []any{"the interface lan is down"}, SeverityCrit},
		"configured with address": {[]any{"lan/192.0.2.1"}, []any{"the interface lan is down"}, SeverityCrit},
		"both":                    {[]any{"lan"}, []any{foreign, "the interface lan is down"}, SeverityCrit},
		"all interfaces":          {[]any{"*"}, []any{foreign}, SeverityCrit},
		"no interface configured": {[]any{}, []any{foreign}, SeverityCrit},
		"failed bind":             {[]any{"lan"}, []any{"Failed to open link-local socket on interface lan: Failed to bind socket 21"}, SeverityCrit},
		"no reason":               {[]any{"lan"}, nil, SeverityCrit},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			setSockets(e.fake, c.interfaces, c.errors...)
			check := socketCheck(t, e.mgr.Health(context.Background()), "primary")
			if check.Severity != c.want {
				t.Errorf("health: %+v, want %s", check, c.want)
			}
			for _, text := range c.errors {
				if !strings.Contains(check.Detail, text.(string)) {
					t.Errorf("%q does not name %q", check.Detail, text)
				}
			}
			warned := strings.Contains(warningsText(e.mgr.Dashboard(context.Background())), "DHCP sockets: failed")
			if warned != (c.want == SeverityCrit) {
				t.Errorf("dashboard warning: %v", warned)
			}
		})
	}
}

func TestSocketErrorsWithoutConfigurationStayCritical(t *testing.T) {
	e := setup(t)
	setSockets(e.fake, []any{"lan"}, "the interface veth0 is down")
	e.fake.Lock()
	e.fake.Fail["config-get"] = keatest.Failure{Result: 1, Text: "denied"}
	e.fake.Unlock()
	if check := socketCheck(t, e.mgr.Health(context.Background()), "primary"); check.Severity != SeverityCrit {
		t.Errorf("%+v", check)
	}
}

func TestSocketErrorsOfDHCP6(t *testing.T) {
	e, fake6 := setup6(t)
	setSockets(fake6, []any{"lan"}, "the interface veth0 is down")
	if check := socketCheck(t, e.mgr.Health(context.Background()), "DHCPv6"); check.Severity != SeverityInfo {
		t.Errorf("foreign interface: %+v", check)
	}
	setSockets(fake6, []any{"veth0"}, "the interface veth0 is down")
	if check := socketCheck(t, e.mgr.Health(context.Background()), "DHCPv6"); check.Severity != SeverityCrit {
		t.Errorf("configured interface: %+v", check)
	}
}
