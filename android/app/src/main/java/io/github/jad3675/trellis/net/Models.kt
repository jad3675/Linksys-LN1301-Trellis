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
)

@Serializable
data class MeshNeighbor(
    val mac: String = "",
    val iface: String = "",
    @SerialName("last_seen_ms") val lastSeenMs: Int = 0,
    val tq: Int = 0,
)

@Serializable
data class WifiClient(
    val mac: String = "",
    val ifname: String = "",
    val signal: Int = 0,
)

@Serializable
data class IfaceRadio(
    val ifname: String = "",
    val channel: Int = 0,
    val width: Int = 0,
    val up: Boolean = false,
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
    val clients: List<WifiClient> = emptyList(),
    val ifaces: List<IfaceRadio> = emptyList(),
)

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
)

@Serializable
data class NeighborView(
    val mac: String = "",
    val name: String = "",
    val tq: Int = 0,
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
)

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
