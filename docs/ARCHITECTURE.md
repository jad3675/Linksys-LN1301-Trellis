# Architecture

## Pieces

```
cmd/trellis           daemon + CLI (one binary)
internal/config       the cluster document, validation, password hashing
internal/identity     per-node ECDSA key, self-signed cert, node ID
internal/discovery    UDP beacons (IPv4 broadcast + IPv6 link-local multicast)
internal/node         the state machine: roles, sync, adoption, promotion
internal/render       cluster document + hardware facts -> uci batch (pure)
internal/platform     uci, apply/rollback, radios, status, LEDs (all I/O)
internal/api          admin HTTPS API + UI, root-only Unix socket for the CLI
internal/web          embedded UI (vanilla JS, strict CSP)
openwrt/trellis       OpenWrt package (Makefile, init script, hooks)
```

## Roles

Every node runs the same binary in one of three roles. The role is persisted
in `/etc/trellis/state.json`.

| Role | What it does |
|---|---|
| seeking | No network yet. Brings up a Wi-Fi client on 2.4 GHz looking for the `trellis-setup` network, and listens for beacons on Ethernet. Joins the first primary that is accepting new nodes, or asks to be approved. The admin UI offers to create a new network instead. |
| member | Holds a copy of the cluster document, applies it, long-polls the primary for changes and reports status every 30 s. |
| primary | Owns the document. Serves it to members, accepts joins, runs the admin UI. |

## Identity and trust

- **Node identity.** At first start each node creates an ECDSA P-256 key and
  a self-signed certificate. The **node ID** is the first 128 bits of
  SHA-256 over the public key (SPKI). The same certificate is used for
  node-to-node TLS and the admin UI. Browsers don't accept Ed25519 server
  certificates, which is why it's ECDSA.
- **Node-to-node traffic** (TCP 4748) is TLS 1.3 with client certificates
  in both directions:
  - **Client side:** the client pins the server's node ID. There is no CA;
    the ID is the trust anchor.
  - **Server side:** the server reads the client's node ID from its
    certificate and authorises it against the roster.
- **Beacons** (UDP 4747) carry node ID, role, cluster ID and epoch, plus the
  admin port and network name for the Android app's discovery list. They
  are unauthenticated hints of the form "node X
  claims role R at this address". All they can trigger is a TLS connection
  pinned to X. A forged beacon at worst wastes a connection attempt.
- **Adoption** is trust on first use, scoped by intent:
  - **Primary side:** a seeking node is admitted automatically only while
    the adoption window is open. Pressing the button or clicking "Add node"
    is the admin saying "admit what shows up now". Outside the window, join
    requests queue as pending and need explicit approval in the UI.
  - **Joining side:** the seeking node pins the primary it first got a
    document from.
- **Setup network.** The `trellis-setup` network is WPA3-SAE with a
  passphrase published in the source. It only exists on the primary while
  the adoption window is open, and only on the 2.4 GHz radio. It is an
  isolated interface, never bridged to the LAN. Its only purpose is to give
  a factory-fresh wireless-only node an IPv6 link-local path to the primary.
- **Admin password.** PBKDF2-SHA256 with 600,000 iterations. The hash is part
  of the cluster document, so a promoted member can authenticate the admin.
  It is never sent to the browser. The document also carries Wi-Fi and mesh
  keys, so it is stored mode 0600 and only travels over the mutual TLS
  channel.
- **Admin UI security:**
  - HTTPS with the node's own certificate.
  - Session cookie: `HttpOnly`, `Secure`, `SameSite=Strict`.
  - Every state-changing request needs an `X-Trellis: 1` header. A custom
    header forces a CORS preflight, which is never granted.
  - Strict CSP: no inline script or style attributes. All dynamic text in
    the UI goes through `textContent`.
  - Failed logins back off exponentially, up to 32 s.
- **Local control** is a Unix socket at `/var/run/trellis.sock`, mode 0600
  (root only). Physical or SSH access is the recovery path, including
  `trellis passwd`.
- **SSH.** Once a node joins a network, dropbear password authentication is
  turned off. Public keys from the document are written to
  `/etc/dropbear/authorized_keys` on every node.

## The cluster document

`internal/config.Cluster` holds everything:

- **Network-wide settings:** name, country, roaming, radio defaults, the
  backhaul (mesh ID, SAE key, channel, width), SSIDs, SSH keys.
- **Admin password hash.**
- **The roster:** node IDs, names and per-node overrides.

Three counters:

| Counter | Changes on | Used for |
|---|---|---|
| `version` | every edit | change propagation |
| `epoch` | every promotion | primary election |
| `backhaul_gen` | changes to the backhaul or the country | the staged rollout |

The document is validated on every edit on the primary and on every copy a
member receives.

## Sync

Members call `GET /v1/config?have=V&epoch=E` on the primary. The primary
holds the request (long poll, 25 s) until its version is newer than `V`,
then returns the whole document. Documents are a few kilobytes, so there are
no diffs to get wrong. Members also `POST /v1/report` every 30 s with health
data: version applied, failures, mesh neighbours, clients, radios, wired
ports. The report response can carry a reboot request.

A member accepts a document only if all of these hold:

- it validates
- it is for the same cluster
- it names the server it came from as primary
- it doesn't go back in epoch
- it is newer than what the member has, or comes from a new primary

If the document doesn't list the member, the member resets to seeking. A
`410 Gone` from its current primary has the same effect.

## Primary election

