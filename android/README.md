# Trellis Admin for Android

Native Kotlin/Compose app for managing a Trellis network. It does everything
the web UI does: nodes, adoption, approval, rename and channel overrides,
reboot and remove, Wi-Fi networks, network settings, password, plus the
member page with promote and leave.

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
