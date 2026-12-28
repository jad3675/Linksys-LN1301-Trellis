# Trellis

Trellis turns a set of OpenWrt access points into one managed mesh Wi-Fi
network. It's a single Go daemon plus a few small scripts. Everything else
(the kernel, drivers, hostapd, netifd, batman-adv) is stock OpenWrt.

- **Primary and members.** One node is the primary. It holds the
  configuration, serves the admin UI and hands the configuration to every
  other node. Members follow it. There is no external controller.
- **Adoption with a button.** Flash a node, power it on, press the WPS button
  on the primary (or click "Add node"). The new node finds the primary over
  Ethernet or over the air and joins.
- **Any member can take over.** Every node keeps the full configuration. If
  the primary dies, the mesh keeps running on its last configuration and you
  promote any member from its own status page. If the old primary comes back,
  it steps down on its own.
- **Backhaul:** 802.11s mesh links with batman-adv routing over them. Wired
  backhaul works too, and several nodes can be wired into the same LAN at
  once (batman-adv bridge loop avoidance). Routing is BATMAN_IV (packet
  delivery) by default, or BATMAN_V (estimated throughput), switched for
  the whole network from the Radios page and switched back automatically
  if the mesh does not reform.
- **Roaming:** 802.11r (fast transition), 802.11k and 802.11v on every SSID,
  with every node's access points advertised as neighbours. Fast transition
  can be turned off per network, and each client shows whether it uses it.
