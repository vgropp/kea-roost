package manager

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/vgropp/kea-roost/internal/kea"
)

// Where a reservation comes from. Kea holds them in its configuration and, when
// one is configured, in a hosts-database as well, and silently lets the entry of
// the configuration win.
const (
	SourceConfig   = "config"
	SourceDatabase = "database"
)

// ErrConfigSourced says that a reservation belongs to the configuration file.
// With reservations in the database Kea Roost never writes that file, so such an
// entry is shown but not changed.
var ErrConfigSourced = errors.New("this reservation is part of the Kea configuration, which Kea Roost does not change while reservations go to the database; remove it there or move it to the host database")

// noBackendNote is what an operator has to do about a missing host backend.
const noBackendNote = "Kea has no hosts database configured: add a hosts-database to kea-dhcp4 or set KEA_RESERVATION_TARGET=memory"

// dbTarget reports whether reservations are read and changed in the
// hosts-database of Kea instead of the running configuration.
func (m *Manager) dbTarget() bool { return m.kea.ReservationTarget() == kea.TargetDatabase }

// ReservationTarget names the source the reservation commands use, for the
// interface and the audit log.
func (m *Manager) ReservationTarget() string { return m.kea.ReservationTarget() }

// hostSource is a reservation with the source it was read from.
type hostSource struct {
	host   kea.Host
	source string
}

// hostsInSource returns the global reservations and those of the given subnets
// from one source; an empty target is the merged answer of Kea.
func hostsInSource(ctx context.Context, k *kea.Client, subnetIDs []int64, target string) ([]kea.Host, error) {
	hosts, err := k.ReservationsSource(ctx, 0, target)
	if err != nil {
		return nil, err
	}
	for _, id := range subnetIDs {
		list, err := k.ReservationsSource(ctx, id, target)
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, list...)
	}
	return hosts, nil
}

// subnetIDs4 lists the subnet ids reservations are looked up under.
func subnetIDs4(subnets []kea.Subnet) []int64 {
	ids := make([]int64, 0, len(subnets))
	for _, s := range subnets {
		ids = append(ids, s.ID)
	}
	return ids
}

// hostSources reads the reservations of the subnets from both sources. A Kea
// without host backend is not a failure here: database stays empty and note says
// what is missing.
func (m *Manager) hostSources(ctx context.Context, subnets []kea.Subnet) (config, database []kea.Host, note string, err error) {
	k := m.source(ctx).client
	if config, err = hostsInSource(ctx, k, subnetIDs4(subnets), kea.TargetMemory); err != nil {
		return nil, nil, "", err
	}
	database, note, err = databaseHosts(ctx, k, subnetIDs4(subnets))
	if err != nil {
		return nil, nil, "", err
	}
	return config, database, note, nil
}

// databaseHosts reads the reservations of the host backend. Without one the list
// stays empty and note names what the Kea configuration is missing.
func databaseHosts(ctx context.Context, k *kea.Client, subnetIDs []int64) (hosts []kea.Host, note string, err error) {
	hosts, err = hostsInSource(ctx, k, subnetIDs, kea.TargetDatabase)
	if err == nil {
		return hosts, "", nil
	}
	var noBackend *kea.NoHostsBackendError
	if !errors.As(err, &noBackend) {
		return nil, "", err
	}
	return nil, noBackendNote, nil
}

// taggedHosts names the source of every entry and turns the note about a missing
// backend into a warning of the page.
func taggedHosts(config, database []kea.Host, note string) ([]hostSource, []Warning) {
	warnings := []Warning{}
	if note != "" {
		warnings = append(warnings, Warning{SeverityWarn, note})
	}
	out := make([]hostSource, 0, len(config)+len(database))
	for _, h := range config {
		out = append(out, hostSource{host: h, source: SourceConfig})
	}
	for _, h := range database {
		out = append(out, hostSource{host: h, source: SourceDatabase})
	}
	return out, warnings
}

// hostsWithSource lists every reservation with its source. Without a second
// source Kea answers one merged list and nothing is tagged, which is the ordinary
// case.
func (m *Manager) hostsWithSource(ctx context.Context, subnets []kea.Subnet) ([]hostSource, []Warning, error) {
	if !m.dbTarget() {
		hosts, err := hostsOn(ctx, m.source(ctx).client, subnets)
		if err != nil {
			return nil, nil, err
		}
		return untaggedHosts(hosts), nil, nil
	}
	config, database, note, err := m.hostSources(ctx, subnets)
	if err != nil {
		return nil, nil, err
	}
	list, warnings := taggedHosts(config, database, note)
	return list, warnings, nil
}

