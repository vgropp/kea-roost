# Kea configuration

[Back to the overview](../README.md)

What Kea needs so that Kea Roost can work with it. Kea Roost changes nothing in the
installation itself.

## kea-dhcp4

| Needed | For |
|---|---|
| a `control-sockets` entry of type `http` or `https` | everything |
| `libdhcp_lease_cmds.so`, `libdhcp_host_cmds.so` | leases and reservations |
| `libdhcp_subnet_cmds.so` | editing subnets |
| `libdhcp_class_cmds.so` | editing client classes |
| `libdhcp_ha.so` | HA state and actions |
| write access of the Kea user to `kea-dhcp4.conf` | saving changes |

Without a hook, the dashboard warns and the rest keeps working. Inside the `Dhcp4` block:

```json
"control-sockets": [
  {
    "socket-type": "http",
    "socket-address": "192.0.2.1",
    "socket-port": 8051,
    "authentication": {
      "type": "basic",
      "clients": [ { "user": "manager", "password": "change-me" } ]
    }
  }
],
"hooks-libraries": [
  { "library": "libdhcp_lease_cmds.so" },
  { "library": "libdhcp_host_cmds.so" },
  { "library": "libdhcp_subnet_cmds.so" },
  { "library": "libdhcp_class_cmds.so" }
]
```

Add the entries to existing lists, and keep the parameters a hook such as
`libdhcp_ha.so` already has. The socket can change the whole configuration, so let only
the host of Kea Roost reach its port. In `.env`:

    KEA_URL=http://192.0.2.1:8051
    KEA_USER=manager
    KEA_PASSWORD=change-me

Changes are saved with `config-write`: Kea rewrites its file with all default values,
and comments are lost. Editing a subnet keeps the reservations inside it. Writes are
refused while a binary option has no value, such as `vendor-encapsulated-options` given
as hex, because `config-write` would erase it.

## Reservations in the host database

Where the configuration file belongs to another system, such as a configuration
management that owns it, Kea can keep the reservations in a host backend instead, and
Kea Roost works in that backend. With `KEA_RESERVATION_TARGET=database` in `.env`, every
reservation is read and changed there and the configuration file is never written. The
hook `libdhcp_host_cmds.so` is needed as always, and the `Dhcp4` section needs a
`hosts-database` that the Kea user may write to:

```json
"hooks-libraries": [
  { "library": "libdhcp_host_cmds.so" }
],
"hosts-database": {
  "type": "postgresql",
  "name": "kea",
  "user": "kea",
  "password": "change-me",
  "host": "127.0.0.1"
}
```

The tables come from the schema of Kea: `kea-dhcp4-admin --dhcp4 --create-database`
creates them for this configuration, and `--test-database` shows that Kea reaches them.
Without a host backend every change of a reservation says so and nothing is changed at
all.

Kea holds reservations in both places when both are filled and lets the entry of the
configuration win, without ever comparing the two sources. Kea Roost lists both and
marks each one `config` or `database`. Those of the configuration are shown as they
are: they have no edit and no delete, because changing them would mean writing the file.
A reservation that collides with one of them is offered with a warning first, because
Kea would quietly ignore the new one.

An HA pair usually shares one host backend, so a reservation is written once, on the
primary, and every server reads it from there. The subnet, class and global option
editors are not part of this: they still change the running configuration and save it
with `config-write`.

## Global options

Options for every client, such as `domain-name-servers`, are edited above the subnets
on the Network page. A client class, subnet, pool or reservation that sets the same
option wins over them. A subnet that only inherits its gateway or DNS servers shows
them with the level they come from, and its edit form leaves the field empty with the
inherited value as a hint: saving never copies an inherited value into the subnet, and
clearing the field lets the subnet inherit again.

Kea has no command for this part of its configuration, so Kea Roost sends the whole
configuration with `config-set`, to the primary first and then to each peer, each
with its own configuration. Each server reloads completely and answers no DHCP request
for a few seconds; an HA pair synchronizes its leases again. Leases and reservations
stay, and Kea refuses an invalid option without changing anything. The dialog says
this before saving.