- **Radio management.** Airtime per radio, a channel survey of every node
  with a channel and transmit power plan applied live (clients follow the
  channel switch), a backhaul channel suggestion, radar detection,
  sticky-client detection and polite 802.11v steering, and each client's
  airtime cost and signal history. See
  [Radios](#radios-airtime-channels-and-steering).
- **Alerts.** Events to your phone (ntfy), Discord, Slack or any webhook,
  with retries and a rate limit. See [Alerts](#alerts).
- **Configuration history.** Every change with who or what made it and
  what it changed; restore any version, export and import. See
  [Configuration history](#configuration-history).
- **Speed tests.** Throughput and latency (idle and under load) between any
  two nodes over the mesh, and from any phone or laptop to the node it's
  on, so you can tell a weak Wi-Fi link from a weak mesh hop from a slow
  internet line. See [Speed tests](#speed-tests).
- **Troubleshooting tools.** Ping, mtr-style trace, DNS lookup and TCP
  port check from any node, mesh ping and trace between nodes, and "which
  node is this device on" by IP, MAC or name, with live output in the web
  UI and the app. See [Tools](#tools).
- **Device history.** Two weeks per device: where it was each hour and how
  well it heard the network, every connect, drop, roam and steering
  request, in about a hundred kilobytes. See [Device history](#device-history).
- **Firmware slots.** The node's two firmware slots are shown and can be
  switched from the UI, and new firmware boots on probation: a node that
  can't rejoin the mesh goes back to its previous firmware by itself. See
  [Firmware slots](#firmware-slots-and-automatic-fallback).
- **VLANs:** each SSID can go to its own VLAN. VLANs are carried tagged on
  every Ethernet port and across the mesh.
- **Staged changes.** Changing the mesh channel or key updates the members
  first and the primary last. A member that can't reach the primary after a
  backhaul change falls back to the previous one.
- **Visibility.** The admin UI shows a live topology map, every client
  with the node it's on, Wi-Fi or cabled into a node's spare ports (IP and
  name learned passively from the client's own ARP and DHCP traffic),
  roams, an event log, and per-node graphs: clients, client
  traffic, backhaul and wired throughput, CPU and memory, and each mesh
  link's quality, signal and PHY rate (last hour at 10 s, last day at 1 min).
- **Upgrades from the UI.** Upload a sysupgrade image to the primary; it
  checks it with the device's own `sysupgrade -T`, then upgrades the
  members one at a time (furthest from the wired network first, each
  confirmed back on a new boot before the next) and itself last.
- **SNMP.** Every node runs net-snmp with the standard MIBs plus
  [TRELLIS-MIB](mibs/TRELLIS-MIB.txt) (radios, mesh links, clients, and
  every node and device in the network, served by any node). SNMPv3 authPriv by default, v2c optional and
  limited to listed sources. The primary sends traps for node down/up,
  backhaul degraded/recovered, joins, removals, primary changes, radar,
  applied radio plans, configuration restores, firmware fallbacks and mesh
  routing switches (completed or switched back). A
  Zabbix template pair is in [zabbix/](zabbix/): link one host to the
  network and it creates a host per node, and follows the devices you
  name (gone missing, weak signal, dropping off).
- **Diagnostics.** Download a bundle (.tar.gz) of logs, system, network,
  Wi-Fi and mesh state and configuration for one node or every node, from
  the web UI, the app or `trellis diag`. Keys, passwords, SNMP secrets and
  password hashes are replaced with `<redacted>` on each node before
  anything leaves it, so a bundle can be shared.

![Radios tab: insights, channel plan and survey](docs/screenshots/web-radios.png)

More in [Screenshots](#screenshots).

Trellis assumes there's a real router upstream (a MikroTik, pfSense or
similar) that handles DHCP, DNS and the firewall. Trellis nodes are access
points: they bridge everything and get their own address by DHCP.

## Status

> **Running on real MX4300s** (two nodes, wired and wireless adoption,
> 802.11s backhaul). Beyond that, here is what the test suite covers:
>
> - **In-process integration tests** cover the control plane: adoption,
>   approval, sync, rename, promotion and step-down, removal, the staged
>   backhaul rollout and member rollback, and the admin API's auth and
>   CSRF rules.
> - **UCI output** was applied with the real OpenWrt 25.12.6 `uci` binary.
>   It runs without errors, and re-rendering then re-applying gives
>   byte-identical files.
> - **The built image's own aarch64 binaries** were run under emulation as
>   two nodes in separate network namespaces. One node adopted the other
>   over UDP discovery and mutual TLS, an SSID change propagated, the
>   member was promoted and the old primary stepped down, and removal sent
>   the node back to seeking.
>
> - **SNMP** was checked end to end with the real OpenWrt `snmpd` and init
>   script: the rendered UCI produces the intended `snmpd.conf`, an SNMPv3
>   walk returns TRELLIS-MIB through `trellis snmp-pass`, and wrong keys,
>   unlisted v2c sources, wrong communities and SNMPv1 are all refused.
>   Traps were decoded by an independent v2c and v3 (SHA-256/AES) receiver.
> - **The Zabbix templates** pass Zabbix 7.0's own import validator and
>   trigger expression parser, and every trigger's item references resolve.
>
> Read [docs/FLASHING.md](docs/FLASHING.md) before flashing. The MX4300's
> A/B partitions make recovery easy.

Target hardware: Linksys MX4300 (LN1301). Any OpenWrt device with a 5 GHz
radio should work. Tri-band devices get a dedicated backhaul radio; on
dual-band devices the mesh shares the 5 GHz radio with clients.

## Quick start

1. Build the image (`scripts/build-image.sh`) or download it from the
   releases page. You need `openwrt-25.12.6-trellis-qualcommax-ipq807x-linksys_mx4300-squashfs-factory.bin`.
2. Flash every node. See [docs/FLASHING.md](docs/FLASHING.md).
3. Plug the first node into your LAN. It gets an address from your router
   (look for hostname `trellis-xxxxxxxx` in the DHCP leases). Browse to
   `https://<that address>/`, accept the self-signed certificate and fill in
   the setup form. That node is now the primary.
4. Power on the next node, near the primary or on Ethernet. Press the WPS
   button on the primary (or click **Add node**). The node joins within a
   few seconds and shows up on the dashboard.
5. Move the node where you want it. Done.

## Android app

`android/` holds a native admin app with the same features as the web UI.
It pins node identities instead of fighting certificate warnings. Release
builds attach `trellis-admin*.apk`. See [android/README.md](android/README.md).

## Status light (MX4300)

| Light | Meaning |
|---|---|
| Blue, slow blink | Not in a network yet: waiting to be adopted |
| Green, fast blink | Primary with the adoption window open |
| Blue, solid | Healthy |
| Red, slow blink | Can't reach the primary, or the last change failed to apply |

## Buttons

- **WPS, short press, on the primary:** opens the adoption window for 2
  minutes.
- **Reset:** stock OpenWrt behaviour. A short press reboots. Holding it 5+
  seconds does a factory reset, which also wipes Trellis state.

## Command line (SSH or serial)

```
trellis status          # this node: role, version, backhaul, neighbours
trellis nodes           # all nodes (on the primary)
trellis adopt [secs]    # open the adoption window; `trellis adopt stop`
trellis promote         # make this member the primary
trellis leave           # forget the network, wait to be adopted again
trellis passwd          # reset the admin password (on the primary)
trellis render          # show the uci batch this node would apply
trellis clients         # every client (Wi-Fi and wired) and its node (on the primary)
trellis upgrade FILE    # upgrade every node to FILE, the primary last (on the primary)
trellis upgrade status  # rollout progress; `trellis upgrade cancel` stops after the current node
trellis events          # node down/up, backhaul health, joins (on the primary)
trellis diag [all|NODE] # save a diagnostic bundle to /tmp (secrets redacted)
logread -e trellis      # daemon log (failures at err, the rest at info)
```

SSH: before a node joins a network it behaves like stock OpenWrt (root, no
password, LAN only). After it joins, password login is turned off. Add your
public key under **Settings → SSH access** and it goes to every node.

## Upgrading

From 0.3.0 on: **Firmware** in the admin UI. Upload the
`*-squashfs-sysupgrade.bin` from a release, check what the node's own
`sysupgrade` says about it, and start. Members are upgraded one at a time,
the ones furthest from the wired network first, so no node reboots while
another is downloading through it. A member counts as done when it reports
from a new boot; a failure or a 15-minute timeout stops the rollout. The
primary goes last if you ask it to. Settings are kept everywhere.

**Only Trellis images (0.6.0 on).** The build marks each sysupgrade image
in its metadata, and a node refuses one without the mark, so a stock
OpenWrt image can't take nodes out of the network by accident. The image
card shows the Trellis version; an older one than the primary runs gets a
downgrade warning. To leave Trellis on purpose, run `sysupgrade` over SSH.
Releases up to 0.5.0 aren't marked, so 0.6.0 nodes won't take them.

**New OpenWrt point releases** come to you: every Monday a workflow checks
downloads.openwrt.org and, when a newer 25.12.x is fully published for this
board, opens a pull request bumping `openwrt/release` and builds it. Try its
image on one node, merge, then release. For the pull request to be opened,
enable *Settings → Actions → General → Allow GitHub Actions to create and
approve pull requests* on the repository.

Nodes running 0.2.0 or older can't take remote upgrades: upgrade those
once by hand (`scp -O` the image, `sysupgrade -v` it).

### Firmware slots and automatic fallback

The MX4300 (and the rest of Linksys's MX line) has two firmware slots.
`sysupgrade` always writes the one not running and boots it next, so the
previous firmware stays in the other slot. Each node card shows both slots,
the version in each, which one runs and which boots next, and has a **Boot
slot N** button to switch (the node is offline for about two minutes).
Trellis refuses to boot a slot that holds no known Trellis firmware unless
you confirm it: that slot may hold the original Linksys firmware, which
takes the node out of the mesh.

From 0.9.0 on, new firmware boots **on probation**. The Linksys bootloader
counts boots and goes back to the other slot after three that don't reset
the counter; stock OpenWrt resets it at the end of every boot, so that only
catches firmware too broken to finish booting. Trellis instead leaves the
counter alone on the first boots of new firmware and resets it once the
node has proved itself: a member once it has synced with the primary and
applied the current configuration, the primary once a member reports to
it. If that hasn't happened within 15 minutes, a small watchdog (shell, so
it works even if the Trellis daemon itself is what's broken) switches back
to the previous slot and reboots. A crash or hang before that is left to
the bootloader's own count. Either way the primary raises a **firmware
fell back** event, alert and SNMP trap naming both versions, and the slot
shows *did not come up*. If it was the primary that fell back, it comes up
with the configuration its old slot last saw; it then takes the newer one
back from its members, so changes made in between aren't lost.

Booting the other slot from the UI is itself a trial when that firmware is
0.9.0 or later: if it can't rejoin either, the node comes back.

The first upgrade *to* 0.9.0 isn't protected this way: it's installed by
the older version, which doesn't set up a trial. Protection starts with
upgrades from 0.9.0 on.

**Scheduling (0.5.0 on).** Choose **Later** instead of **Now** to run the
rollout at a set time, such as 3:00 overnight, up to 7 days ahead. From a
shell: `trellis upgrade FILE --in 7h` or `--at 2026-12-17T03:00:00-05:00`.
The Firmware page shows the schedule, a countdown and the primary's own
clock and when NTP last confirmed it (with a warning if it hasn't in the
last 30 minutes); **Cancel schedule**
drops it. The schedule is kept in RAM alongside the image, so if the primary
reboots first, nothing happens. If the clock is more than an hour past the
set time when the primary checks it (the clock jumped, or the service was
stopped), the rollout is skipped and logged rather than run at the wrong
time of day.

## Radios: airtime, channels and steering

The **Radios** tab (app: **More → Radios**) is where the Wi-Fi itself is
managed. The overview shows its most important findings as **Insights**.

![Overview with insights](docs/screenshots/web-overview-insights.png)

**Airtime.** Every radio shows how busy its channel is over the last
10 seconds, split into its own traffic and everything else: neighbours'
networks and interference. All nodes share the backhaul channel, so each
hears the others talking; Trellis estimates that part from what each node
it hears sends, shows it separately (grey) and only warns about what's
left, traffic from outside the mesh. The node's **Graphs** keep the
history.

**Hands off.** One switch at the top of **Radios** stops everything
Trellis does to the radios and clients on its own: steering requests,
client measurements, the nightly survey and its plan. Steering still shows
what it would have done, and surveys or plans you start yourself still
work. When something misbehaves, turn it on: if the problem stays, it
isn't the automation.

**Channel survey.** **Survey now** has each node in turn scan its client
radios for a few seconds (clients may notice a short pause) and records
the networks around it and how busy each channel is. With **Include the
backhaul radio** it scans the mesh radio too, which drops that node's mesh
links for a few seconds. A survey can also run every night at a set time.
The nodes have no battery-backed clock, so the nightly survey waits until
ntpd has confirmed the time; the Firmware page shows when it last did.

**Channel plan.** After a survey Trellis proposes a channel for every
client radio. It weighs the networks each node hears, the measured busy
time, and how strongly your own nodes hear each other: two nodes that hear
each other well should not share a channel. It prefers to leave radios
alone and only calls a plan worth applying when the gain is clear.

- Moves to a non-DFS channel are made with a channel switch announcement:
  connected clients follow the radio and are not dropped.
- A move onto a DFS channel restarts that radio: it must listen for radar
  for about a minute first. **Apply clear improvements automatically**
  never makes a DFS move by itself.
- If radar moves a radio, the event is recorded and the planner avoids
  that channel on that node for a week.
- The backhaul channel is shared by every node, so it is only ever a
  *suggestion*, and applying it is the usual staged backhaul change.

**Transmit power.** With every radio at full power, each node's cell is as
big as it can be: neighbouring cells overlap, nodes on the same channel
hear each other, and a phone sees a far node "well enough" and never
leaves it. The plan also proposes lower power where nodes are close
together (judged from how strongly they hear each other), but never so low
that a client with no closer node would drop below a usable signal; if
one does, it proposes power back. Cuts are measured from the power each
radio actually runs at when uncapped, which Trellis measures itself: the
regulatory figure the driver lists is often a few dB higher than the radio
ever transmits. Power changes are made live. If a radio's
driver ignores the setting, the Radios page says so and the planner leaves
that radio alone. **Reset power to maximum** undoes all of it; **Plan
transmit power** can be turned off.

**Neighbour lists (802.11k).** With fast roaming on, every access point
tells clients about every other node's access points on the same network,
so clients that roam on their own pick a sensible next node.

**Fast transition (802.11r).** With fast roaming on, every secured network
also offers 802.11r, which cuts the gap when a device moves between nodes
from a few hundred milliseconds to tens. The key holders are derived from
the network's passphrase, so it works across nodes for WPA2 and WPA3
alike. A client that connected using it gets an **11r** badge (read from
the Mobility Domain element in its association request); its roams are
marked *fast roaming* in its history. Some older devices mishandle networks
that offer it, so each network has a **Fast roaming (802.11r)** switch that
turns it off there while keeping 802.11k/v. A device that keeps dropping
and reconnecting raises an insight, which points at this switch when the
device doesn't use 802.11r on a network that offers it.

**802.11b compatibility.** Some devices only listen for 802.11b beacons on
2.4 GHz and can't see a network that doesn't send them: pet trackers that
detect home by Wi-Fi (Tractive's Power Saving Zone, for one) and some
older IoT gadgets. OpenWrt's default offers OFDM rates only, with beacons
at 6 Mbps, which such a device cannot decode. **Settings → Client radios →
802.11b compatibility** chooses:

| Setting | 2.4 GHz rates | Beacons |
|---|---|---|
| On: 5.5 and 11 Mbps (default) | 5.5 and 11 Mbps CCK plus all OFDM rates | 5.5 Mbps |
| On: all rates | 1 to 54 Mbps | 1 Mbps: the longest reach, about six times the airtime per beacon |
| Off | OFDM only (6 to 54 Mbps) | 6 Mbps |

5 GHz has no 802.11b and is unaffected. Clients that support OFDM keep
using it whatever the setting; only beacons and the lowest rates change.

![Settings: client radios and 802.11b compatibility](docs/screenshots/web-settings.png)

**Client steering (802.11v).** Some clients stay connected to a distant node
at a poor signal when a closer one is available. Trellis flags these as
**sticky** and can ask them to move:

- It looks for a node that would be clearly better (8 dB or more), from
  what the client itself reports (802.11k beacon reports) or how well other
  nodes hear it. The condition must hold for 30 seconds.
- Clients that are busy (more than 2 Mbit/s), that only just connected or
  that don't support 802.11v are left alone.
- The request is a polite BSS transition request. Nobody is disconnected.
  A client that ignores three requests is left alone for a day; requests
  back off from 2 minutes to an hour.
- **Band steering** (off by default) does the same for strong 2.4 GHz
  clients that are known to support 5 GHz. 2.4 GHz-only devices are never
  touched.

![Per-node airtime, a node's survey, steering decisions and settings](docs/screenshots/web-radios-steering.png)

Steering starts in **Observe** mode: Trellis records what it *would* ask,
and asks sticky clients for beacon reports (a measurement that doesn't
disturb them), but never asks anyone to move. Watch the decisions for a
few days, then switch it **On**. Every decision and its outcome is listed,
and each client's page in **Clients** shows its signal history, roams,
capabilities (Wi-Fi generation, 802.11k/v) and its **airtime cost**: how
many milliseconds of airtime each megabyte costs. A slow, distant client
can cost twenty times more than a nearby one, and everyone on that radio
waits for it.

![Client detail: signal history with the moment it moved, steering record](docs/screenshots/web-client.png)

### Mesh routing: BATMAN_IV or BATMAN_V

batman-adv can route by two measures, and the choice is network-wide:

- **BATMAN_IV** (the default) picks the path that delivers the most
  packets. A slow rate keeps a weak link reliable, so a direct link at
  -88 dBm running at 30 Mbit/s can beat two hops through a node in between
  that each run at 800.
- **BATMAN_V** (experimental) picks by estimated throughput: the weakest
  link of a path, halved at every node that forwards on the same radio. It
  takes the two fast hops. It measures each link with small probe packets
  (two every half second when the link is idle), which ath11k turns into a
  real rate estimate within a couple of seconds.

**Radios → Mesh routing** shows the algorithm, what each node runs, and a
**preview**: each node's path to the wired uplink now, and the one BATMAN_V
would take, with estimated throughput. Link estimates come from BATMAN_V
itself once it runs; under BATMAN_IV from the rate the link last carried
data at, or from its signal if it has carried none yet.

![Mesh routing: what changes under BATMAN_V](docs/screenshots/web-routing.png)

Switching is a backhaul change: nodes on different algorithms still peer
over 802.11s but don't route for each other. So:

1. Members switch first and the primary last, as for a channel change. A
   member that can't reach the primary afterwards falls back on its own.
2. The primary watches the switch. Every member that was online when it
   started must report on the new algorithm within about six minutes
   (staged hold, the members' verification window and two minutes of
   slack). If one doesn't, the primary switches the whole network back,
   records it in the history as a *routing rollback* and raises a
   **Mesh routing switched back** alert naming the nodes that didn't make
   it. A completed switch raises **Mesh routing switched**.
3. A node that was off during a switch comes back on the old algorithm. It
   still peers over 802.11s but has no batman neighbours, which only
   happens when the algorithms differ. After five minutes without the
   primary it tries the other algorithm, and keeps alternating until it gets
   through. Once its document agrees with what it is running, it follows
   the document again.

Switching back to BATMAN_IV works the same way. A restore or an import that
changes the algorithm is watched in the same way too.

![A switch in progress, with its automatic deadline](docs/screenshots/web-routing-switching.png)

Under BATMAN_V there is no TQ (delivery) figure. Mesh links show the
estimated throughput instead, in the topology, on the node cards, in the
graphs and over SNMP. **Graphs** shows link quality as the algorithm
measures it, the current one first: estimated throughput under BATMAN_V,
TQ under BATMAN_IV. A window that spans a switch shows both, each where it
has data, with the switch marked on the mesh charts (while the primary
still has the event; its event list starts over when it restarts).

![Mesh link charts across a switch to BATMAN_V](docs/screenshots/web-graphs-mesh.png)

## Speed tests

**Nodes → Mesh speed** measures the path between two nodes: the first
pulls from and pushes to the second for 8 seconds each way, on four
streams over the nodes' own TLS connection, while timing small requests
alongside. The result is throughput both ways, latency idle and under load,
and the route batman-adv was using at the time: a direct mesh link, or
the nodes it went through, with each hop's signal and delivery rate
(BATMAN_IV) or estimated throughput (BATMAN_V). **Test every
node to …** runs each node against the primary in turn. Wi-Fi clients on a
node share what its path to the wired node can carry, so this is the
ceiling for everyone on it.

**Clients → Test this device** (app: **Test this phone**) works out which
node the device you're using is on and opens a test page served by that
node itself, over plain HTTP, so the browser measures the Wi-Fi link and
nothing else: no encryption overhead, no mesh, no internet. Compare it with
the mesh test from that node and an internet speed test:

- Wi-Fi fast, mesh fast, internet slow: the line or the router upstream.
- Wi-Fi fast, mesh slow: that node's backhaul (move it, or wire it).
- Wi-Fi slow: distance, walls or a crowded channel (see Radios).

The page needs a pass the primary hands out; it lasts 15 minutes and is
only good on the node it was issued for. One device at a time per node.

![Mesh speed results between nodes](docs/screenshots/web-mesh-speed.png)

## Tools

**Tools** (app: **More → Tools**) runs a check from whichever node you
pick, so you can see the network the way a device in that room does:

| Tool | What it tells you |
|---|---|
| Ping | Loss, minimum/average/maximum round trip and jitter (the average change between consecutive replies). Count, interval, payload size and "don't fragment" are adjustable; a large size with don't fragment finds the path MTU. |
| Trace | Every hop to the target with its loss and latency, mtr-style: each round probes all hops again and the table fills in as it goes. Loss at one middle hop that doesn't carry on to the hops after it is a router that answers probes slowly, not a problem. |
| DNS lookup | Asks a server directly (the node's own, normally your router, unless you name one) for A, AAAA, CNAME, MX, NS, PTR, SOA, SRV or TXT, with the answer code and time. A truncated answer is asked again over TCP. Enter an IP address with PTR for a reverse lookup. |
| Port check | Whether something accepts a TCP connection on a host and port, and how long the handshake took. |
| Mesh ping, mesh trace | Between two nodes over batman-adv itself, beneath IP: whether the mesh path works even when addresses or routing don't, and which nodes a packet passes through. Mesh addresses are shown with node names. |
| Find device | Which node a device is on now, on which band and at what signal, or on which Ethernet port, by IP address, MAC address or (part of) its name. Devices not connected now show where they were last seen in the past two weeks. |

Output appears as it comes, and a run can be stopped. The tools are
built into the daemon (no shell, nothing installed): targets must be an IP
address or a host name, a ping is at most 100 packets no closer than
0.2 s apart and 1472 bytes, a trace at most 20 rounds and 30 hops, and
every run stops after 90 seconds (a longer ping once its packets have
been sent). One run per node at a time. The primary
keeps the last 20 runs, with their output, until it restarts; picking one
puts its settings back in the form. Runs on a member are relayed over the
nodes' own TLS connection, and a member checks the request itself rather
than trusting the primary did. Nodes on firmware before 0.11.0 don't have
the tools; upgrade them first.

![A trace from a node](docs/screenshots/web-tools-trace.png)

## Device history

Every device's page in **Clients** shows its last two weeks: per hour,
which node it was on and its weakest, typical and strongest signal (a bar
per hour, coloured by node), and below that every connect, departure,
drop, roam (and whether it used fast roaming), band change and steering
request. Devices not connected right now are listed under **Recently
seen**, with their history one click away.

It stores events and hourly summaries, not every reading: about 140 KB for
60 devices over 14 days, saved compressed to the primary's flash once an
hour and when it stops. It's capped at 300 devices and 2 MB; the oldest
days go first and devices not seen in two weeks are dropped. The page shows
how much it takes. History lives on the primary: if another node takes
over, its history starts from there.

![Two weeks of a phone's signal by hour, and its events](docs/screenshots/web-device-history.png)

## Alerts

**Alerts** sends events where you'll see them: **ntfy** for push
notifications on your phone (install the ntfy app, subscribe to a
hard-to-guess topic on ntfy.sh or your own server, paste its URL),
**Discord** or **Slack**-style webhooks, or a plain **JSON webhook** for
anything else. Each target chooses its events; by default node down and up,
backhaul degraded, primary changed, failed upgrades, radar, applied radio
plans, configuration restores and mesh routing switches. A link sitting on
the signal or TQ threshold alerts once: it must clear the threshold by 3 dB
(or 10/255 TQ) to count as recovered, judged on the median of its readings
over 90 seconds. Only links that carry traffic alert: a weak link that no
route has used steadily in the last 10 minutes raises nothing (an alert
already raised clears), since the mesh routes around it. A route that
touches a weak link for a second or two doesn't count. Such links are listed under Insights,
drawn dotted in the topology and marked "no route" on the node cards. **Send test** checks a target before or
after saving.

The primary sends alerts, and after a failover the new primary does. A
failed send is retried for about 45 minutes; each target gets at most 30
alerts an hour, so a flapping node can't flood your phone (the next alert
says how many were held back). The page shows each target's last success
or error. Webhook URLs are secrets: they're redacted from diagnostics and
the configuration history.

![Alerts](docs/screenshots/web-alerts.png)

## Configuration history

**Settings → Configuration history** lists every version of the network
configuration with when it changed, who or what changed it (you, an
adoption, the nightly channel plan, a backhaul suggestion, a restore) and
what changed, with secrets shown only as "changed". **Restore…** shows what
restoring a version would change and applies it as a new version. Nodes
that joined since keep their settings, nodes that left aren't brought back,
and the admin password isn't touched.

**Export** downloads the whole configuration as a backup, including Wi-Fi
and mesh keys and SNMP credentials, so keep it somewhere safe. **Import**
applies an export the same way as a restore, after showing what it would
change. The history is kept on the primary (the last 60 versions).

![Configuration history](docs/screenshots/web-history.png)

## Troubleshooting

**Download logs** is on every node card, on **Events** (all nodes at once)
and on a member's own page; in the app it's **More → Diagnostics**. From a
shell, `trellis diag all` writes the same bundle to `/tmp`.

A bundle has one folder per node:

| Folder | What's in it |
|---|---|
| `logs/` | `logread` (syslog: Trellis, hostapd, netifd, kernel), `dmesg`, and any kernel crash record kept in pstore |
| `system/` | release, uptime, load, memory, processes, disk, installed packages, U-Boot environment (A/B slot) |
| `config/` | `uci show`, secrets redacted |
| `network/` | addresses, links and counters, routes, neighbours, bridge ports and the forwarding table (which MAC is on which port) |
| `wireless/` | `iw` interfaces, stations per interface, regulatory domain, radio capabilities |
| `mesh/` | batman-adv interfaces, neighbours, originators, translation tables |
| `trellis/` | role, applied/failed version, cluster document (redacted), last report, last-hour and last-day metrics, the uci batch it would apply now |

An all-nodes bundle adds `cluster/` (the dashboard view, events, clients
and upgrade state) and a `README.txt` saying which nodes were collected.
A node that can't be reached gets an `ERROR.txt` instead; the rest still
arrive. Nodes on 0.3.x can't send a bundle; upgrade them first.

Logs are kept in RAM (1 MiB per node from 0.4.0, up from OpenWrt's
64 KiB) and start over when a node reboots, so collect before rebooting
a misbehaving node.

## SNMP and Zabbix

1. In the admin UI, open **SNMP**, enable it, set an SNMPv3 user and two
   passphrases, and optionally add trap receivers. Every node gets the
   same settings.
2. Poll each node at its own address with SNMPv3 (SHA-256, AES-128). Any
   node answers for the whole network too (every node, every device). The
   MIB is at `https://<node>/TRELLIS-MIB.txt` and in [mibs/](mibs/).
3. For Zabbix, import [zabbix/trellis_snmp.yaml](zabbix/trellis_snmp.yaml),
   set three global macros and add one host for the network; it creates
   the node hosts. See [zabbix/README.md](zabbix/README.md).

The stock snmpd configuration (a `public` community for everyone, a
`private` write community on localhost) is removed on first boot, and
snmpd stays off until you enable it.

## How it works

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for the design: roles,
identities and trust, the sync protocol, staged backhaul changes, the
rollback rules and the UCI layout.

## Building

```
go test ./...                     # unit and multi-node integration tests
scripts/build-image.sh            # SDK + ImageBuilder in ~/.cache/trellis-build, output in dist/
```

The build downloads the OpenWrt 25.12.6 SDK and ImageBuilder (checked
against the release's sha256sums), builds the `trellis` package with the
SDK's Go toolchain, then builds factory and sysupgrade images with these
changes from stock: `trellis`, `kmod-batman-adv`, `batctl-default`, the
full `wpad-mbedtls` (for 802.11s + SAE) and `iw` are added; `dnsmasq`,
`odhcpd`, `firewall4`, `nftables` and `ppp` are removed. GitHub Actions runs
the same script (`.github/workflows/build.yml`).

## Screenshots

These are rendered from test data, not from a real network: the app's by
its unit tests (Roborazzi, see [android/README.md](android/README.md)), the
web UI's by `python3 tools/screenshots/web.py`, which serves the UI against
mock API data in a headless browser.

**Web UI**

| | |
|---|---|
| ![Radios](docs/screenshots/web-radios.png) | ![Steering and settings](docs/screenshots/web-radios-steering.png) |
| ![Client detail](docs/screenshots/web-client.png) | ![Airtime graphs](docs/screenshots/web-airtime.png) |
| ![Overview insights](docs/screenshots/web-overview-insights.png) | ![Radios on a phone, dark](docs/screenshots/web-radios-phone-dark.png) |
| ![Alerts](docs/screenshots/web-alerts.png) | ![Editing an alert target](docs/screenshots/web-alert-edit.png) |
| ![Configuration history](docs/screenshots/web-history.png) | ![Firmware slots](docs/screenshots/web-slots.png) |
| ![Mesh speed](docs/screenshots/web-mesh-speed.png) | ![Device history](docs/screenshots/web-device-history.png) |
| ![Test this device](docs/screenshots/web-device-test.png) | ![The test page on a phone](docs/screenshots/web-speedtest-page.png) |
| ![Mesh routing](docs/screenshots/web-routing.png) | ![Mesh routing switch in progress](docs/screenshots/web-routing-switching.png) |
| ![Tools: trace](docs/screenshots/web-tools-trace.png) | ![Tools: ping](docs/screenshots/web-tools-ping.png) |

**Android app**

| | | | |
|---|---|---|---|
| ![Overview](docs/screenshots/app-overview.png) | ![Overview, dark](docs/screenshots/app-overview-dark.png) | ![Insights](docs/screenshots/app-overview-insights.png) | ![Radios](docs/screenshots/app-radios.png) |
| ![Radios, dark](docs/screenshots/app-radios-dark.png) | ![Clients](docs/screenshots/app-clients.png) | ![Client sheet](docs/screenshots/app-client-sheet.png) | ![Nodes](docs/screenshots/app-nodes.png) |
| ![Graphs](docs/screenshots/app-graphs.png) | ![Scheduled firmware rollout](docs/screenshots/app-firmware-scheduled.png) | ![Diagnostics](docs/screenshots/app-diagnostics.png) | ![More](docs/screenshots/app-more.png) |
| ![Alerts](docs/screenshots/app-alerts.png) | ![Configuration history](docs/screenshots/app-history.png) | ![Restore preview](docs/screenshots/app-restore.png) | ![Firmware slots](docs/screenshots/app-slots.png) |
| ![Mesh speed](docs/screenshots/app-mesh-speed.png) | ![Device history](docs/screenshots/app-device-history.png) | ![Recently seen](docs/screenshots/app-recently-seen.png) | ![Mesh routing](docs/screenshots/app-routing.png) |
| ![Tools: trace](docs/screenshots/app-tools-trace.png) | ![Tools: ping, dark](docs/screenshots/app-tools-ping-dark.png) | ![Mesh charts across a routing switch](docs/screenshots/app-mesh-charts.png) | |

## License

MIT
