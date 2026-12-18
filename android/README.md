# Trellis Admin for Android

Native Kotlin/Compose app for managing a Trellis network. It does everything
the web UI does:

- **Overview**: summary tiles, the topology map (tap a node), per-node client
  counts and recent events.
- **Clients**: Wi-Fi and wired clients, which node and radio they are on,
  signal, rates, traffic and airtime cost, with search, filters, sorting and
  recent roams. Sticky clients are flagged; tap a client for its signal
  history, roams, capabilities and steering record.
- **Nodes**: adoption, approval, rename and channel overrides, reboot and
  remove, with CPU, memory, mesh link quality and firmware per node.
- **Graphs**: the last hour or day per node (clients, traffic, backhaul,
  CPU/memory, mesh TQ, signal and PHY rate). Tap or drag for values.
- **Radios** (under More): insights, the channel survey and plan, the
  backhaul channel suggestion, per-node airtime, steering decisions and
  radio settings. The overview shows the top insights.
- **Alerts** (under More): ntfy, Discord, Slack and webhook targets, with
  per-target events, a test send and each target's delivery status.
- **Settings** also holds the configuration history: what changed and by
  whom, restore with a preview, export and import.
- **Nodes** shows each node's two firmware slots (which runs, which is on
  trial, which did not come up) with a button to boot the other, and a
  **Mesh speed** card that tests the path between two nodes, or every node
  to the primary.
- **Clients**: a client's sheet shows its last two weeks (signal by hour,
  coloured by node, and every connect, drop, roam and steering request);
  **Recently seen** lists devices not connected now; **Test this phone**
  opens the node's own Wi-Fi test page in the browser. Each network has a
  fast roaming (802.11r) switch.
- **More**: Events, Wi-Fi networks, network settings, SNMP (v3, v2c, trap
  targets and a test trap), Firmware (upload an image, roll it out across the
  mesh, watch progress, stop after the current node), Diagnostics (download
  a log bundle for one node or all of them, secrets redacted) and the password.

The theme follows the system by default; Light or Dark can be forced from
the ⋮ menu or More → Account. It is a setting on the phone, not the network.

A member node shows its own status and last-hour graphs, plus promote and leave.

Clients, graphs, events and SNMP need nodes on 0.2.0 or newer; wired clients
and firmware rollout need 0.3.0; Radios needs 0.7.0; alerts, history and
transmit power need 0.8.0; firmware slots, speed tests, device history and
the per-network fast roaming switch need 0.9.0.

| | | | |
|---|---|---|---|
| ![Overview](../docs/screenshots/app-overview.png) | ![Radios](../docs/screenshots/app-radios.png) | ![Client sheet](../docs/screenshots/app-client-sheet.png) | ![Overview, dark](../docs/screenshots/app-overview-dark.png) |

More in the main [README](../README.md#screenshots). The screenshots are
recorded by the unit tests (Roborazzi):
`./gradlew testDebugUnitTest -Proborazzi.test.record=true` writes them to
`app/build/outputs/roborazzi/`.

## Finding nodes

The connect screen lists every Trellis node heard on the local network
(primary, members, and nodes not set up yet), from the UDP beacons the
nodes send every 5 seconds on port 4747. Tap one to connect. The phone must
be on the same LAN or Wi-Fi; discovery holds a Wi-Fi multicast lock only
while that screen is open. Beacons are unauthenticated, so they only fill
in the address: identity is still checked by the certificate pin.

## Trust

Nodes use self-signed certificates, so the app does what the nodes do with
each other: it pins by **node ID** (the first 16 bytes of SHA-256 over the
certificate's public key). The first time you connect it shows the ID; check
it against the Node ID on the node card in the web UI, or `trellis status`.
After that, any node in that primary's roster is trusted automatically, so
following a promotion needs no new prompt. Nothing else is accepted.

The admin password can be remembered; it is encrypted with a non-exportable
Android Keystore key and excluded from backups.

## Build

    cd android
    ./gradlew testDebugUnitTest assembleDebug

Needs JDK 17+ and the Android SDK (platform 35). `recordRoborazziDebug`
renders the screens to `app/build/outputs/roborazzi/` without a device.

## Release signing

Release builds are signed only when these are set (locally as environment
variables, in CI as repository secrets):

| CI secret | Local variable | Value |
|---|---|---|
| `TRELLIS_KEYSTORE_B64` | `TRELLIS_KEYSTORE` (path) | the keystore (base64 in CI) |
| `TRELLIS_KEYSTORE_PASSWORD` | `TRELLIS_KEYSTORE_PASSWORD`, `TRELLIS_KEY_PASSWORD` | its password |
| | `TRELLIS_KEY_ALIAS` | `trellis` |

Keep the keystore safe: Android only installs updates signed with the same
key. Without the secrets, CI publishes the debug build instead.

Releases from 0.9.0 on are signed with the release key; the certificate's
SHA-256 fingerprint is

    86:13:41:64:BF:92:A7:35:E0:9B:DC:77:9F:21:45:7C:5C:09:1B:0D:F7:71:D5:69:15:9E:84:8D:5F:08:55:DB

(`apksigner verify --print-certs trellis-admin.apk`). Releases up to 0.8.1
were debug-signed, and Android will not update one with the other: uninstall
the old app once before installing 0.9.0. The app keeps its node list,
trusted certificates and sign-in in its own storage, so you add the primary
and accept its certificate again after that. Updates after 0.9.0 install
over it as usual.