There is no automatic election. With two to five home nodes, the failure an
automatic election would fix (a dead primary) costs nothing: the mesh keeps
forwarding on its last configuration, and only editing stops. The failure it
would add (split brain over a flaky link) is worse. So promotion is manual:

1. On any member's status page (or `trellis promote`), with the admin
   password, the member sets `epoch = max(seen) + 1` and declares itself
   primary.
2. Primary beacons carry the epoch. Members follow the roster node with the
   best claim, meaning the highest epoch, with the lower node ID winning a
   tie. A non-roster node can never win.
3. A primary that hears a better claim from a roster node steps down to
   member and syncs from the winner. A dead primary that comes back
   therefore demotes itself.

## Applying configuration

`internal/render` is a pure function from the document plus hardware facts
to a `uci batch` script:

- **Inputs:** radios from `/etc/config/wireless`, capabilities from
  `/etc/board.json`, usable channels from `iw phy`, ports from
  `board.json`, and the current UCI sections.
- **Network.** Trellis owns `/etc/config/network`: everything except
  `loopback` and `globals` is deleted and rebuilt on every apply.
- **Wireless.** Trellis owns all `wifi-iface` sections. `wifi-device`
  sections are kept, because they carry hardware paths, and only their
  tunables are set.
- **Order.** Commands are emitted in a deterministic order, so re-applying
  an unchanged document gives byte-identical files.

`internal/platform.Apply`:

1. Reverts uncommitted UCI changes.
2. Snapshots the four managed configs.
3. Runs the batch. `uci batch` exits 0 even when a command fails, so any
   output on stderr counts as failure, and on failure everything is reverted.
4. Commits, writes `authorized_keys`, and compares with the snapshot.
5. Calls `reload_config` only if a file actually changed. procd then reloads
   only the services whose config changed.

A reconcile loop serialises applies. Triggers coalesce, failures retry every
30 s, and every 10 minutes it re-applies to undo manual drift.

### Radio plan

- **Backhaul radio.** A per-node override wins. Otherwise Trellis picks the
  5 GHz radio that can use the backhaul channel and reaches the highest
  channel: the "5 GHz high" radio on tri-band hardware like the MX4300.
- **Client radios.** If there is another 5 GHz radio, it serves clients and
  the backhaul radio is dedicated to the mesh. Otherwise the backhaul radio
  is shared and its clients use the backhaul channel. 2.4 GHz always serves
  clients.
- **Leftover radios.** Any other radio (6 GHz, a fourth radio) is disabled.
- **Channels.** Channels the hardware can't use fall back to `auto`, with a
  warning in the UI.

### Radio management

Most of it is in `internal/wifi`, which has no system calls and is tested
on its own: channel arithmetic, the planner and the steering engine. The
platform layer collects facts; the primary decides; nodes carry out
directives.

**Facts.** Each status sample (every 10 s) adds, per radio, the in-use
channel's survey counters from `iw dev X survey dump` (active, busy,
receive, transmit; milliseconds since boot). Two samples give the busy
share and its split into this radio's own receive plus transmit and the
rest. Per access point it adds the station capabilities and airtime from
`ubus call hostapd.X get_clients` (802.11k beacon-report bits in RRM
octet 0, 802.11v from extended capability bit 19) and the AP's own
neighbour report entry (`rrm_nr_get_own`). A long-running
`ubus subscribe hostapd.X` per AP collects `probe` events (which client
was heard at what signal) and `beacon-report` events (what a client says
it hears, RCPI converted to dBm). Both tables expire quickly and are
capped, because passing phones probe constantly.

**Directives.** The primary runs the radio step after each health check.
What a member must do travels back in its report response: the neighbour
list for each of its APs (applied with `rrm_nr_set` when it changes, and
every 10 minutes because a hostapd restart loses it), client requests
(`bss_transition_request`, `rrm_beacon_req`, each with a 60 s expiry) and
a survey request. The primary's own share runs locally.

**Steering engine.** Per client: a sticky timer, a "better node known"
timer, backoff, a refusal count and an outstanding request. A request is
resolved as moved, moved elsewhere, ignored (still on the same node after
20 s) or left. The engine is kept in memory on the primary only and
starts over if another node becomes primary.

Every estimate of another node is a difference measured one way, added to
the client's signal as its current node hears it. From a beacon report:
the client's reading of the other node minus its reading of this one, so
the engine asks for this node's channel too and uses a report only when it
covers both. The request uses the least intrusive measurement the client
advertises (passive, active, then beacon table), since hostapd refuses one
it doesn't. A client that never answers is asked after 1, 2, 4... minutes,
up to an hour; any report resets that. From probes: the other node hearing the client against this
node hearing it. Comparing what a client hears of another node with what
this node hears of the client would favour every other node by the
difference in transmit power (several dB between a node and a phone).
After a request moves a client, it is not sent back to the node it left
for 30 minutes, so a client between two nodes is not bounced.

**Survey.** Nodes are surveyed one at a time (members, then the primary),
each given 3 minutes. A node scans each client radio through one of its
APs with `iw dev X scan ap-force`, reading the survey dump before and
after. The channels visited hold the dwell; the channel in use holds
counters since boot, so its figure is how much those moved during the scan
(`platform.SurveyDuringScan`). Compared with a lifetime average, which
carries daytime load, the channel in use would always look worse than a
3 a.m. dwell elsewhere. Scans from before 0.9.2 (no `window` flag) have
the channel in use's figure ignored. The result rides on reports
until the primary acknowledges it. Results, the plan, the backhaul advice
and radar history are kept in `/etc/trellis/wifi.json` (written once per
survey, so flash wear is negligible).

