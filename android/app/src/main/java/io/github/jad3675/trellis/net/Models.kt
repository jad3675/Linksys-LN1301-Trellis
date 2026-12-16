package io.github.jad3675.trellis.net

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

// Mirrors the daemon's JSON (internal/node, internal/config, internal/api).
// Unknown fields are ignored so a newer daemon does not break the app.

@Serializable
data class Info(
    val node: String = "",
    val name: String = "",
    val role: String = "",
    val network: String = "",
    val version: Long = 0,
    val primary: String = "",
    @SerialName("primary_name") val primaryName: String = "",
    @SerialName("primary_url") val primaryUrl: String = "",
    val adopting: Boolean = false,
)

@Serializable
data class Backhaul(
    @SerialName("mesh_id") val meshId: String = "",
    val key: String = "",
    val channel: Int = 149,
    val width: Int = 80,
)

@Serializable
data class RadioDefaults(
    @SerialName("channel_2g") val channel2g: String = "auto",
    @SerialName("channel_5g") val channel5g: String = "auto",
    @SerialName("width_2g") val width2g: Int = 20,
    @SerialName("width_5g") val width5g: Int = 80,
)

@Serializable
data class Ssid(
    val id: String = "",
    val name: String = "",
    val security: String = "wpa2-wpa3",
    val key: String = "",
    val bands: List<String> = listOf("2g", "5g"),
    val vlan: Int = 0,
    val hidden: Boolean = false,
    val isolate: Boolean = false,
    val disabled: Boolean = false,
)

@Serializable
data class RosterNode(
    val id: String = "",
    val name: String = "",
    @SerialName("channel_2g") val channel2g: String = "",
    @SerialName("channel_5g") val channel5g: String = "",
    @SerialName("backhaul_radio") val backhaulRadio: String = "",
)

@Serializable
data class Cluster(
    val id: String = "",
    val name: String = "",
    val version: Long = 0,
    val epoch: Long = 0,
    val primary: String = "",
    val country: String = "US",
    val roaming: Boolean = true,
    @SerialName("ssh_keys") val sshKeys: List<String> = emptyList(),
    val backhaul: Backhaul = Backhaul(),
    val radios: RadioDefaults = RadioDefaults(),
    val ssids: List<Ssid> = emptyList(),
    val nodes: List<RosterNode> = emptyList(),
    val snmp: Snmp = Snmp(),
)

@Serializable
data class TrapTarget(
    val host: String = "",
    val port: Int = 162,
    val version: String = "v3",
)

/** SNMP settings. Passphrases and the community come back blank; blank keeps the current value. */
@Serializable
data class Snmp(
    val enabled: Boolean = false,
    val location: String = "",
    val contact: String = "",
    val user: String = "",
    @SerialName("auth_pass") val authPass: String = "",
    @SerialName("priv_pass") val privPass: String = "",
    val v2c: Boolean = false,
    val community: String = "",
    val sources: List<String> = emptyList(),
    val traps: List<TrapTarget> = emptyList(),
    @SerialName("engine_id") val engineId: String = "",
    @SerialName("min_tq") val minTq: Int = 0,
    @SerialName("min_signal") val minSignal: Int = 0,
)

@Serializable
data class MeshNeighbor(
    val mac: String = "",
    val iface: String = "",
    @SerialName("last_seen_ms") val lastSeenMs: Int = 0,
    val tq: Int = 0,
    val signal: Int = 0,
    @SerialName("tx_rate") val txRate: Double = 0.0,
    @SerialName("rx_rate") val rxRate: Double = 0.0,
    /** Not carrying traffic now; the rates are from [rateAge] seconds ago. */
    val idle: Boolean = false,
    @SerialName("rate_age") val rateAge: Long = 0,
)

/** A client of one node: a Wi-Fi station or a device on an edge port. */
@Serializable
data class Client(
    val mac: String = "",
    val ifname: String = "",
    val ssid: String = "",
    val band: String = "",
    val signal: Int = 0,
    @SerialName("tx_rate") val txRate: Double = 0.0,
    @SerialName("rx_rate") val rxRate: Double = 0.0,
    @SerialName("tx_bytes") val txBytes: Long = 0,
    @SerialName("rx_bytes") val rxBytes: Long = 0,
    @SerialName("tx_bps") val txBps: Double = 0.0,
    @SerialName("rx_bps") val rxBps: Double = 0.0,
    val connected: Long = 0,
    val inactive: Long = 0,
    val ip: String = "",
    val hostname: String = "",
    val wired: Boolean = false,
    val vlan: Int = 0,
    val speed: Int = 0,
    val idle: Boolean = false,
)

