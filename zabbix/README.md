# Zabbix templates for Trellis

`trellis_snmp.yaml` holds two templates, for Zabbix 7.0 and later (they
use `walk[]` items, so 6.4 is the minimum). Both pass Zabbix 7.0's import
validator and trigger expression parser.

| Template | Link it to | Covers |
|---|---|---|
| **Trellis network by SNMP** | one host per network | the node roster, watched devices, and a host for every node, created automatically |
| **Trellis mesh node by SNMP** | the node hosts (created for you) | radios, mesh links, clients, CPU, traps |

## Setup

1. In Trellis, open **SNMP** in the admin UI, enable it and set the SNMPv3
   user and passphrases.
2. Import `trellis_snmp.yaml` (Data collection → Templates → Import).
3. Set three global macros (Administration → Macros) to the user and
   passphrases from step 1: `{$TRELLIS.SNMP.SECURITYNAME}`,
   `{$TRELLIS.SNMP.AUTHPASSPHRASE}` and `{$TRELLIS.SNMP.PRIVPASSPHRASE}`
   (make the two passphrases Secret text). They have to be global:
   discovered hosts do not inherit the macros of the host that discovered
   them.
4. Add **one** host for the network, say "Trellis", with an SNMP interface
   at the primary's address: SNMPv3, authPriv, SHA256, AES128, the same
   user and passphrases. Link **Trellis network by SNMP**.