From Kea 3.0.4 on, Kea Roost checks the configuration with `config-test` first. Older
releases skip it, because there `config-test` left the HA listener closed (ISC issues
#4145 and #4616), and the dialog names those servers. A change starts only while
every HA server is in a normal state or in `partner-down`; otherwise the form says
which server to wait for. Each server is then given time to return to such a state
before the next one reloads, so the partners of a pair never reload at once. A server
that ends in `terminated` stops the change at once.

The configuration sent back holds what `config-get` returned, including the passwords
of databases and hooks in plain text, as Kea 3.0 reports them. Global options in
another option space, such as vendor options, cannot be edited here.

## Logging

The severity and debug level of Kea's loggers are set per server, under **Logging** on
its card on the Servers page, for DHCPv4 and DHCPv6 separately. The dialog lists the
loggers of the server with where they write. Admins can change their severity from
`FATAL` to `DEBUG` and, with `DEBUG`, the debug level from 0 to 99. They can also add
a logger such as `kea-dhcp4.packets` or `kea-dhcp4.leases`, or remove one. Where a
logger writes is never changed: a new logger writes where the main logger
`kea-dhcp4` or `kea-dhcp6` writes, and without any logger Kea logs at `INFO` to its
standard output.

![Logging dialog of a server with three loggers, their severity, debug level and output](screenshots/logging.png)

```json
"loggers": [
  { "name": "kea-dhcp4", "severity": "INFO", "output-options": [ { "output": "syslog" } ] },
  { "name": "kea-dhcp4.packets", "severity": "DEBUG", "debuglevel": 50,
    "output-options": [ { "output": "syslog" } ] }
]
```

Kea has no command to change its logging at run time, so this works like the
[global options](#global-options): the server reloads its whole configuration with
`config-set`, answers no DHCP request for a few seconds, and only that server
reloads. The same rules for `config-test` and HA states apply.

By default the change is not saved: after a restart Kea logs as its file says,
which suits a short look at the debug output. Tick *Save to the configuration file*
to keep it. A later change that Kea Roost saves, such as a new reservation, writes
the running configuration and thus the temporary log levels to the file as well. A
logger name that Kea does not use is accepted, but logs nothing; the result warns
about names Kea Roost does not know. The audit log marks temporary changes with
`(not saved)`.

## Client classes

Classes are edited on the Client classes page: their options, their `test` and
whether they support subnets and pools. Kea checks the test when it is saved. A
test may only name classes listed above it.

Kea calls a class that supports subnets and pools an *additional class*. It no
longer applies by itself where its test matches, only in the subnets and pools that
tick it. Reservations can use every class, additional or not.

Options win from weak to strong: global, class, shared network, subnet, pool,
reservation. So a class beats the global value, but not a value the subnet sets
itself. Two ways to give most clients one set of DNS servers and a few others another:

- **Simple:** set the usual DNS servers as a [global option](#global-options), and the
  other ones in a class such as `direct-dns`. Reservations only get the class, the
  subnet sets no DNS servers.
- **Per subnet:** a class `lan-dns` with the test `not member('direct-dns')` and the usual
  DNS servers, with *Supports subnets and pools* ticked. The subnet ticks it under *Classes for the
  whole subnet* in its edit form and sets no DNS servers itself.

  ```json
  { "name": "lan-dns", "test": "not member('direct-dns')",
    "only-in-additional-list": true,
    "option-data": [ { "name": "domain-name-servers", "data": "192.0.2.53" } ] }
  ```

  The flag is needed because Kea tests other classes before it looks up the
  reservation, so `member('direct-dns')` would always be false there. An additional
  class is tested afterwards, and only where a pool, subnet or shared network lists it.

Kea 3.0 renamed `only-if-required` to `only-in-additional-list` and
`require-client-classes` to `evaluate-additional-classes`. Kea Roost reads both and
writes the new names. The edit form of a subnet warns when the subnet sets an option
itself that one of its additional classes sets as well, because the subnet would win.
A class that a reservation, subnet or pool still uses cannot be deleted.

Additional classes can also be chosen for a single pool, under that pool in the edit
form of the subnet. The form only shows classes with *Supports subnets and pools*
ticked.

## Network boot (PXE)

A client that boots from the network needs the TFTP server (`next-server`) and the
boot file (`boot-file-name`). Both are under *Network boot (PXE)* in three places:

- **One device:** in its reservation, also when it is created from a lease or device.
- **Several devices:** in a client class, which needs no DHCP option then.
- **A whole subnet:** in the edit form of the subnet, for every client that no class or
  reservation gives something else.

A class reaches its clients in one of these ways:

| Clients | Class | Assign it |
|---|---|---|
| chosen devices | no test | in each reservation |
| every device of a kind, such as UEFI | a test | nowhere, it applies by itself |
| a subnet or pool | *Supports subnets and pools* ticked, with or without a test | in the edit form of the subnet |

*Fill in the test above for*, under *Network boot (PXE)* in the class dialog, writes
the test for PXE clients in general, BIOS, UEFI or iPXE. A class assigned by a reservation applies without looking at its test.
To give chosen devices a boot file by architecture, assign them a class such as `pxe`,
and list additional classes such as `pxe-uefi` in the subnet, with the test
`member('pxe') and option[93].hex == 0x0007`.

To serve BIOS and UEFI clients in the whole network, create two classes in this order,
both without *Supports subnets and pools*. The second one names the first, so Kea
refuses it as long as `bios` does not exist:

```json
"client-classes": [
  { "name": "bios", "test": "option[93].hex == 0x0000",
    "next-server": "192.0.2.5", "boot-file-name": "netboot.xyz.kpxe" },
  { "name": "uefi", "test": "not member('bios')",
    "next-server": "192.0.2.5", "boot-file-name": "netboot.xyz.efi" }
]
```

`uefi` then applies to every other client, also to ARM64, which needs a boot file of
its own.

These are fields of the DHCP answer, not options, and Kea orders them differently, from
weak to strong: global, shared network, subnet, class, reservation. So a class beats the
subnet here. If several classes apply, the first one that sets a field wins. New classes
are added at the end of the list, so create the class for iPXE before the one for PXE
clients in general, or iPXE loads itself again and again. The details of a client show
the values that win and where they come from.

The Network page shows the fields of a subnet and marks those it inherits from its shared
network or the global level. Kea Roost does not edit them on these two levels. In the edit
form, an inherited value is a hint in the empty field, and clearing a field lets the
subnet inherit again. A few clients look only at the options `tftp-server-name` and
`boot-file-name` (66 and 67); add those as DHCP options of the same class or reservation.

## kea-dhcp6

For [IPv6](ipv6.md), `kea-dhcp6` needs the same: a control socket with the same login on
a port of its own, such as 8052, `libdhcp_lease_cmds.so`, `libdhcp_host_cmds.so`,
`libdhcp_subnet_cmds.so` for editing subnets, and write access to `kea-dhcp6.conf`. A
subnet for clients on a local link also needs `"interface"`, or Kea cannot tell which
subnet a request belongs to. With `KEA_RESERVATION_TARGET=database` the IPv6
reservations go to the `hosts-database` of `kea-dhcp6` as well, and its configuration
file is not written either.
