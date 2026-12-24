# API tokens

[Back to the overview](../README.md)

A token lets a program read from Kea Roost without an account, for example the
[Home Assistant integration](https://github.com/vgropp/kea-roost-ha). Admins create and
delete tokens under API tokens on the Settings page.

![API tokens on the Settings page](screenshots/tokens.png)

The token is shown once, when it is created. Kea Roost keeps only a hash of it, in
`tokens.json` in the data volume. The program sends it with every request:

    curl -H "Authorization: Bearer kr_..." https://roost.example.com/api/devices

## Scopes

A token opens these routes and nothing else:

| Route | `read` | `disconnect` |
|---|---|---|
| `GET /api/meta`: version and what is configured | yes | yes |
| `GET /api/dashboard`: state of the Kea servers, usage of the address pools, and warnings | yes | yes |
| `GET /api/devices`: [devices](devices.md) with lease, reservation and access point | yes | yes |
| `GET /api/leases`: IPv4 leases with reservation and access point | yes | yes |
| `GET /api/dhcp6/leases`: IPv6 leases, HTTP 404 without a DHCPv6 server | yes | yes |
| `POST /api/wifi/{mac}/disconnect`: [disconnect a WiFi client](devices.md#disconnecting-wifi-clients) | no | yes |

- A wrong or deleted token gets HTTP 401, a route outside the scope HTTP 403.
- `GET /api/devices` answers 404 if neither arpmonitor nor openwrt-ap-dashboard is configured.
- `GET /api/dashboard` leaves out the configuration that a signed-in user sees there, such as
  options, boot files and the URLs of Kea. The text of a warning can name the address of a
  server that does not answer.
- What a token changes is in the audit log as `token:<name>`, and so are its creation
  and deletion.

A token does not expire, and it does not belong to the admin who created it: it still
works after that account is deleted or gets a new password. Delete a token that is no
longer needed; that applies at once. Send tokens over HTTPS only.