**Planner.** Cost of a client radio on a channel: each overlapping foreign
network weighted by signal (nothing below -82 dBm, full weight at
-60 dBm), plus the measured busy share, plus a DFS penalty, plus a heavy
penalty for a channel with radar in the last week. Between nodes: each
pair of same-band radios whose channels overlap costs as much as the pair's
mesh signal says they hear each other. Moving a radio costs a little, so
the plan does not churn. The search is coordinate descent from the current
layout and from several uniform and staggered starts. 2.4 GHz is limited
to 1, 6 and 11; weather-radar channels are never used; the backhaul's span
is reserved. A wider channel is a candidate only if every 20 MHz channel in
it is allowed (165 at 80 MHz needs 169 to 177), and counts as DFS, or as
having seen radar, if any part of it does. A plan is worth applying when it
saves at least 0.5 and 15 %.

**Backhaul advice** adds the same costs across every node's backhaul scan.
On the channel in use, part of the busy time is the mesh itself, which
moves with the backhaul: each node's estimated mesh share (see Backhaul
airtime) is taken off that channel. If any node has no estimate, busy time
is left out for every channel and the advice rests on foreign networks
alone.

**Applying a plan** writes per-node channel overrides into the cluster
document. A node whose new render differs from the last one only in
client radio channels moves them live with hostapd's `switch_chan`
(10-beacon channel switch announcement), commits the UCI change without
`reload_config`, and refreshes reload_config's checksum for the wireless
package so an unrelated later reload doesn't restart the radios. A target
with any DFS channel in its span, a width change or anything else in the
diff goes through the normal apply, which restarts the radio.

**Radar.** A 5 GHz AP that stays off its configured DFS channel for three
minutes, on a node that has applied the current configuration, was moved
by radar. (Right after a plan moves a radio onto a DFS channel it is still
on the old channel or listening for radar; 0.7.0 counted that as a hit.)
It's recorded per node and channel for a week.

**Transmit power.** Each client radio can carry a power cap per node
(`tx_power_2g`, `tx_power_5g`; 0 means no cap). The backhaul radio always
runs at maximum. After a survey the planner (`wifi.PlanPower`) proposes
caps alongside channels.

Cuts are measured from what the radio really transmits at, not from the
regulatory figure `iw phy` lists. On the LN1301 the 2.4 GHz radio is
allowed 30 dBm but runs at 27 uncapped: the board's calibration data holds
it lower. Measuring from 30 would make the first 3 dB of any cut do
nothing. So whenever a client radio runs uncapped, the primary records the
power it reports, per node, band and channel, once the reading has held
for a minute (a reading taken during a channel change or restart does not
stick). These are kept in `wifi.json`. A radio's maximum is then the value
measured on its current channel; failing that, the highest measured on any
channel (the board limit does not depend on the channel), but never above
the regulatory figure; failing that, the regulatory figure. The Radios
page shows a capped radio's measured full power next to its cap.

- *Overlap.* The strongest mesh signal to another node, converted from the
  5.7 GHz backhaul to the client band (+7 dB for 2.4 GHz, +1 dB for low
  5 GHz, the free-space difference), sets the wanted cut: 3 dB from
  -50 dBm, 6 dB from -40 dBm, 3 dB more when a second neighbour is within
  -50 dBm. At most 9 dB below maximum, never below 10 dBm.
- *Coverage.* For every client seen on that node and band in the last day,
  the steering engine knows its 10th-percentile signal and whether another
  node hears it clearly better. That signal is what the node hears of the
  client, which the node's own power does not change, so it limits the
  total cut directly: no deeper than the weakest client with no better node
  is above the sticky threshold plus 3 dB. A client already below that
  means full power. (Uplink is usually the weaker direction, so the
  downlink keeps at least that margin.)
- Changes under 2 dB are not proposed.

Caps are applied live with `iw phy X set txpower fixed` on the radio, which
covers every network on it (no restart, like a channel switch), and
persisted in UCI. A radio whose driver reports more
than its cap for three minutes after applying it is marked as not honouring
power; the planner leaves it alone and the Radios page says so.

### Configuration history

Every new version of the cluster document is recorded on the primary in
`/etc/trellis/history.json` (mode 0600; the documents hold keys) with the
time, the source (admin, adoption, channel plan, nightly channel plan,
backhaul suggestion, restore of vN, import, system) and a list of changes
computed by `config.Diff`: nodes and SSIDs are matched by ID and shown by
name, bookkeeping fields (version, epoch, primary, backhaul generation)
are ignored, and secrets show only as "changed". The last 60 versions are
kept. The history lives on the primary; after a failover the new primary
starts its own.

Restoring a version (or importing an export) is a new version with the old
settings, except: the cluster ID and bookkeeping stay; the admin password
hash stays; and the roster is the current one: nodes that joined since
keep their settings, nodes that left are not brought back. Both have a dry
run that returns the change list, which the UI shows before applying. A
backhaul change in a restore is staged like any other.

### Alerts

Alert targets (up to 8) live in the cluster document, so any primary can
send them: ntfy (phone push; title, tags, high priority for node down,
backhaul degraded and upgrade failed, optional bearer token), Discord, a
Slack-style incoming webhook, or a plain JSON POST of the event. Each
target picks event kinds (a default set otherwise). The sender
(`internal/alerts`) keeps a queue per target (50 events), retries failed
sends after 10 s, 30 s, 2 min and 10 min and then gives up, and sends at
most 30 an hour per target; events over the limit are counted and the
count rides on the next message. URLs carry credentials, so they are
treated as secrets: redacted in diagnostics and history, and stripped from
error messages. Outbound HTTPS uses the image's CA bundle.

