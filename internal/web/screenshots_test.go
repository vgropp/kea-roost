//go:build e2e

package web_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/vgropp/kea-roost/internal/web"
)

// showcase fills the test double with an invented home network.
func showcase(b *browser) {
	type device struct {
		ip, mac, name, class string
		reserved, leased     bool
	}
	devices := []device{
		{"192.0.2.10", "00:11:32:aa:01:10", "nas", "direct-dns", true, true},
		{"192.0.2.11", "b8:27:eb:aa:01:11", "homeassistant", "direct-dns", true, true},
		{"192.0.2.12", "00:0c:29:aa:01:12", "printer", "", true, true},
		{"192.0.2.13", "dc:a6:32:aa:01:13", "camera-door", "", true, true},
		{"192.0.2.14", "00:17:88:aa:01:14", "light-bridge", "direct-dns", true, false},
		{"192.0.2.15", "ac:de:48:aa:01:15", "tv-livingroom", "", true, true},
		{"192.0.2.100", "06:3c:5e:aa:01:64", "phone", "", false, true},
		{"192.0.2.101", "3c:22:fb:aa:01:65", "laptop", "", false, true},
		{"192.0.2.102", "18:fe:34:aa:01:66", "plug-office", "", false, true},
		{"192.0.2.103", "5c:cf:7f:aa:01:67", "sensor-garden", "", false, true},
		{"192.0.2.104", "a4:cf:12:aa:01:68", "thermostat", "", false, true},
		{"192.0.2.105", "2e:b6:fd:aa:01:69", "tablet", "", false, true},
	}
	now := time.Now().Unix()
	b.fake.Lock()
	defer b.fake.Unlock()
	b.fake.Hosts, b.fake.Leases = nil, nil
	subnet := b.fake.Config["subnet4"].([]any)[0].(map[string]any)
	subnet["next-server"], subnet["boot-file-name"] = "192.0.2.5", "netboot.xyz.efi"
	for i, d := range devices {
		if d.reserved {
			host := map[string]any{"subnet-id": 0, "hw-address": d.mac, "ip-address": d.ip, "hostname": d.name}
			if d.class != "" {
				host["client-classes"] = []any{d.class}
			}
			if d.name == "homeassistant" {
				host["next-server"], host["boot-file-name"] = "192.0.2.5", "bootcode.bin"
			}
			b.fake.Hosts = append(b.fake.Hosts, host)
		}
		if d.leased {
			b.fake.Leases = append(b.fake.Leases, map[string]any{
				"ip-address": d.ip, "hw-address": d.mac, "hostname": d.name, "subnet-id": 1, "state": 0,
				"client-id": "01:" + d.mac, "cltt": now - int64(i*190), "valid-lft": 4000,
			})
		}
	}

	seen := func(age time.Duration) string { return time.Now().Add(-age).UTC().Format(time.RFC3339) }
	monitorAnswer = "["
	dashboardAnswer = "["
	for i, d := range devices {
		age := time.Duration(i) * time.Minute
		if i > 9 {
			age = time.Duration(i) * 9 * time.Hour
		}
		// every other device also speaks IPv6, with an invented ULA address
		ipv6 := "[]"
		if i%2 == 0 {
			ipv6 = fmt.Sprintf(`["fe80::%x","fd00:db8:1::%x"]`, 0x100+i, 0x1000+i)
		}
		monitorAnswer += fmt.Sprintf(`{"mac":%q,"ipv4":[%q],"ipv6":%s,"hostname":%q,"first_seen":%q,"last_seen":%q},`,
			d.mac, d.ip, ipv6, d.name+".lan.", seen(time.Duration(40+i)*24*time.Hour), seen(age))
		if i%2 == 0 && i < 9 {
			dashboardAnswer += fmt.Sprintf(`{"mac":%q,"name":%q,"station_id":"ap-1","iface":"home","signal":%d,"connected_time":3600,"inactive":300,"last_seen":%q,"device_info":{"ipaddrs":[%q],"name":%q}},`,
				d.mac, []string{"attic", "garden", "office"}[i%3], -48-i*4, seen(0), d.ip, d.name)
		}
	}
	// a device that took the address of a reservation
	monitorAnswer += fmt.Sprintf(`{"mac":"02:42:ac:aa:01:99","ipv4":["192.0.2.12"],"hostname":"guest-box.lan.","first_seen":%q,"last_seen":%q}]`, seen(time.Hour), seen(time.Minute))
	dashboardAnswer = dashboardAnswer[:len(dashboardAnswer)-1] + "]"
}

