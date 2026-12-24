# The home network and devices

Every app sits on a network of its own, and none is ever handed anything
under `/dev`. That is right for almost every app, and wrong for a few: a
smart-home controller has to hear the announcements the house's devices
make, and a Zigbee coordinator is a USB stick. Two grants open exactly that
much, one service at a time, each behind an operator's approval.

Neither is for an app's main service. A swap deploy runs two of it for a
moment, and two containers can't hold one address or one serial port. Both
go to a worker process (`processes`) or a sidecar (`aux`).

## A place on the home network

The simple way is an address from the router. The app's `fog.yaml` names
the worker process that does more on the home network, and says what it
does with it:

```yaml
homeNetwork:
  process: runtime
  why: Den finds Home Assistant, lighting systems, speakers and TVs on your network by itself.
```

The app's page in fog then has a **Home network** switch beside its
address. Turning it on is the whole job: fog gives the process a place
leased from the router, approves it as the operator's act, and redeploys.
Turning it off takes the place away and gives the address back. In the
spec, the switch writes:

```yaml
processes:
  - name: runtime
    command: ["./bin/runtime"]
    lan:
      lease: true
acknowledgeLanAccess: ["runtime"]
```

A leased place is acknowledged by the service's name, not by an address,
since the router chooses the address.

**How the lease works.** At deploy, fog asks the router's DHCP for an
address, as any machine joining the network would. It asks under a MAC
address fog made for that service, and the service keeps that MAC for good,
so asking again brings the same address back. The router lists the service
under the app's name (`app-service` when one app leases two places). The
container joins the LAN at that address and MAC. Fog renews the lease
every half of its time while the spec asks for it. It asks from the host's
interface, by raw packets, so the host's own DHCP client keeps its port. If
the router moves the service, fog starts the app again on the new address.
The address goes back to the router when the spec stops asking or the app
is deleted.

A network with no DHCP server can't lease. Give the service a fixed address
instead:

```yaml
processes:
  - name: adapters
    command: ["./bin/adapters"]
    lan:
      address: 192.168.1.240
acknowledgeLanAccess: ["192.168.1.240"]
```

The service keeps its place on the app's network — it still reaches the
app's database and sidecars by name — and joins the household LAN beside it,
at `address`, as a machine of its own. There it hears and answers what never
crosses a router: mDNS (Bonjour, HomeKit, AirPlay, Matter), SSDP (DLNA,
UPnP), and plain broadcasts. Devices on the LAN can open connections to it
on any port at that address, with nothing published on the host.

Its default route is the LAN's: discovery libraries send their queries out
of whichever interface carries the default route, and it has to be that one.
So it reaches the Internet as itself, not through the server, and it reaches
fog (`host.docker.internal`, `fog.<domain>`) by the app network's gateway.

**Choosing a fixed address.** Pick one inside the server's own network that the
router will never hand out: outside its DHCP range, or reserved there. Fog
checks what it can — the address is on the server's network, is not the
server's or the router's, and no other app's service holds it — and cannot
know what the router knows. Two machines on one address make both
unreachable in ways that are slow to diagnose.

**What it costs.** A service on the LAN can see and talk to every device on
it: printers, cameras, the router's admin page. It is no longer behind the
isolation that keeps one app from another's traffic. The import review says
so, and the deploy is refused until an operator approves each address.

**How it is made.** Fog creates one Docker network, `fog-lan`, the first
time an app needs it: a macvlan on the interface the server's default route
leaves by, on that interface's subnet. Compose never creates or removes it.
Two consequences of macvlan:

- The service and the server cannot reach each other by their LAN addresses
  (they talk over the app's network instead). Other machines reach both.
- Each service appears on the LAN with a MAC address of its own. A
  hypervisor that pins a VM to one MAC drops its traffic: on Proxmox, leave
  the firewall's MAC filter off for the VM's network device. Wi-Fi
  interfaces don't carry macvlan at all.

It needs Docker 28 or newer (for `gw_priority`), and a server that moved to
another network needs `fog-lan` removed once (`docker network rm fog-lan`,
with the apps on it stopped): fog refuses to reuse one made for another LAN.

A sealed app (`network: sealed`) can't ask for it.

## A device

```yaml
aux:
  - name: zigbee2mqtt
    image: ghcr.io/koenkk/zigbee2mqtt:2.14.3
    devices:
      - path: /dev/serial/by-id/usb-Nabu_Casa_SkyConnect_v1.0_3a8f-if00-port0
        mount: /dev/ttyACM0
acknowledgeDevices:
  - /dev/serial/by-id/usb-Nabu_Casa_SkyConnect_v1.0_3a8f-if00-port0
```

`path` is the device on the host and `mount` where the service sees it
(left out: the same path). Only two kinds are ever handed out:

| Kind | Paths |
|---|---|
| A serial adapter | `/dev/serial/by-id/<name>`, `/dev/ttyUSB<n>`, `/dev/ttyACM<n>` |
| A GPU render node | `/dev/dri/renderD<n>` |

Prefer the `by-id` name for a serial adapter: `ttyUSB0` is whichever adapter
was plugged in first, and `by-id` follows the adapter itself. `ls -l
/dev/serial/by-id` on the server lists them. At each deploy fog follows the
name to what it really is and refuses anything that isn't a serial or render
character device, so a name can't be made to lead to a disk. Disks, memory,
input devices and everything else under `/dev` stay the host's; a volume
still can't bind `/dev`.

The service is added to the group that owns the device's node (`dialout`,
`render`), so it opens the device without running as root. One device goes
to one service.

A device that isn't plugged in is a wait, not a failure: the deploy stops
with "device … is not plugged in" and the app starts once it is back and
deployed again, as an app waits for a NAS share.

**Running in a VM.** The device has to exist in the machine fog runs on. On
Proxmox, pass the USB device through to fog's VM (Hardware › Add › USB
Device, by vendor and device ID so it survives a replug).

## Approvals

The `acknowledge…` lists are what a spec asks for. Like host folders and raw
sockets, they become approvals only when an operator saves them in the spec
editor (App access › Home network and devices), turns on an app's Home
network switch, or confirms an import's review. Every deploy checks what the revision's services ask for against the
approvals as they stand, so a manifest that moves a service to another
address, or names another device, does not deploy until someone has said
yes to that address and that device.