@Serializable
data class IfaceRadio(
    val ifname: String = "",
    val role: String = "",
    val ssid: String = "",
    val band: String = "",
    val channel: Int = 0,
    val width: Int = 0,
    val up: Boolean = false,
    val clients: Int = 0,
)

@Serializable
data class NodeStatus(
    val hostname: String = "",
    val release: String = "",
    val uptime: Long = 0,
    val load: List<Double> = emptyList(),
    @SerialName("mem_total") val memTotal: Long = 0,
    @SerialName("mem_avail") val memAvail: Long = 0,
    val ipv4: List<String> = emptyList(),
    val wired: List<String> = emptyList(),
    @SerialName("mesh_macs") val meshMacs: List<String> = emptyList(),
    val neighbors: List<MeshNeighbor> = emptyList(),
    val clients: List<Client> = emptyList(),
    val ifaces: List<IfaceRadio> = emptyList(),
    @SerialName("cpu_pct") val cpuPct: Double = 0.0,
    @SerialName("port_speed") val portSpeed: Map<String, Int> = emptyMap(),
)

@Serializable
data class UpgradeProgress(val state: String = "", val detail: String = "")

@Serializable
data class Report(
    val role: String = "",
    @SerialName("applied_version") val appliedVersion: Long = 0,
    @SerialName("failed_version") val failedVersion: Long = 0,
    val verifying: Boolean = false,
    @SerialName("apply_error") val applyError: String = "",
    val warnings: List<String> = emptyList(),
    @SerialName("backhaul_radio") val backhaulRadio: String = "",
    @SerialName("shared_radio") val sharedRadio: Boolean = false,
    val status: NodeStatus? = null,
    val firmware: String = "",
    val upgrade: UpgradeProgress? = null,
)

@Serializable
data class NeighborView(
    val mac: String = "",
    val node: String = "",
    val name: String = "",
    val tq: Int = 0,
    val signal: Int = 0,
    @SerialName("tx_rate") val txRate: Double = 0.0,
    @SerialName("rx_rate") val rxRate: Double = 0.0,
    val idle: Boolean = false,
    @SerialName("rate_age") val rateAge: Long = 0,
    val iface: String = "",
)

// Go embeds config.Node in NodeView, so roster fields arrive flattened.
@Serializable
data class NodeView(
    val id: String = "",
    val name: String = "",
    @SerialName("channel_2g") val channel2g: String = "",
    @SerialName("channel_5g") val channel5g: String = "",
    @SerialName("backhaul_radio") val backhaulRadio: String = "",
    val primary: Boolean = false,
    val self: Boolean = false,
    val online: Boolean = false,
    @SerialName("last_seen") val lastSeen: String = "",
    val addr: String = "",
    val report: Report? = null,
    val neighbors: List<NeighborView> = emptyList(),
    @SerialName("reboot_pending") val rebootPending: Boolean = false,
)

@Serializable
data class Pending(
    val id: String = "",
    val name: String = "",
    val addr: String = "",
    val at: String = "",
)

@Serializable
data class DashboardView(
    val self: String = "",
    val cluster: Cluster = Cluster(),
    val nodes: List<NodeView> = emptyList(),
    val pending: List<Pending> = emptyList(),
    @SerialName("adopt_left") val adoptLeft: Int = 0,
    val staging: Boolean = false,
)

// Go embeds Info in LocalStatus.
@Serializable
data class LocalStatus(
    val node: String = "",
    val name: String = "",
    val role: String = "",
    val network: String = "",
    val version: Long = 0,
    val primary: String = "",
    @SerialName("primary_name") val primaryName: String = "",
    @SerialName("primary_url") val primaryUrl: String = "",
    val report: Report = Report(),
    @SerialName("last_contact") val lastContact: String = "",
    val heard: List<String> = emptyList(),
    @SerialName("mesh_peers") val meshPeers: List<MeshPeer> = emptyList(),
)

@Serializable
data class MeshPeer(val mac: String = "", val node: String = "", val name: String = "")

// ---- telemetry, events, firmware ----