### Network layout

```
           br-lan (bridge)
   ┌──────┬──────┬──────┬──────┬───────────┐
  lan1  lan2  lan3   wan   bat0    tr-<ssid>-<radio> (APs)
                            │
                         batman-adv
                            │
                         tr-mesh (802.11s, SAE, mesh_fwding=0, MTU 1536)
```

- **`lan`** is a DHCP client on `br-lan`. The node's own address comes from
  your router.
- **batman-adv:**
  - BATMAN_IV routing.
  - Bridge loop avoidance on, so several nodes can be wired into the same
    LAN.
  - Distributed ARP table on.
  - 802.11s forwarding off, so batman does the routing.
- **VLANs.** If any SSID uses a VLAN:
  - The bridge gets VLAN filtering.
  - Untagged LAN traffic uses internal VID 1 (`u*` on every port, including
    `bat0`).
  - Each SSID VLAN is tagged on every port and on `bat0`.
  - The SSID's AP is attached to `br-lan.<vid>`.
- **Roaming.** With roaming on, every secured SSID gets:
  - 802.11r with a mobility domain derived from the cluster ID and the
    SSID's stable ID, so renaming an SSID doesn't break it.
  - FT key holders auto-derived by OpenWrt from the mobility domain and the
    passphrase.
  - `ft_over_ds=0`, plus 802.11k and 802.11v.
  - A network with `no_fast_roaming` keeps 802.11k and 802.11v but not
    802.11r.

## Changing the backhaul safely

Changing the mesh channel, width or key (or the country) can cut off nodes
that only reach the primary over the mesh. Trellis handles this in two ways.

**On the primary (staged rollout).** The new document is published at once,
but the primary does not apply it itself until either of these happens:

- every member that reported in the last 90 s has fetched it, or
- 60 s pass.

Members move first. The primary moves last.

**On each member (verify, then fall back).**

1. After applying a document whose `backhaul_gen` changed, the member must
   finish one exchange with the primary that *started after the apply*
   within 3 minutes. Requests already in flight over the old link don't
   count.
2. If it can't, it switches to the previous backhaul and tries for another
   3 minutes, and keeps alternating like this, up to 4 attempts.
3. If it reaches the primary on the *old* backhaul, the new version doesn't
   work for this node. It stays on the old one and reports the version as
   failed; the UI shows this on the node card. The next document the
   primary publishes clears the failure.
4. If it never reaches the primary, it settles on the newest version.

### Routing algorithm

`backhaul.routing` is batman-adv's routing algorithm, `batman_v` or empty
for BATMAN_IV (so documents from before the setting keep their backhaul
fingerprint). It is part of the backhaul: the renderer writes
`network.bat0.routing_algo`, and netifd destroys and recreates bat0 when it
changes. Nodes on different algorithms peer over 802.11s but ignore each
other's batman packets. A change goes through the staged rollout above,
with two additions (`internal/node/routing.go`):

- **Routing trial (primary).** Any document change that switches the
  algorithm, other than an automatic rollback, starts a trial stored with
  the state: the members online at that moment, and a deadline of
  `StagedHold + Verify + RoutingGrace` (60 s + 3 min + 2 min). It succeeds
  when the primary runs the new algorithm and every expected member has
  reported since then with the new version applied, not failed, and its
  `batctl ra` showing the new algorithm. At the deadline the primary
  publishes the old algorithm again (history source `routing rollback`,
  not itself watched) and emits `routing_rolled_back`. Success emits
  `routing_changed`.
- **Self-heal (member).** A member with authenticated 802.11s peers but no
  batman neighbours, no contact with the primary for `HealAfter` (5 min,
  counted from start-up at the latest) and no backhaul verification under
  way renders the other algorithm, and alternates every `HealAfter` while
  that lasts. The override ends when the document agrees with it, which
  happens as soon as the member reaches the primary and syncs.