Within the hour (or at once with **Execute now** on its "Node host
discovery" rule) the network host creates a host per node, named
"Trellis *node name*", in the **Trellis nodes** group, with an SNMP
interface at the node's address and the node template linked. A node
added later gets its host the same way; renaming a node renames its host.

Any node can be polled for the network tables, not only the primary:
members serve a copy they fetch from the primary every 30 seconds. So the
network host keeps working when you promote another node, as long as the
node it polls is up. If that node cannot reach the primary for five
minutes it stops serving the tables, and "No current network view from
the polled node" tells you so instead of nodes quietly going missing.

For CPU, memory, storage and interface counters on each node, link the
stock **Linux by SNMP** to the host prototype (Trellis network by SNMP →
Discovery rules → Node host discovery → Host prototypes). Check that link
after re-importing the template.

### Coming from the single template (before 0.9.3)

Before 0.9.3 you added a host per node by hand, and the primary's host
carried the cluster node items. To move over:

1. Re-import `trellis_snmp.yaml` with **Delete missing** ticked for
   discovery rules and items, so the old cluster discovery leaves the node
   template.
2. Delete (or disable) the hand-made node hosts, then do steps 3 and 4
   above. The discovered hosts start their history afresh; if you would
   rather keep the old history, keep the old hosts disabled for as long as
   you want to look back at it.

## Traps

Only the primary sends notifications, so they land on the node host of
whichever node is the current primary. Configure snmptrapd for Zabbix as usual
(`zabbix_trap_receiver.pl` or the trap handler script), then add the user
the Trellis SNMP page shows you:

```
createUser -e 0x<engine id from the Trellis SNMP page> <user> SHA-256 <auth passphrase> AES <privacy passphrase>
authUser log,execute <user> priv
```

For v2c traps instead: `authCommunity log,execute <community>`.

Put `mibs/TRELLIS-MIB.txt` in snmptrapd's MIB path if you want symbolic
names in the trap text. The triggers match either form.

Use **Send test trap** on the Trellis SNMP page to check the path; it
raises an informational problem you close by hand.

## What it watches

| | Trigger |
|---|---|
| Node | not part of a network; configuration failed or stuck verifying; lost contact with the primary; too few mesh neighbours; high CPU; firmware changed (info) |
| Radios | interface down; channel over `{$TRELLIS.AIRTIME.OTHER.MAX}`% busy with other traffic for 30 minutes |
| Clients (primary) | `{$TRELLIS.STICKY.MAX}` or more sticky clients for an hour (info) |
| Mesh links | quality below `{$TRELLIS.MESH.TQ.MIN}` (0-255, default 150), signal below `{$TRELLIS.MESH.SIGNAL.MIN}`, link lost. Quality and signal alert only once the node has routed over the link for 5 minutes (**Carries routes**; nodes before 0.10.2 don't report it and count as routing over every link), and recover once they clear the threshold by 10/255 and 3 dB for 5 minutes or no route has used the link for 5 minutes |
| Network | node offline, node behind on configuration, node on different firmware than the primary (info), primary changed (info), no current network view from the polled node |
| Watched devices | gone missing, weak signal, keeps dropping off (see below) |
| Traps | node down/up, backhaul degraded/recovered, primary changed, test; radar detected, radio changes applied (info) and configuration restored (warning), from 0.8.0; firmware fell back (high), from 0.9.0; mesh routing switched (info) and switched back (warning), from 0.10.0 |

"Node X is offline" (network host) and "Node X is down (trap)" (the
primary's node host) report the same thing. Keep both if traps are your
fast path and polling your safety net, or disable one of the prototypes.

Under BATMAN_V (see "Mesh routing" in the main README) there is no TQ:
the quality items of mesh links get no values and their trigger stays
quiet, and the **Estimated throughput** item carries BATMAN_V's measure of
the link instead (it is also on the PHY rate graph). "Link lost" watches
the time since batman-adv last heard the neighbour, which both algorithms
report. **Mesh routing algorithm** shows which one a node runs.

Readings of 0 dBm on mesh links and clients mean "no reading yet" and are
discarded, so they no longer pull the graphs to 0. Mesh links the node has
no quality or signal for at all are left out of the table, and the
quality graphs have a fixed 0-100 % axis.

### Watched devices

Devices don't get hosts of their own. Instead the network host follows
the devices you name, from the primary's two-week device history, whichever
node they are on:

| Macro (on the network host) | Example |
|---|---|
| `{$TRELLIS.WATCH.NAMES}` | `^(doorbell\|thermostat\|printer)$` |
| `{$TRELLIS.WATCH.MACS}` | `(?i)^(aa:bb:cc:dd:ee:ff\|11:22:33:44:55:66)$` |

Both are regular expressions and match nothing until you set them. Each
watched device gets: connected, node, signal, drops in the last hour and
24 hours, roams in the last 24 hours, and time since last seen, with these
triggers:

| Trigger | Threshold macro | Default |
|---|---|---|
| gone missing | `{$TRELLIS.WATCH.MISSING.MAX}` | 30m away from every node |
| weak signal (info) | `{$TRELLIS.WATCH.SIGNAL.MIN}` | below -75 dBm for 15 minutes while connected |
| keeps dropping off | `{$TRELLIS.WATCH.DROPS.MAX}` | 3 drops within an hour; closes after an hour without one |

Thresholds can be set per device with context macros, for example
`{$TRELLIS.WATCH.MISSING.MAX:"doorbell"}` = `5m` for a doorbell that
should never be away, or `{$TRELLIS.WATCH.SIGNAL.MIN:"printer"}` = `-80`.
The context is the device's host name.

**Client discovery is off by default**, for Wi-Fi and wired clients
alike. Clients come and go and roam between nodes, so per-client items
pile up fast. Enable the rules on the node hosts where you want
per-client history, or use watched devices for the few that matter. The node-level "Wi-Fi clients" and "Wired clients" counts are
always collected.

## Dashboard

Each template carries a host dashboard (Monitoring → Hosts → *host* →
Dashboards). **Trellis network**, on the network host:

| Page | Shows |
|---|---|
| Overview | nodes, nodes online, primary, its firmware and configuration version; per node: clients and time since its last report |
| Watched devices | per watched device: signal, and drops in the last hour and day |

**Trellis node**, on every node host:

| Page | Shows |
|---|---|
| Overview | role, firmware, configuration state, primary, Wi-Fi clients and mesh neighbours as values; graphs of clients (Wi-Fi and wired), CPU and mesh neighbours; quality and signal of each mesh link |
| Mesh links | per neighbour: quality (left axis, 0-100 %) with signal (right axis), and TX/RX PHY rate |
| Radios | sticky clients; airtime per radio (busy, and the part used by other traffic); clients per access point and on the mesh interface |

Mesh link PHY rates are the rates last seen while the link carried
traffic, so an idle link keeps its last real rate instead of dropping to
6 Mbit/s. Nodes before 0.5.0 report the last frame's rate.

The graphs behind the dashboard (`Trellis: Clients`, `Trellis: CPU busy`,
`Trellis: Mesh neighbours` and the per-link, per-radio and per-node
graph prototypes) can also be used on your own dashboards.

## Macros

On the node template (watched-device macros are above):

| Macro | Default | |
|---|---|---|
| `{$TRELLIS.MESH.TQ.MIN}` | 150 | mesh TQ (0-255) below which a link is degraded; same scale as the Trellis UI |
| `{$TRELLIS.MESH.SIGNAL.MIN}` | -80 | dBm |
| `{$TRELLIS.MESH.NEIGHBORS.MIN}` | 1 | set 0 on single-node networks or wired-only nodes |
| `{$TRELLIS.PRIMARY.CONTACT.MAX}` | 180 | seconds a member may go without the primary |
| `{$TRELLIS.CPU.MAX}` | 90 | % |
| `{$TRELLIS.AIRTIME.OTHER.MAX}` | 50 | % of a radio's airtime used by other traffic before warning |
| `{$TRELLIS.STICKY.MAX}` | 3 | sticky clients that, held for an hour, raise an informational problem |

Airtime, transmit power, client airtime cost and sticky clients need
nodes on 0.8.0 (the TRELLIS-MIB revision of 2026-12-17). The network
template needs 0.9.3 (members serving the node table, node addresses
without a prefix length, the device table). Older nodes leave those
items unsupported.

## Regenerating

The YAML is generated by `gen_template.py` (stable UUIDs, so re-imports
update in place). Edit the script, not the YAML. When re-importing over
an older copy, tick **Create new** and **Update existing** for graphs and
template dashboards in the import dialog.
