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
    /** "" (BATMAN_IV) or "batman_v". */
    val routing: String = "",
)

@Serializable
data class RadioDefaults(
    @SerialName("channel_2g") val channel2g: String = "auto",
    @SerialName("channel_5g") val channel5g: String = "auto",
    @SerialName("width_2g") val width2g: Int = 20,
    @SerialName("width_5g") val width5g: Int = 80,
    /** 802.11b on 2.4 GHz: "" (5.5/11 Mbps, the default), "full" or "off". */
    @SerialName("legacy_2g") val legacy2g: String = "",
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
    @SerialName("no_fast_roaming") val noFastRoaming: Boolean = false,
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
    /** BATMAN_V's link estimate in Mbit/s; 0 under BATMAN_IV, which has [tq] instead. */
    val throughput: Double = 0.0,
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
    val slots: SlotInfo? = null,
)

/** Dual-boot firmware slots. */
@Serializable
data class SlotInfo(
    val current: Int = 0,
    val next: Int = 0,
    val recovery: Boolean = false,
    val slots: List<Slot> = emptyList(),
    val trial: String = "",
    val failed: String = "",
)

@Serializable
data class Slot(
    val n: Int = 0,
    val version: String = "",
    val active: Boolean = false,
    val next: Boolean = false,
    val trial: Boolean = false,
    val failed: Boolean = false,
)

@Serializable
data class SlotSwitch(val slot: Int, val force: Boolean = false)

/** A node-to-node speed test. */
@Serializable
data class LinkResult(
    val at: String = "",
    val from: String = "",
    val to: String = "",
    @SerialName("from_name") val fromName: String = "",
    @SerialName("to_name") val toName: String = "",
    @SerialName("down_mbps") val downMbps: Double = 0.0,
    @SerialName("up_mbps") val upMbps: Double = 0.0,
    @SerialName("idle_ms") val idleMs: Double = 0.0,
    @SerialName("down_ms") val downMs: Double = 0.0,
    @SerialName("up_ms") val upMs: Double = 0.0,
    val path: String = "",
    val error: String = "",
)

@Serializable
data class LinkResults(val results: List<LinkResult> = emptyList())

@Serializable
data class LinkTestRequest(val from: String, val to: String)

@Serializable
data class SpeedNode(val id: String = "", val name: String = "", val ip: String = "", val token: String = "")