Under BATMAN_V, `batctl` reports throughput (kbit/s) where BATMAN_IV
reports TQ: per neighbour (ELP's estimate of the link) and per originator
(the path). The status carries it as `throughput` in Mbit/s, TQ is zero,
and everything that judged links by TQ falls back to signal and
throughput. BATMAN_V reads ath11k's expected throughput, refreshed by its
own probe packets on idle links. Under BATMAN_IV the same counter sits at
the basic rate (6 Mbit/s) on links that carry only broadcasts.

The **preview** (`GET /api/mesh/routing`) models BATMAN_V on the reports:
link estimates from BATMAN_V's metric when it runs, otherwise 0.82 of the
rate the link last carried data at (the ratio ath11k reports), otherwise
a conservative figure from signal. A path is worth its weakest link, halved
at each forwarding node (same radio in and out, as in
`batadv_v_forward_penalty`). It compares each node's current path to the
nearest node with a wired uplink (followed through the reported best next
hops) with the best path under that model.

## Telemetry

Each node samples itself every 10 seconds (`internal/telemetry`): station
dumps for every client and mesh peer, byte counters for the AP, mesh and
wired interfaces, CPU from `/proc/stat` and memory. Rates come from the
difference between two samples; a counter that goes backwards (interface
recreated, client reconnected) gives no rate for that sample instead of a
spike. The history lives in memory in two rings per series: 360 points at
10 s and 1440 one-minute averages. It is not persisted.

Members' reports to the primary carry the latest sample, so the primary
has every client and link without asking. Graphs for another node are
fetched on demand over the cluster API (`GET /v1/metrics`, mutual TLS,
roster members only): each node owns its own history, and a promoted
primary loses nothing.

Client IPs and names are learned passively. Each AP interface has an
`AF_PACKET` socket with a classic BPF filter that admits only ARP and DHCP
client-to-server frames; the kernel drops everything else. A station is
only believed about itself (ARP sender hardware address and DHCP `chaddr`
must equal the frame's source). Nothing is sent and the upstream router is
not queried.

Wired clients come from the bridge's forwarding table (a netlink dump of
`br-lan`'s FDB). Every node's bridge also learns half the LAN, so the
work is attribution: a port where the default gateway's MAC is learned is
the uplink, a port where another Trellis node's MAC is learned (nodes
announce their bridge and mesh MACs in beacons) leads to backhaul, and
every other port with carrier is an **edge port**. Only addresses on edge
ports are this node's wired clients, and the ARP/DHCP learner also runs on
those ports. Without a known gateway nothing new is attributed, rather
than risk listing the whole LAN. Devices on a segment shared with another
node (a switch both nodes plug into) belong to neither. Bridge entries age
out after five minutes of silence; the node keeps a device for a day and
marks it idle. The bridge does not count bytes per address, so wired
clients have no per-device traffic.

The primary tracks where each client is. Two nodes can list the same
client for a moment (one report is stale); the newer association wins,
judged by connected time, and a change of node is a roam.

### Mesh link rates

`iw station dump` reports the rate of the last frame sent to a peer. On an
idle mesh link that is a basic-rate legacy frame (6 Mbit/s), so a perfect
idle link would look like the worst one. The platform keeps, per peer, the
last HT/VHT/HE rate seen (only data frames use those) and judges activity
from the peer's unicast packet counter: at least 5 packets/s over a window
of 2 s or more. Neighbours carry `tx_rate`/`rx_rate` (held), `idle` and
`rate_age`. The history records a link's rate only while it is active, and
TRELLIS-MIB has `trellisLinkIdle` and `trellisLinkRateAge`.

## Events and notifications

The primary evaluates health every 10 seconds and records events:

| Event | When |
|---|---|
| `node_down` / `node_up` | a member stops or resumes reporting (90 s) |
| `backhaul_degraded` / `_recovered` | a node pair's worse direction, judged on the median of its readings over 90 s, stays below the TQ or signal threshold for 90 s, or clears it by 10/255 TQ and 3 dB for 90 s (between the two, the link keeps its state). Only for links some route has used steadily in the last 10 minutes: in most of the readings over a 90 s window, because batman-adv moves a route to a worse next hop for a moment when it misses several announcements in a row from the best one (the neighbour is the next hop of one of the node's best routes, worked out on the primary from the reported routes so nodes before 0.10.2 count too; nodes that report no routes count as using all their links); a link nothing routes over counts as recovered |
| `node_joined`, `node_removed`, `primary_changed` | roster and role changes |
| `survey_done`, `channel_plan_applied`, `backhaul_channel_changed` | radio management |
| `radar_detected` | a DFS radio was moved off its channel |
| `config_restored` | an earlier version or an export was restored |
| `firmware_fallback` | a node's new firmware did not come up and it went back to its previous slot |
| `routing_changed` / `routing_rolled_back` | a routing algorithm switch completed, or did not and was undone |

Each event is logged, kept (last 200), sent to the alert targets that want
it (see Alerts below) and, for the kinds that have one, sent as an SNMP
notification to the configured receivers. Of the radio management events,
`radar_detected`, `channel_plan_applied` and `config_restored` have
notifications (trellisRadarDetected, trellisRadioPlanApplied,
trellisConfigRestored), as do `firmware_fallback`
(trellisFirmwareFallback) and the routing events (trellisRoutingChanged,
trellisRoutingRolledBack); `survey_done` and `backhaul_channel_changed` are
logged and alerted only. SNMPv3 notifications use one engine ID for the
whole network, stored in the cluster document, so a receiver needs one
`createUser` line whichever node is primary. Engine time is derived from
wall-clock time so a newly promoted primary never looks like it went back
in time to the receiver.

## Firmware upgrades

The primary stores an uploaded image in RAM (`/tmp/trellis-fw`) and runs
`fwtool` and `sysupgrade -T` on it: board, metadata and checksum are
judged by the device's own tooling. A rollout then goes member by member,
deepest in the mesh first:

1. The primary sends `POST /v1/upgrade` with the image's SHA-256 and size.
   A member only accepts this from its current primary.
2. The member checks free memory, downloads the image with `GET
   /v1/firmware` (mutual TLS; served only to roster members while a
   rollout runs), verifies size and hash, runs `sysupgrade -T` itself and
   then `sysupgrade` (configuration kept). Each step is reported to the
   primary at once.
3. The member is done when it reports with a new kernel boot ID. A
   reported failure or no new boot within 15 minutes marks it failed and
   stops the rollout; later nodes are left alone.
4. Last, if asked, the primary flashes itself.

A rollout can be scheduled (`at` in `POST /api/firmware/upgrade`). The
primary keeps the time in memory, next to the image in `/tmp`, and checks
the wall clock every 15 s rather than arming a countdown, so a clock that
NTP corrects after scheduling still fires at the intended time. A rollout
more than an hour late is dropped with an `upgrade_unscheduled` event. The
board has no RTC; scheduling is refused while the clock reads earlier than
the release, and the Firmware page shows the primary's clock and when ntpd
last confirmed it. The image
can't be replaced or discarded while a rollout is scheduled.

### Clock