// hosts6WithSource is hostsWithSource for the reservations of kea-dhcp6, which
// has a host backend of its own.
func (m *Manager) hosts6WithSource(ctx context.Context, subnets []kea.Subnet6) ([]hostSource, []Warning, error) {
	if !m.dbTarget() {
		hosts, err := m.hosts6(ctx, subnets)
		if err != nil {
			return nil, nil, err
		}
		return untaggedHosts(hosts), nil, nil
	}
	ids := subnetIDs6(subnets)
	config, err := hostsInSource(ctx, m.kea6, ids, kea.TargetMemory)
	if err != nil {
		return nil, nil, err
	}
	database, note, err := databaseHosts(ctx, m.kea6, ids)
	if err != nil {
		return nil, nil, err
	}
	list, warnings := taggedHosts(config, database, note)
	return list, warnings, nil
}

// untaggedHosts is the merged answer of a Kea with one source: nothing to tag.
func untaggedHosts(hosts []kea.Host) []hostSource {
	out := make([]hostSource, 0, len(hosts))
	for _, h := range hosts {
		out = append(out, hostSource{host: h})
	}
	return out
}

// writableHost returns the reservation a change would touch. In database mode an
// entry that only the configuration holds is refused: it keeps working in Kea,
// but is not ours to change here.
func (m *Manager) writableHost(ctx context.Context, k *kea.Client, subnetID int64, identifierType, identifier string) (kea.Host, error) {
	if k.ReservationTarget() != kea.TargetDatabase {
		return k.Reservation(ctx, subnetID, identifierType, identifier)
	}
	h, err := k.ReservationSource(ctx, subnetID, identifierType, identifier, kea.TargetDatabase)
	if err != nil || h != nil {
		return h, err
	}
	if h, err = k.ReservationSource(ctx, subnetID, identifierType, identifier, kea.TargetMemory); err != nil {
		return nil, err
	}
	if h != nil {
		return nil, ErrConfigSourced
	}
	return nil, nil
}

// crossSourceWarnings compares a reservation that is about to go into the host
// database with those of the configuration file. Kea checks the two sources
// never against each other and lets the configuration win, so both collisions
// have to be said here. The operator may still go on: the entry of the
// configuration may be about to be removed.
func crossSourceWarnings(in *ReservationInput, config []kea.Host) []string {
	var warnings []string
	for _, h := range config {
		idType, id := h.Identifier()
		if idType == in.IdentifierType && strings.EqualFold(id, in.Identifier) {
			warnings = append(warnings, fmt.Sprintf("%s is also reserved in the Kea configuration: a config-file reservation takes precedence; this reservation has no effect while that entry exists", in.Identifier))
			continue
		}
		if in.IPAddress != "" && h.IP() == in.IPAddress {
			owner := id
			if name := h.Hostname(); name != "" {
				owner = name + " (" + id + ")"
			}
			warnings = append(warnings, fmt.Sprintf("%s is already reserved for %s in the Kea configuration: two different clients are reserved for this address across sources; Kea does not detect this", in.IPAddress, owner))
		}
	}
	return warnings
}

// hostBackendCheck tells what a setup with reservations in the database needs from
// Kea: a host backend to write to.
func (m *Manager) hostBackendCheck(ctx context.Context) []HealthCheck {
	ctx, cancel := context.WithTimeout(ctx, serverCheckTimeout)
	defer cancel()
	const name = "Host database"
	if _, err := m.source(ctx).client.ReservationsSource(ctx, 0, kea.TargetDatabase); err != nil {
		var noBackend *kea.NoHostsBackendError
		if errors.As(err, &noBackend) {
			return []HealthCheck{{Name: name, Server: m.serverName, Severity: SeverityCrit, Detail: noBackendNote}}
		}
		return []HealthCheck{{Name: name, Server: m.serverName, Severity: SeverityWarn, Detail: err.Error()}}
	}
	return []HealthCheck{{
		Name: name, Server: m.serverName, Severity: SeverityOK,
		Detail: "reservations are read and changed here; the configuration file is not written",
	}}
}

// reservationServers are the servers a reservation change has to run on. With the
// database as target the servers share one store, so the primary alone is
// changed; the peers see the entry as soon as they read again.
func (m *Manager) reservationServers() []server {
	return oneOrAll(m.servers(), m.dbTarget())
}

// reservationServers6 is reservationServers for kea-dhcp6.
func (m *Manager) reservationServers6() []server {
	return oneOrAll(m.servers6(), m.dbTarget())
}

// oneOrAll keeps the primary alone when the change is shared through a database.
func oneOrAll(servers []server, database bool) []server {
	if database && len(servers) > 1 {
		return servers[:1]
	}
	return servers
}