/** A client as the primary reports it (Go embeds Client, so fields are flat). */
@Serializable
data class ClientView(
    val mac: String = "",
    val ifname: String = "",
    val ssid: String = "",
    val band: String = "",
    val signal: Int = 0,
    @SerialName("tx_rate") val txRate: Double = 0.0,
    @SerialName("rx_rate") val rxRate: Double = 0.0,
    @SerialName("tx_bps") val txBps: Double = 0.0,
    @SerialName("rx_bps") val rxBps: Double = 0.0,
    val connected: Long = 0,
    val inactive: Long = 0,
    val ip: String = "",
    val hostname: String = "",
    val wired: Boolean = false,
    val vlan: Int = 0,
    val speed: Int = 0,
    val idle: Boolean = false,
    val node: String = "",
    @SerialName("node_name") val nodeName: String = "",
    val roams: Int = 0,
)

@Serializable
data class RoamEvent(
    val at: String = "",
    val mac: String = "",
    val from: String = "",
    val to: String = "",
    @SerialName("from_name") val fromName: String = "",
    @SerialName("to_name") val toName: String = "",
)

@Serializable
data class ClientList(val clients: List<ClientView> = emptyList(), val roams: List<RoamEvent> = emptyList())

@Serializable
data class Event(
    val at: String = "",
    val kind: String = "",
    val node: String = "",
    @SerialName("node_name") val nodeName: String = "",
    val peer: String = "",
    @SerialName("peer_name") val peerName: String = "",
    val detail: String = "",
)

@Serializable
data class EventList(val events: List<Event> = emptyList())

/** A window of history; null points are gaps. */
@Serializable
data class Metrics(
    val range: String = "1h",
    val step: Int = 10,
    val start: Long = 0,
    val series: Map<String, List<Double?>> = emptyMap(),
)

@Serializable
data class FirmwareInfo(
    val dist: String = "",
    val version: String = "",
    val revision: String = "",
    val target: String = "",
    val devices: List<String> = emptyList(),
    /** Trellis version marked into the image by the Trellis build; empty for anything else. */
    val trellis: String = "",
    val valid: Boolean = false,
    val problem: String = "",
)

@Serializable
data class FirmwareImage(
    val name: String = "",
    val size: Long = 0,
    val sha256: String = "",
    val uploaded: String = "",
    val info: FirmwareInfo? = null,
    val warning: String = "",
)

@Serializable
data class NodeUpgrade(
    val node: String = "",
    val name: String = "",
    val state: String = "",
    val detail: String = "",
    val from: String = "",
    val to: String = "",
)

@Serializable
data class UpgradeStatus(
    val image: FirmwareImage? = null,
    val running: Boolean = false,
    val cancelled: Boolean = false,
    val nodes: List<NodeUpgrade> = emptyList(),
    val self: String = "",
    /** RFC 3339, set while a rollout waits to start. */
    @SerialName("scheduled_at") val scheduledAt: String? = null,
    @SerialName("scheduled_self") val scheduledSelf: Boolean = false,
    /** The primary's clock, and whether NTP has confirmed it. */
    val now: String = "",
    @SerialName("clock_synced") val clockSynced: Boolean = true,
)

@Serializable
data class TrapTestResult(val sent: Int = 0, val errors: List<String> = emptyList())

// ---- request bodies (the daemon rejects unknown fields) ----

@Serializable
data class SetupRequest(
    val password: String,
    @SerialName("network_name") val networkName: String,
    @SerialName("node_name") val nodeName: String,
    val country: String,
    val ssid: String,
    val security: String,
    val key: String,
)

@Serializable
data class BackhaulSettings(
    val channel: Int,
    val width: Int,
    @SerialName("rotate_key") val rotateKey: Boolean,
)

@Serializable
data class SettingsRequest(
    val name: String,
    val country: String,
    val roaming: Boolean,
    val radios: RadioDefaults,
    val backhaul: BackhaulSettings,
    @SerialName("ssh_keys") val sshKeys: List<String>,
)

@Serializable
data class NodeUpdate(
    val name: String? = null,
    @SerialName("channel_2g") val channel2g: String? = null,
    @SerialName("channel_5g") val channel5g: String? = null,
    @SerialName("backhaul_radio") val backhaulRadio: String? = null,
)

@Serializable
data class PasswordChange(val current: String, val new: String)

@Serializable
data class LoginRequest(val password: String)

@Serializable
data class AdoptRequest(val seconds: Int)

@Serializable
data class ErrorBody(val error: String = "")

@Serializable
data class UpgradeStart(
    @SerialName("include_self") val includeSelf: Boolean,
    /** RFC 3339; null starts now. */
    val at: String? = null,
)