Whether the clock is synchronised comes from ntpd, not the kernel.
OpenWrt's ntpd (BusyBox) disciplines the clock through `adjtimex` but
never sets the kernel's error estimate (`ADJ_MAXERROR`), and the kernel
sets `STA_UNSYNC` again every second once that estimate exceeds its limit,
which it does from boot; the flag is always set however well ntpd is
doing. Instead ntpd's event script (`-S /usr/sbin/ntpd-hotplug`) reaches
`/etc/hotplug.d/ntp/50-trellis`, which writes `/var/run/trellis-ntp`: the
event (`step`, `stratum`, `periodic` about every 11 minutes, `unsync`),
ntpd's stratum and the uptime it happened at (uptime, because a step
moves the wall clock). The clock counts as synchronised after a step, or
while the last event has a stratum below 16, for 30 minutes after that
event. The nightly survey waits for it; the Firmware page shows it.

A plain OpenWrt image for the board passes `sysupgrade -T`, and a node
flashed with it leaves the network. So the build marks its images:
`scripts/stamp-image.sh` adds `"trellis": {"version", "openwrt"}` to the
fwtool metadata trailer (the JSON sysupgrade reads for board matching;
unknown keys are ignored, and the image body is untouched). From 0.6.0 the
primary refuses an image without the mark at upload, and each member
checks again before it flashes. An older Trellis version is accepted with
a downgrade warning. Leaving Trellis on purpose is still possible with
`sysupgrade` over SSH. Releases up to 0.5.0 carry no mark, so 0.6.0 nodes
refuse them.

### Firmware slots

Linksys's MX units have two firmware slots: `kernel` + `rootfs` (slot 1)
and `alt_kernel` + `alt_rootfs` (slot 2). U-Boot boots the slot named by
`boot_part`, counts boots in `s_env`, and with `auto_recovery=yes` switches
to the other slot after `maxpartialboots` (3) boots that never reset the
counter (`mtd resetbc s_env`). OpenWrt's `sysupgrade` writes the slot not
running and points `boot_part` at it. The running slot is the mtd the root
UBI is attached to (`/sys/class/ubi/ubi0/mtd_num`); each slot has its own
UBI with its own overlay, so each slot keeps the configuration it last ran
with.

Trellis keeps a few variables of its own in the U-Boot environment, which
both slots share: `trellis_v1`/`trellis_v2` (the version last seen running
in each slot, written by the agent at start when it changed, and by the
installer for the slot it is about to write), `trellis_trial` and
`trellis_failed` (`slot:version`).

**Trial boots.** Stock OpenWrt's `/etc/init.d/bootcount` resets the counter
at the end of every boot, so U-Boot only catches firmware that cannot reach
the end of boot. The image replaces that script (ImageBuilder `FILES`
overlay, `openwrt/image-files/`; the build fails if the overlay did not
take) so that, on Linksys dual-boot boards, it calls
`/usr/libexec/trellis-slot boot`:

1. Before `sysupgrade`, the agent sets `trellis_trial=<other slot>:<version>`
   when the new version is 0.9.0 or later (older images would neither
   confirm nor expire a trial); the trial is cleared if `sysupgrade` fails
   to start.
2. At the end of each boot, `trellis-slot boot` resets the counter unless
   this is the trial slot. If the trial names the *other* slot, the new
   firmware did not come up (U-Boot went back, or the install never
   finished): it records `trellis_failed` and clears the trial.
3. During a trial, procd runs `trellis-slot watch` beside the agent. At 15
   minutes after boot (counted from `/proc/uptime`, so restarting the
   service does not move it) it switches `boot_part` back, records the
   failure and reboots, unless confirmed.
4. The agent confirms once the node is healthy: a member after a successful
   exchange with the primary since start and the current document applied;
   a primary once a member has reported since start (at once if it has no
   members); a node in no network after a minute. Confirming resets the
   counter and clears the trial.

The shell side does not depend on the agent, so an agent that crashes or
never starts cannot keep a node on bad firmware. A kernel or early-boot
failure never reaches step 4 and is U-Boot's own fallback after three
boots.

A node reporting a new `trellis_failed` from a recent boot raises
`firmware_fallback` on the primary. A primary that comes back on an older
slot starts from the document that slot last saw, while its members keep
the newer one (they never accept a lower version). For 30 minutes after
such a start, a member reporting a newer applied version of the same
network and epoch is asked for its copy (`GET /v1/config/current`, answered
only to the member's primary); the primary validates it and publishes it
one version past the member's, recorded in the history as *recovered*.
Outside that window a member's copy is never taken.

`POST /api/nodes/{id}/slot` switches a node to its other slot. A slot with
no known Trellis version is refused unless forced. Going back to 0.9.0 or
later is itself a trial.

### OpenWrt releases

`openwrt/release` names the OpenWrt release the build uses; the build
script, the download cache and the release notes all read it. Every Monday
`.github/workflows/openwrt-bump.yml` runs `scripts/openwrt-bump.py`: when a
newer point release of the same series lists an ImageBuilder, an SDK and a
linksys_mx4300 image for qualcommax/ipq807x, it opens a pull request
bumping the file and dispatches a build of that branch. Release candidates
and new series (26.x) are ignored; a new series is a port, not a bump.

## Speed tests

**Between nodes.** Every node serves `GET /v1/speed/ping`,
`GET /v1/speed/source?ms=` (random data for up to 15 s) and
`POST /v1/speed/sink` on the cluster port, to any node in its roster.
`POST /api/speedtest {from, to}` on the primary either runs the test itself
or sends `POST /v1/speed/run` to `from`, which then: times ten requests
idle; pulls from `to` on four connections for 8 s while timing a request
every 200 ms on a separate connection; does the same pushing. Throughput is
bytes over elapsed time; loaded latency is the median after the first half
second. Payload is a fixed 1 MB random buffer, so nothing compresses it.
One test at a time per node. The primary keeps the last 30 results with
the path at the time, followed through each node's reported best next hop
towards the other (the route, not just whether the two hear each other: a
weak direct link can be unused), with each hop's signal and TQ or
throughput. Nodes that report no routes fall back to the neighbour table,
then to "both wired" or "through other nodes".

**From a device.** Every node's plain-HTTP port (the one that otherwise
redirects to HTTPS) serves `/speedtest` (a self-contained page),
`/speedtest/ping`, `/speedtest/down` and `/speedtest/up`. Plain HTTP keeps
TLS out of the measurement, and avoids the browser rejecting a node's
self-signed certificate. Each request carries a token: 8 bytes of expiry
and 16 of HMAC-SHA256 over node ID and expiry, keyed by an HMAC of the
backhaul key (which every node holds), valid 15 minutes on that node only.
`POST /api/speedtest/device` on the primary finds the asking device by its
IP (learned from ARP/DHCP), the node it is associated with, and hands out
a token for every node. At most six bulk streams per node run at once.