/** Where this phone can run the Wi-Fi test. */
@Serializable
data class DeviceSpeed(
    val node: String = "",
    val mac: String = "",
    val band: String = "",
    val signal: Int = 0,
    val wired: Boolean = false,
    val nodes: List<SpeedNode> = emptyList(),
    val mesh: LinkResult? = null,
    val port: Int = 80,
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
    /** BATMAN_V's link estimate in Mbit/s; 0 under BATMAN_IV, which has [tq] instead. */
    val throughput: Double = 0.0,
    /** None of this node's routes go through the neighbour: the mesh routes around it. */
    val unused: Boolean = false,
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
    val caps: ClientCaps? = null,
    @SerialName("air_cost") val airCost: Double = 0.0,
    val steer: SteerState? = null,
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
    /** When ntpd last reported on the clock; empty if it has not since boot. */
    @SerialName("clock_checked_at") val clockCheckedAt: String = "",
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

// ---- radio management ----

@Serializable
data class ClientCaps(
    val btm: Boolean = false,
    val beacon: Boolean = false,
    val nr: Boolean = false,
    val mbo: Boolean = false,
    val ht: Boolean = false,
    val vht: Boolean = false,
    val he: Boolean = false,
    /** Associated using fast roaming (802.11r). */
    val ft: Boolean = false,
    val streams: Int = 0,
)

/** One device in the two-week history. */
@Serializable
data class DeviceSummary(
    val mac: String = "",
    val name: String = "",
    val connected: Boolean = false,
    val last: String = "",
    val node: String = "",
    @SerialName("node_name") val nodeName: String = "",
    val ft: Boolean = false,
    @SerialName("roams_24h") val roams24h: Int = 0,
    @SerialName("drops_1h") val drops1h: Int = 0,
    @SerialName("drops_24h") val drops24h: Int = 0,
)

@Serializable
data class HistoryUsage(val devices: Int = 0, val bytes: Long = 0, val oldest: String = "", val limit: Long = 0, val days: Int = 14)

@Serializable
data class DevicesView(val devices: List<DeviceSummary> = emptyList(), val usage: HistoryUsage = HistoryUsage())

@Serializable
data class DevEvent(
    val at: String = "",
    val kind: String = "",
    val node: String = "",
    val band: String = "",
    val from: String = "",
    @SerialName("from_band") val fromBand: String = "",
    val signal: Int = 0,
    val ft: Boolean = false,
    val gap: Int = 0,
    val detail: String = "",
)

@Serializable
data class DevHour(
    val t: Long = 0,
    val node: String = "",
    val band: String = "",
    val n: Int = 0,
    @SerialName("sig_min") val sigMin: Int = 0,
    @SerialName("sig_max") val sigMax: Int = 0,
    val avg: Int = 0,
    val roams: Int = 0,
    val drops: Int = 0,
)

/** A device's two-week history. */
@Serializable
data class DeviceDetail(
    val mac: String = "",
    val name: String = "",
    val connected: Boolean = false,
    val last: String = "",
    @SerialName("node_name") val nodeName: String = "",
    val ft: Boolean = false,
    @SerialName("roams_24h") val roams24h: Int = 0,
    @SerialName("drops_1h") val drops1h: Int = 0,
    @SerialName("drops_24h") val drops24h: Int = 0,
    val first: String = "",
    val events: List<DevEvent> = emptyList(),
    val hours: List<DevHour> = emptyList(),
    val nodes: Map<String, String> = emptyMap(),
)

@Serializable
data class SteerTarget(val node: String = "", val band: String = "", val bssid: String = "", val signal: Int = 0, val source: String = "")

@Serializable
data class SteerAttempt(
    val at: String = "",
    val mac: String = "",
    val kind: String = "",
    @SerialName("from_node") val fromNode: String = "",
    @SerialName("from_band") val fromBand: String = "",
    @SerialName("to_node") val toNode: String = "",
    @SerialName("to_band") val toBand: String = "",
    val signal: Int = 0,
    val expected: Int = 0,
    val sent: Boolean = false,
    val outcome: String = "",
    // Set in the Wi-Fi view's recent list.
    val name: String = "",
    @SerialName("from_name") val fromName: String = "",
    @SerialName("to_name") val toName: String = "",
)

@Serializable
data class SignalSample(val at: String = "", val node: String = "", val band: String = "", val signal: Int = 0)

@Serializable
data class SteerState(
    val sticky: Boolean = false,
    @SerialName("sticky_since") val stickySince: String = "",
    val target: SteerTarget? = null,
    @SerialName("wont_steer") val wontSteer: Boolean = false,
    val steerable: Boolean = false,
    val asked: Int = 0,
    val moved: Int = 0,
    val attempts: List<SteerAttempt> = emptyList(),
    val signals: List<SignalSample> = emptyList(),
)

/** One client with its history (GET /api/clients/{mac}); Go embeds ClientView. */
@Serializable
data class ClientDetail(
    val mac: String = "",
    val ifname: String = "",
    val ssid: String = "",
    val band: String = "",
    val signal: Int = 0,
    @SerialName("tx_rate") val txRate: Double = 0.0,
    @SerialName("rx_rate") val rxRate: Double = 0.0,
    val ip: String = "",
    val hostname: String = "",
    val wired: Boolean = false,
    val node: String = "",
    @SerialName("node_name") val nodeName: String = "",
    val caps: ClientCaps? = null,
    @SerialName("air_cost") val airCost: Double = 0.0,
    val steer: SteerState = SteerState(),
    @SerialName("roams_log") val roamsLog: List<RoamEvent> = emptyList(),
)

@Serializable
data class WifiSettings(
    val steer: String = "",
    @SerialName("band_steer") val bandSteer: Boolean = false,
    @SerialName("sticky_dbm") val stickyDbm: Int = 0,
    @SerialName("survey_at") val surveyAt: String = "",
    val tz: String = "",
    @SerialName("auto_apply") val autoApply: Boolean = false,
    @SerialName("scan_backhaul") val scanBackhaul: Boolean = false,
    val power: String = "",
    /** Every automatic radio and client action off. Set with its own call. */
    @SerialName("hands_off") val handsOff: Boolean = false,
)

@Serializable
data class HandsOff(val on: Boolean)

// ------------------------------------------------------------------ mesh routing

@Serializable
data class RoutingRequest(val routing: String)

/** The mesh's batman-adv routing algorithm ("batman_iv" or "batman_v"). */
@Serializable
data class RoutingView(
    val routing: String = "batman_iv",
    val nodes: List<RoutingNode> = emptyList(),
    val trial: RoutingTrial? = null,
    val last: RoutingResult? = null,
    val preview: RoutingPreview? = null,
)

@Serializable
data class RoutingNode(val id: String = "", val name: String = "", val online: Boolean = false, val running: String = "")

/** A switch the primary is watching; it undoes itself at [deadline]. */
@Serializable
data class RoutingTrial(
    val from: String = "",
    val to: String = "",
    val version: Long = 0,
    val started: String = "",
    val deadline: String = "",
    val expect: List<String> = emptyList(),
)

@Serializable
data class RoutingResult(val at: String = "", val to: String = "", val ok: Boolean = false, val detail: String = "")

@Serializable
data class RoutingPreview(
    val uplinks: List<String> = emptyList(),
    val paths: List<PreviewPath> = emptyList(),
    val note: String = "",
    val changes: Int = 0,
    val basis: Map<String, Int> = emptyMap(),
)

@Serializable
data class PreviewPath(
    val node: String = "",
    val now: List<String>? = null,
    @SerialName("now_mbps") val nowMbps: Double = 0.0,
    val v: List<String>? = null,
    @SerialName("v_mbps") val vMbps: Double = 0.0,
    val changed: Boolean = false,
)

/** PUT /api/wifi: the settings plus fast roaming. */
@Serializable
data class WifiSettingsRequest(
    val steer: String,
    @SerialName("band_steer") val bandSteer: Boolean,
    @SerialName("sticky_dbm") val stickyDbm: Int,
    @SerialName("survey_at") val surveyAt: String,
    val tz: String,
    @SerialName("auto_apply") val autoApply: Boolean,
    @SerialName("scan_backhaul") val scanBackhaul: Boolean,
    val roaming: Boolean,
    val power: String = "",
)

@Serializable
data class Util(val busy: Double = 0.0, val self: Double = 0.0, val other: Double = 0.0, val tx: Double = 0.0)

@Serializable
data class SurveyNet(val bssid: String = "", val ssid: String = "", val channel: Int = 0, val width: Int = 0, val signal: Int = 0)

@Serializable
data class ChanBusy(val channel: Int = 0, val busy: Double = 0.0)

@Serializable
data class RadioView(
    val ifname: String = "",
    val role: String = "",
    val band: String = "",
    val ssid: String = "",
    val channel: Int = 0,
    val width: Int = 0,
    val clients: Int = 0,
    val util: Util? = null,
    val dfs: Boolean = false,
    @SerialName("tx_power") val txPower: Double = 0.0,
    @SerialName("power_cap") val powerCap: Int = 0,
    @SerialName("power_max") val powerMax: Int = 0,
    @SerialName("power_ignored") val powerIgnored: Boolean = false,
    /** Backhaul: the estimated part of "other" that is this mesh's own nodes. */
    @SerialName("mesh_other") val meshOther: Double? = null,
    val nets: List<SurveyNet> = emptyList(),
    @SerialName("nets_all") val netsAll: Int = 0,
    val busy: List<ChanBusy> = emptyList(),
    val error: String = "",
)

@Serializable
data class NodeRadios(
    val node: String = "",
    val name: String = "",
    val online: Boolean = false,
    val radar: List<Int> = emptyList(),
    val radios: List<RadioView> = emptyList(),
)

@Serializable
data class SurveyStatus(
    val running: Boolean = false,
    val started: String = "",
    val done: Int = 0,
    val total: Int = 0,
    val current: String = "",
    val failed: List<String> = emptyList(),
    val last: String = "",
)

@Serializable
data class Quality(val networks: Int = 0, val strong: Int = 0, val busy: Double = 0.0, val shared: Int = 0)

@Serializable
data class PlanMove(
    val kind: String = "channel",
    val node: String = "",
    @SerialName("node_name") val nodeName: String = "",
    val radio: String = "",
    val band: String = "",
    val from: Int = 0,
    val to: Int = 0,
    val dfs: Boolean = false,
    val before: Quality = Quality(),
    val after: Quality = Quality(),
    @SerialName("from_power") val fromPower: Int = 0,
    @SerialName("to_power") val toPower: Int = 0,
    @SerialName("max_power") val maxPower: Int = 0,
    val reason: String = "",
)

@Serializable
data class ChannelPlan(
    val at: String = "",
    val moves: List<PlanMove> = emptyList(),
    val worth: Boolean = false,
    val summary: String = "",
)

@Serializable
data class BackhaulAdvice(val current: Int = 0, val best: Int = 0, val worth: Boolean = false, val nodes: Int = 0, val summary: String = "")

@Serializable
data class SteerStats(
    val asked: Int = 0,
    val moved: Int = 0,
    val stayed: Int = 0,
    val observed: Int = 0,
    val sticky: Int = 0,
    @SerialName("wont_steer") val wontSteer: Int = 0,
)

@Serializable
data class Insight(val level: String = "", val title: String = "", val detail: String = "", val action: String = "")

@Serializable
data class WifiView(
    val settings: WifiSettings = WifiSettings(),
    val roaming: Boolean = false,
    val mode: String = "observe",
    val nodes: List<NodeRadios> = emptyList(),
    val survey: SurveyStatus = SurveyStatus(),
    val plan: ChannelPlan? = null,
    val backhaul: BackhaulAdvice? = null,
    val steering: SteerStats = SteerStats(),
    val recent: List<SteerAttempt> = emptyList(),
    val insights: List<Insight> = emptyList(),
)

// ---- configuration history ----

@Serializable
data class HistEntry(val version: Long = 0, val at: String = "", val source: String = "", val changes: List<String> = emptyList())

@Serializable
data class HistoryList(val versions: List<HistEntry> = emptyList())

@Serializable
data class RestorePreview(val version: Long = 0, val changes: List<String> = emptyList(), val applied: Long = 0)

// ---- alerts ----

@Serializable
data class AlertStatus(
    val sent: Int = 0,
    val failed: Int = 0,
    val dropped: Int = 0,
    @SerialName("last_ok") val lastOk: String = "",
    @SerialName("last_error") val lastError: String = "",
    @SerialName("last_fail") val lastFail: String = "",
    val queued: Int = 0,
)

/** An alert target; [status] is filled in views only and never sent back. */
@Serializable
data class AlertTarget(
    val id: String = "",
    val name: String = "",
    val kind: String = "ntfy",
    val url: String = "",
    val token: String = "",
    val events: List<String> = emptyList(),
    val disabled: Boolean = false,
    @kotlinx.serialization.Transient val status: AlertStatus = AlertStatus(),
)

@Serializable
data class AlertTargetView(
    val id: String = "",
    val name: String = "",
    val kind: String = "ntfy",
    val url: String = "",
    val token: String = "",
    val events: List<String> = emptyList(),
    val disabled: Boolean = false,
    val status: AlertStatus = AlertStatus(),
) {
    fun target() = AlertTarget(id, name, kind, url, token, events, disabled)
}

@Serializable
data class AlertsView(
    val targets: List<AlertTargetView> = emptyList(),
    val events: List<String> = emptyList(),
    val defaults: List<String> = emptyList(),
    val titles: Map<String, String> = emptyMap(),
)

@Serializable
data class AlertsSave(val targets: List<AlertTarget>)

// ------------------------------------------------------------------ tools

/** A troubleshooting run to start: [tool] on [node] (empty: the primary). */
@Serializable
data class ToolRequest(
    val node: String = "",
    val tool: String = "",
    val target: String = "",
    val count: Int = 0,
    val interval: Double = 0.0,
    val size: Int = 0,
    val df: Boolean = false,
    val rounds: Int = 0,
    val type: String = "",
    val server: String = "",
    val port: Int = 0,
)

@Serializable
data class PingStats(
    val address: String = "",
    val sent: Int = 0,
    val recv: Int = 0,
    val loss: Double = 0.0,
    val min: Double = 0.0,
    val avg: Double = 0.0,
    val max: Double = 0.0,
    val jitter: Double = 0.0,
)

/** One hop of a trace, mtr-style. An empty [addr] means nothing answered. */
@Serializable
data class Hop(
    val ttl: Int = 0,
    val addr: String = "",
    val name: String = "",
    val sent: Int = 0,
    val recv: Int = 0,
    val loss: Double = 0.0,
    val last: Double = 0.0,
    val best: Double = 0.0,
    val avg: Double = 0.0,
    val worst: Double = 0.0,
    val note: String = "",
)

@Serializable
data class DnsRecord(val name: String = "", val type: String = "", val ttl: Long = 0, val data: String = "")

@Serializable
data class DnsResult(
    val server: String = "",
    val query: String = "",
    val type: String = "",
    val rcode: String = "",
    val ms: Double = 0.0,
    val tcp: Boolean = false,
    val authoritative: Boolean = false,
    val answers: List<DnsRecord> = emptyList(),
    val authority: List<DnsRecord> = emptyList(),
)

@Serializable
data class PortResult(val addr: String = "", val open: Boolean = false, val ms: Double = 0.0, val error: String = "")

@Serializable
data class LocateHit(
    val mac: String = "",
    val ip: String = "",
    val hostname: String = "",
    val node: String = "",
    @SerialName("node_name") val nodeName: String = "",
    val connected: Boolean = false,
    val via: String = "",
    val signal: Int = 0,
    @SerialName("last_seen") val lastSeen: String = "",
)

/** A run and its output so far. */
@Serializable
data class ToolJob(
    val id: String = "",
    val node: String = "",
    @SerialName("node_name") val nodeName: String = "",
    val request: ToolRequest = ToolRequest(),
    val started: String = "",
    val ended: String = "",
    val done: Boolean = false,
    val error: String = "",
    val lines: List<String> = emptyList(),
    val ping: PingStats? = null,
    val hops: List<Hop> = emptyList(),
    val dns: DnsResult? = null,
    val port: PortResult? = null,
    val locate: List<LocateHit> = emptyList(),
)

@Serializable
data class ToolLimits(
    @SerialName("max_count") val maxCount: Int = 100,
    @SerialName("min_interval") val minInterval: Double = 0.2,
    @SerialName("max_interval") val maxInterval: Double = 5.0,
    @SerialName("max_size") val maxSize: Int = 1472,
    @SerialName("max_rounds") val maxRounds: Int = 20,
)

@Serializable
data class ToolsView(
    val runs: List<ToolJob> = emptyList(),
    @SerialName("dns_types") val dnsTypes: List<String> = emptyList(),
    val limits: ToolLimits = ToolLimits(),
    @SerialName("dns_server") val dnsServer: String = "",
)
