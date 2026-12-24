# Devices

[Back to the overview](../README.md)

![Devices on the network with reservation state, WiFi access point and last seen time](screenshots/devices.png)

The devices page lists what is on the network without a reservation for its MAC or
address; a filter adds the reserved ones. Devices are marked current (seen within 15
minutes), recent (last day) or stale; the filter for the last day includes the current
ones. An address used by another device than the reserved one is marked as a MAC
mismatch. **Reserve** opens the reservation dialog with
address, MAC and name filled in; a conflict shows while typing.

![Dialog for a new DHCP reservation showing an address conflict](screenshots/reservation-dialog.png)

The data comes from two optional integrations, and the page exists only with at least
one of them. Only devices inside a configured subnet are listed. If a source is
unreachable, only its part is missing.

## arpmonitor

[arpmonitor](https://github.com/vgropp/arpmonitor) records MAC and IP addresses from
ARP traffic, so it also finds wired and static devices that Kea knows nothing about.
From neighbor advertisements it learns their IPv6 addresses as well: the devices page
shows them beside the IPv4 address, without link-local ones, and an
[IPv6](ipv6.md) lease whose MAC Kea does not know gets it from there.
It resolves names through DNS and knows when a device was first and last seen. Run it
with `--arp-scan-interval=5m` to also find silent devices and to make the last seen
time reflect what is online right now.

`ARPMONITOR_URL` is the base URL, for example `http://host.docker.internal:8253`.
The [Settings](configuration.md#settings) page sets how far back Kea Roost looks; the
`--retention-days` flag of the monitor decides how far back there is data.

## openwrt-ap-dashboard

[openwrt-ap-dashboard](https://github.com/vgropp/openwrt-ap-dashboard) collects the
WiFi clients of several OpenWrt access points. With `APDASHBOARD_URL` set, the devices
and leases pages show the access point and signal of WiFi clients, with the network in
the tooltip. A connected client counts as seen now, and clients the monitor does not
know get their own entry.

### Disconnecting WiFi clients

By default Kea Roost only reads from the dashboard. To disconnect clients, give both
the same secret: `BACKEND_API_TOKEN` of the dashboard, next to its
`BACKEND_READONLY_HOST`, and `APDASHBOARD_TOKEN` of Kea Roost. Admins then get a
**Disconnect** button on the devices page, and so do programs with an
[API token](api.md) of the scope `disconnect`. Each use is in the audit log.

The button only shows for clients the dashboard saw within the last 5 minutes, as it
keeps listing those that left.

The access point drops the client but does not block it, so most devices reconnect
within seconds. That helps a device that clings to a distant access point; it does not
keep anybody out. If `APDASHBOARD_URL` is plain HTTP, the token travels unencrypted, so
keep that connection on the Docker host or a trusted network.