## Troubleshooting tools

`internal/diag` implements the tools in Go, without a shell or external
programs, except batctl for the mesh tools (run with fixed arguments
through os/exec, no shell):

- **Ping** and **trace** use raw ICMP sockets (`golang.org/x/net/icmp`,
  `ipv4`, `ipv6`; the daemon runs as root) with a random identifier per
  run, so replies to other programs are ignored. "Don't fragment" sets
  `IP_MTU_DISCOVER`/`IPV6_DONTFRAG`; a datagram too big for the route
  fails at the sender, and a "fragmentation needed" reply carries the MTU
  of the hop that refused it. Trace sends one probe per TTL each round,
  15 ms apart, with the TTL folded into the sequence number so time
  exceeded replies (which quote the probe) match the hop; once the target
  answers, hops beyond it are no longer probed. Reverse names are looked up
  in the background with a cache.
- **DNS** builds and parses messages with `golang.org/x/net/dns/dnsmessage`
  (recursion desired, EDNS0 for 1232 bytes), over UDP and again over TCP if
  the answer is truncated. The default server is the node's own upstream
  from `resolv.conf.auto`.
- **Port** is a TCP connect with a 5 s timeout.

Targets must be an IP address or a host name (letters, digits, hyphens
and dots; underscores too for DNS names), checked before anything resolves.
Limits: ping 1 to 100 packets, 0.2 to 5 s apart, payload up to 1472 bytes;
trace up to 20 rounds and 30 hops; mesh ping up to 100. A run stops after
90 s, or after a ping's own length plus 15 s.

`POST /api/tools` on the primary validates the request and either starts
the run itself or sends `POST /v1/tools/start` to the node, which checks
it again (the primary is not trusted to have) and refuses unless asked by
its current primary. The primary then follows the member's run with
`GET /v1/tools/job?id=` every 500 ms and keeps a copy, which the UI polls
through `GET /api/tools/{id}`; `POST /api/tools/{id}/stop` cancels it
(relayed as `POST /v1/tools/stop`). One run per node at a time (409
otherwise); the primary keeps the last 20 runs with up to 400 lines each.
For mesh tools the primary looks up the target node's mesh address (the
first of its reported mesh MACs) and sends a map of mesh addresses to node
names with the request, so the output says which node is which. Find
device runs on the primary alone: the clients every online node reports
(Wi-Fi and wired), then the device history.

## Device history

The primary keeps two weeks per Wi-Fi device (`internal/devhist`), fed from
the same client listings as the roam log:

- **Events:** connect, disconnect (absent for 45 s from a node that is
  still reporting), reconnect (back within 2 minutes, or a new association
  in place), roam (new association on another node; with whether it used
  802.11r), band change, and steering results.
- **Hours:** per clock hour, the node it spent most samples on, signal
  sum/min/max/count, bytes each way, roams and drops.

Associations are told apart by their start time (now minus hostapd's
connected time), as in the roam log, so a stale listing from the node a
device just left changes nothing. Devices on a node that stops reporting
are not judged until it reports again (or 10 minutes pass). Limits: 300
devices, 400 events each, 14 days, 2 MB compressed; the oldest days go
first when the budget is tight. The store is written gzipped to
`devices.json.gz` hourly and when the daemon stops.

**Backhaul airtime.** A radio's "other" airtime is busy time that is
neither its own transmit nor its own receive. All nodes share the backhaul
channel, so on the backhaul that includes the mesh itself. The primary
estimates the mesh's part for each node as the transmit time of every
node it hears (direct batman neighbours) less its own receive time (what
they sent to it), capped at its "other"; the insight warns only when what
remains is 40% or more. If any node it hears reports no transmit time
(firmware before 0.9.1), there is no estimate and no backhaul warning.

**Hands off** (`hands_off` in the Wi-Fi settings, set with
`POST /api/wifi/handsoff`, preserved by `PUT /api/wifi`): steering runs in
observe mode and sends nothing, not even beacon report requests; the
nightly survey and its automatic plan are skipped. Actions the admin
starts still run.

A device with three or more reconnects in an hour raises an insight. If its
network offers 802.11r and the device did not use it, the insight suggests
turning fast roaming off for that network. 802.11r use is read from
hostapd's taxonomy signature: the Mobility Domain element (54) among the
element IDs of the association request, which a client only sends when it
picked an FT key management suite.

