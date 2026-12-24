package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	apDashboardTimeout     = 3 * time.Second
	maxAPDashboardResponse = 16 << 20
	// The dashboard logs in to the access point first, so this takes longer than a read.
	disconnectTimeout = 15 * time.Second
)

// Errors of DisconnectWifi a caller can tell apart.
var (
	ErrDisconnectDisabled = errors.New("disconnecting WiFi clients is not configured, see APDASHBOARD_TOKEN")
	ErrNotConnected       = errors.New("the device is not connected to an access point")
)

// WifiClient says where a device is connected right now.
type WifiClient struct {
	AccessPoint   string `json:"accessPoint"`
	Interface     string `json:"interface"`
	Signal        int    `json:"signal"`
	ConnectedTime int64  `json:"connectedTime"`
	// Inactive is the time since the last packet in milliseconds.
	Inactive int64 `json:"inactive"`
	// Connected is false for a client the dashboard still lists after it left.
	Connected bool `json:"connected"`
}

// apClient is an entry of /api/clients of openwrt-ap-dashboard. Its top level name
// is the access point; the name of the client is in device_info.
type apClient struct {
	MAC           string    `json:"mac"`
	Name          string    `json:"name"`
	StationID     string    `json:"station_id"`
	Interface     string    `json:"iface"`
	Signal        int       `json:"signal"`
	ConnectedTime int64     `json:"connected_time"`
	Inactive      int64     `json:"inactive"`
	LastSeen      time.Time `json:"last_seen"`
	DeviceInfo    struct {
		IPAddresses []string `json:"ipaddrs"`
		Name        string   `json:"name"`
	} `json:"device_info"`
}

// wifiConnectedWindow covers a few polls of the dashboard, which keeps clients it no
// longer sees.
const wifiConnectedWindow = 5 * time.Minute

func (c apClient) view(now time.Time) *WifiClient {
	ap := c.Name
	if ap == "" {
		ap = c.StationID
	}
	return &WifiClient{AccessPoint: ap, Interface: c.Interface, Signal: c.Signal, ConnectedTime: c.ConnectedTime, Inactive: c.Inactive, Connected: now.Sub(c.LastSeen) <= wifiConnectedWindow}
}

// SetAPDashboard adds the WiFi clients of an openwrt-ap-dashboard.
func (m *Manager) SetAPDashboard(url string) {
	m.apURL = strings.TrimRight(url, "/")
}

// SetAPDashboardToken sets the token the dashboard wants for disconnecting clients.
func (m *Manager) SetAPDashboardToken(token string) { m.apToken = token }

// DisconnectEnabled reports whether WiFi clients can be disconnected.
func (m *Manager) DisconnectEnabled() bool { return m.apURL != "" && m.apToken != "" }

// DevicesEnabled reports whether a source for the devices view is configured.
func (m *Manager) DevicesEnabled() bool { return m.arpURL != "" || m.apURL != "" }

// wifiClients returns the connected clients by lowercase MAC.
func (m *Manager) wifiClients(ctx context.Context) (map[string]apClient, error) {
	if m.apURL == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, apDashboardTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.apURL+"/api/clients", nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("AP dashboard unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("AP dashboard answered with HTTP %d", resp.StatusCode)
	}
	var list []apClient
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPDashboardResponse)).Decode(&list); err != nil {
		return nil, fmt.Errorf("invalid answer of the AP dashboard: %w", err)
	}
	clients := make(map[string]apClient, len(list))
	for _, c := range list {
		clients[strings.ToLower(c.MAC)] = c
	}
	return clients, nil
}

// DisconnectWifi takes a client off its access point. The client is not blocked and
// may come back at once.
func (m *Manager) DisconnectWifi(ctx context.Context, user, mac string) error {
	if !m.DisconnectEnabled() {
		return ErrDisconnectDisabled
	}
	hw, err := net.ParseMAC(mac)
	if err != nil || len(hw) != 6 {
		return &ValidationError{Problems: []string{fmt.Sprintf("invalid MAC %q", mac)}}
	}
	mac = hw.String()
	clients, err := m.wifiClients(ctx)
	if err != nil {
		return err
	}
	client, ok := clients[mac]
	view := client.view(m.now())
	if !ok || !view.Connected {
		return ErrNotConnected
	}
	err = m.disconnect(ctx, client.MAC)
	entry := AuditEntry{Time: m.now(), User: user, Action: "wifi-disconnect", Target: mac + " (" + view.AccessPoint + ")", Status: StatusOK}
	if err != nil {
		entry.Status = StatusFailed
	}
	if auditErr := m.store.Audit(entry); auditErr != nil {
		slog.Error("audit log", "error", auditErr)
	}
	return err
}

// disconnect names the client the way the dashboard spells it.
func (m *Manager) disconnect(ctx context.Context, mac string) error {
	// an audited change goes through even if the caller hangs up
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), disconnectTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.apURL+"/api/clients/"+url.PathEscape(mac)+"/disconnect", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.apToken)
	// the token stays with the configured address
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("AP dashboard unreachable: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode/100 == 2:
		return nil
	case resp.StatusCode == http.StatusUnauthorized:
		return errors.New("the AP dashboard refused APDASHBOARD_TOKEN")
	default:
		return fmt.Errorf("the AP dashboard could not disconnect the client: HTTP %d", resp.StatusCode)
	}
}