// TestScreenshots writes the pictures of the README from invented data:
// SCREENSHOT_DIR=docs/screenshots go test -tags e2e -run TestScreenshots ./internal/web
func TestScreenshots(t *testing.T) {
	dir := os.Getenv("SCREENSHOT_DIR")
	if dir == "" {
		t.Skip("SCREENSHOT_DIR is not set")
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join("..", "..", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	b := start(t)
	defer func() { monitorAnswer, dashboardAnswer = "", "" }()
	showcase(b)
	b.do(chromedp.EmulateViewport(1500, 760))

	shot := func(name string) {
		t.Helper()
		b.do(chromedp.Sleep(400 * time.Millisecond))
		data, err := chromedp.Run(b.ctx, chromedp.CaptureScreenshot())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".png"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	b.theme("modern", "dark")
	b.open("dashboard", "Dashboard")
	shot("dashboard")
	b.open("devices", "Devices")
	shot("devices")
	b.open("reservations", "Reservations")
	b.poll(`[...document.querySelectorAll('button')].some(x => x.textContent === 'New reservation' && !x.disabled)`)
	b.exec(`[...document.querySelectorAll('button')].find(b => b.textContent === 'New reservation').click()`)
	b.poll(`document.querySelector('dialog form') !== null`)
	b.exec(`const a = [...document.querySelectorAll('dialog label')].find(l => l.firstChild.textContent === 'IP address').querySelector('input');
		[...document.querySelectorAll('dialog label')].find(l => l.firstChild.textContent === 'Identifier').querySelector('input').value = '02:00:00:aa:01:20';
		a.value = '192.0.2.10'; a.dispatchEvent(new Event('input'));`)
	b.poll(`document.querySelector('dialog .hint.crit') !== null`)
	shot("reservation-dialog")

	b.theme("classic", "light")
	b.open("leases", "Leases")
	shot("leases")
	b.open("reservations", "Reservations")
	shot("reservations")
	// IPv6 of the printer, linked to its IPv4 reservation by MAC
	b.fake6.Lock()
	b.fake6.Leases6[0]["hw-address"] = "00:0c:29:aa:01:12"
	b.fake6.Unlock()
	b.do(chromedp.Navigate(b.url + "/#/leases?v=6"))
	b.poll(`document.querySelectorAll('tbody tr').length === 2 && document.body.innerText.includes('192.0.2.12')`)
	shot("leases-ipv6")
	b.open("subnets", "Network")
	b.poll(`document.querySelector('.addr-grid') !== null`)
	shot("subnets")
	// a few reservations outside of the pool, and addresses clients chose themselves
	b.fake6.Lock()
	for i, name := range []string{"nas", "camera", "homeserver"} {
		b.fake6.Hosts = append(b.fake6.Hosts, map[string]any{"subnet-id": 1, "duid": fmt.Sprintf("00:03:00:01:02:00:00:00:00:%02x", 0x20+i),
			"ip-addresses": []any{fmt.Sprintf("fd00:db8:1::%x", 0x20+i)}, "hostname": name})
	}
	for i := range 4 {
		b.fake6.Leases6 = append(b.fake6.Leases6, map[string]any{"ip-address": fmt.Sprintf("fd00:db8:1:0:2c0:ffee:%x:%x", 0x10+i, 0xa0+i), "type": "IA_NA",
			"duid": fmt.Sprintf("00:04:%02x", i), "iaid": 1, "subnet-id": 1, "state": 4, "cltt": time.Now().Unix(), "valid-lft": 86400})
	}
	b.fake6.Unlock()
	b.do(chromedp.Navigate(b.url + "/#/subnets?v=6"))
	b.poll(`document.querySelector('.map6 .addr-grid') !== null && document.querySelector('details.map6') !== null`)
	b.exec(`document.querySelector('details.map6').open = true; document.querySelector('.map6 .addr-grid button').click()`)
	shot("subnets-ipv6")
	b.do(chromedp.Navigate(b.url + "/#/health"))
	b.poll(`document.querySelector('.health-summary') !== null`)
	shot("health")
	b.open("leases", "Leases")
	b.exec(`document.querySelector('tbody .client-link').click()`)
	b.poll(`document.querySelector('dialog.wide')?.textContent.includes('Why it gets this address')`)
	shot("client")
	b.exec(`document.querySelector('dialog .dialog-close').click()`)
	b.do(chromedp.Navigate(b.url + "/#/servers"))
	b.poll(`document.querySelectorAll('.server-card').length === 4 && document.querySelectorAll('.ha-link').length === 2 && document.body.innerText.includes(' difference')`)
	shot("servers")
	b.fake.Lock()
	output := func(dest string) []any { return []any{map[string]any{"output": dest}} }
	b.fake.Config["loggers"] = []any{
		map[string]any{"name": "kea-dhcp4", "severity": "INFO", "output-options": output("syslog")},
		map[string]any{"name": "kea-dhcp4.leases", "severity": "DEBUG", "debuglevel": 45, "output-options": output("/var/log/kea/leases.log")},
		map[string]any{"name": "kea-dhcp4.packets", "severity": "WARN", "output-options": output("syslog")},
	}
	b.fake.Unlock()
	b.exec(`[...document.querySelectorAll('.server-card')].find(c => c.querySelector('h3').textContent.startsWith('primary'))
		.querySelectorAll('button').forEach(x => x.textContent === 'Logging' && x.click())`)
	b.poll(`document.querySelectorAll('dialog .logger-row').length === 3`)
	shot("logging")
	b.exec(`[...document.querySelectorAll('dialog button')].find(x => x.textContent === 'Cancel').click()`)
	b.do(chromedp.Navigate(b.url + "/#/settings"))
	b.poll(`document.querySelector('input[name="reviewDays"]') !== null`)
	shot("settings")
	b.poll(`document.querySelectorAll('#users tbody tr').length === 2`)
	b.exec(`document.getElementById('users').scrollIntoView()`)
	shot("users")
	b.exec(`[...document.querySelectorAll('#tokens button')].find(x => x.textContent === 'New token').click()`)
	b.exec(`const f = document.querySelector('dialog form'); f.querySelector('input').value = 'homeassistant';
		f.querySelector('select').value = 'disconnect'; f.requestSubmit()`)
	b.poll(`document.querySelector('dialog input[readonly]') !== null`)
	b.exec(`document.querySelector('dialog .dialog-actions button').click()`)
	b.poll(`document.querySelector('#tokens tbody').textContent.includes('homeassistant')`)
	b.exec(`document.getElementById('tokens').scrollIntoView()`)
	shot("tokens")

	subnet := func(cidr string) {
		b.fake.Lock()
		defer b.fake.Unlock()
		b.fake.Config["subnet4"].([]any)[0].(map[string]any)["subnet"] = cidr
	}
	subnet("192.0.2.0/23")
	b.do(chromedp.Navigate(b.url + "/#/leases"))
	b.do(chromedp.Navigate(b.url + "/#/subnets"))
	b.poll(`document.querySelector('.addr-grid.dense') !== null`)
	shot("subnet-dense")
	subnet("192.0.0.0/20")
	b.do(chromedp.Navigate(b.url + "/#/leases"))
	b.do(chromedp.Navigate(b.url + "/#/subnets"))
	b.poll(`document.querySelectorAll('.addr-block').length === 16`)
	b.exec(`document.querySelectorAll('.addr-block')[2].click()`)
	b.poll(`document.querySelectorAll('.addr-detail .addr').length === 256`)
	shot("subnet-blocks")
}

// TestLoginScreenshots writes the pictures of the login and the first setup.
func TestLoginScreenshots(t *testing.T) {
	dir := os.Getenv("SCREENSHOT_DIR")
	if dir == "" {
		t.Skip("SCREENSHOT_DIR is not set")
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join("..", "..", dir)
	}
	shoot := func(b *browser, name string) {
		t.Helper()
		b.do(chromedp.Sleep(300 * time.Millisecond))
		data, err := chromedp.Run(b.ctx, chromedp.CaptureScreenshot())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".png"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b := startWith(t, login, false)
	b.do(chromedp.EmulateViewport(1200, 700))
	b.theme("modern", "dark")
	b.poll(`document.querySelector('h1')?.textContent === 'Log in'`)
	shoot(b, "login")
	b = startWith(t, web.Auth{SetupCode: "code"}, false)
	b.do(chromedp.EmulateViewport(1200, 800))
	b.theme("modern", "dark")
	b.poll(`document.querySelector('h1')?.textContent === 'Welcome to Kea Roost'`)
	shoot(b, "setup")
}