## Diagnostics

`platform.Diag` runs a fixed table of commands and reads a list of files
(see `internal/platform/diag.go`); each command has its own 15 s timeout
and a failure is written into its file rather than dropping it. The image
has busybox `ip` and no `bridge` or `nft`, so interface counters come from
`/proc/net/dev` and bridge ports and the forwarding table from sysfs and
the same netlink dump wired-client attribution uses.

Redaction happens on the node that collects, before anything is sent:

- `uci show` and uci batch lines whose option name looks secret (`key`,
  `key1`-`key4`, `*pass*`, `psk`, `secret`, `token`, `community`, `hash`,
  `private*`, 802.11r `r0kh`/`r1kh`) get `<redacted>`.
- JSON (ubus output and Trellis's own state) is redacted by field name at
  any depth, so a secret added to a struct later is caught without being
  listed. Output that should be JSON but doesn't parse is withheld, not
  passed through.
- Raw hostapd, wpa_supplicant and snmpd runtime files are never collected.

Tests put known secrets into a cluster and check that no file in the
all-nodes bundle contains them.

The primary gathers a member's bundle with `GET /v1/diag` (mutual TLS;
answered only to the primary the member follows), in parallel across
members, under a 2-minute limit, with a 5-second connect timeout so a node
that is powered off costs seconds, not minutes. Each node collects one
bundle at a time. The admin API (`GET /api/diag?node=ID|all`) builds the
archive in memory before sending, so a failure is reported as an error
rather than a truncated download.

Trellis sets `system.log_size` to 1024 KiB so the ring buffer holds enough
history to be worth collecting.

## SNMP

Trellis owns `/etc/config/snmpd` the same way it owns the network config:
every section is rewritten on apply, and the file is part of the rollback
snapshot. The stock init script turns it into `snmpd.conf`. TRELLIS-MIB is
served by `trellis snmp-pass`, a `pass_persist` helper that fetches one
snapshot per walk from the daemon's local socket (cached for 5 s, so a
table walk is consistent).

The network-wide tables (`trellisClusterNodeTable`, `trellisDeviceTable`)
are the primary's knowledge. Every node serves them so a monitoring system
can poll any node and keeps working across a change of primary: a member
fetches the primary's view over the cluster API (`GET /v1/netview`, mTLS,
roster members only) in the background whenever its copy is older than
30 s, and an SNMP request never waits for that. A copy older than five
minutes is dropped, so a member cut off from the primary serves empty
tables rather than stale ones (`internal/node/snmpview.go`).

## Status light

`internal/platform/leds.go` drives `red:status`, `green:status` and
`blue:status` directly. The meanings are listed in the README.

## Files on a node

| Path | Content |
|---|---|
| `/usr/bin/trellis` | daemon and CLI |
| `/etc/init.d/trellis` | procd service, respawns forever |
| `/etc/trellis/node.key`, `node.crt` | identity (kept across sysupgrade) |
| `/etc/trellis/state.json` | role and cluster document, mode 0600 |
| `/etc/trellis/wifi.json` | primary: last survey, channel plan, radar history, measured radio power |
| `/etc/trellis/history.json` | primary: last 60 configuration versions, mode 0600 |
| `/etc/trellis/devices.json.gz` | primary: two weeks of device history, mode 0600 |
| `/usr/libexec/trellis-slot` | trial boots on dual-boot units (see Firmware slots) |
| `/etc/init.d/bootcount` | OpenWrt's, with the Linksys branch handed to `trellis-slot` (image overlay) |
| `/etc/rc.wps/10-trellis` | WPS button hook |
| `/etc/uci-defaults/90-trellis` | first boot: disable router services, LAN to DHCP |
| `/lib/upgrade/keep.d/trellis` | keeps `/etc/trellis` across sysupgrade |
| `/usr/libexec/trellis-snmp` | snmpd `pass_persist` helper |
| `/usr/share/snmp/mibs/TRELLIS-MIB.txt` | the MIB (also served by the admin UI) |

## Ports

| Port | Use |
|---|---|
| UDP 4747 | beacons |
| TCP 4748 | node-to-node API (mutual TLS) |
| TCP 443 | admin UI |
| TCP 80 | redirect to 443; device speed test (`/speedtest`) |
| UDP 161 | SNMP (when enabled) |

## Known limits

- **802.11s on ath11k.** OpenWrt's 802.11s mesh on ath11k (the MX4300's
  Wi-Fi) depends on the firmware blob version. If the mesh is unreliable on
  your units, wire the nodes: wired backhaul needs nothing from the radio
  driver.
- **Backhaul channel.** It is fixed and shared by all nodes. Pick a non-DFS
  channel (149 to 165 in the US). A radar event on a DFS backhaul channel
  would take the whole mesh down for the channel availability check.
- **6 GHz radios** are left disabled.
- **Steering depends on clients.** 802.11v is a request; some clients
  ignore it, and a few implement it badly. Observe mode exists so you can
  see what would happen first.
- **Scanning on ath11k.** Off-channel scans while serving clients use
  `ap-force`; if a driver refuses, the survey shows "scan failed" for that
  radio and the plan works with what it has.
- **Management VLAN.** The node's own management address is on the untagged
  LAN. A tagged management VLAN is not supported yet.
- **Wireless adoption** needs the new node within 2.4 GHz range of the
  *primary* during adoption, because only the primary hosts the setup
  network. Wired adoption works anywhere on the LAN.
