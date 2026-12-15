package io.github.jad3675.trellis.net

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.Inet4Address
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.SocketTimeoutException

/** The daemon's UDP beacon (internal/discovery). */
@Serializable
data class Beacon(
    val v: Int = 0,
    val kind: String = "",
    val node: String = "",
    val name: String = "",
    val cluster: String = "",
    val network: String = "",
    val epoch: Long = 0,
    val version: Long = 0,
    @SerialName("api_port") val apiPort: Int = 0,
    @SerialName("admin_port") val adminPort: Int = 0,
    val adopting: Boolean = false,
)

/**
 * A node heard on the network. Beacons are unauthenticated, so this is only
 * a shortcut for typing an address: the TLS pin still decides trust.
 */
data class FoundNode(
    val nodeId: String,
    val name: String,
    val kind: String,
    val network: String,
    val adopting: Boolean,
    val address: String, // host[:port] for TrellisApi
    val seenAt: Long,
)

const val BEACON_PORT = 4747

private val nodeIdRe = Regex("^[0-9a-f]{32}$")

/** Parses one datagram; null if it is not a usable Trellis beacon. */
fun parseBeacon(data: ByteArray, length: Int, from: InetAddress, now: Long): FoundNode? {
    val b = runCatching {
        TrellisJson.decodeFromString(Beacon.serializer(), String(data, 0, length, Charsets.UTF_8))
    }.getOrNull() ?: return null
    if (b.v != 1 || !nodeIdRe.matches(b.node) || b.kind !in setOf("primary", "member", "seeking")) return null
    // Only IPv4: OkHttp cannot dial link-local IPv6 with a zone, and every
    // node also beacons over IPv4 once it has a DHCP lease.
    if (from !is Inet4Address) return null
    val port = b.adminPort.takeIf { it in 1..65535 } ?: 443
    val host = from.hostAddress ?: return null
    return FoundNode(
        nodeId = b.node,
        name = b.name.take(64),
        kind = b.kind,
        network = b.network.take(64),
        adopting = b.adopting,
        address = if (port == 443) host else "$host:$port",
        seenAt = now,
    )
}

/**
 * Listens for beacons while started. [beforeStart]/[afterStop] let Android
 * hold a Wi-Fi multicast lock, without which many phones drop broadcasts.
 */
class BeaconListener(
    private val port: Int = BEACON_PORT,
    private val expireMs: Long = 20_000,
    private val beforeStart: () -> Unit = {},
    private val afterStop: () -> Unit = {},
) {
    private val _found = MutableStateFlow<List<FoundNode>>(emptyList())
    val found: StateFlow<List<FoundNode>> = _found.asStateFlow()
    private var job: Job? = null
    private var socket: DatagramSocket? = null

    /** The bound UDP port (useful when constructed with port 0 in tests). */
    val localPort: Int? get() = socket?.localPort

    @Synchronized
    fun start(scope: CoroutineScope) {
        if (job?.isActive == true) return
        beforeStart()
        val sock = DatagramSocket(null).apply {
            reuseAddress = true
            broadcast = true
            soTimeout = 1000
            // Qualified: inside apply, a bare `port` is DatagramSocket.getPort() (-1).
            bind(InetSocketAddress(this@BeaconListener.port))
        }
        socket = sock
        job = scope.launch(Dispatchers.IO) {
            val seen = LinkedHashMap<String, FoundNode>()
            val buf = ByteArray(2048)
            try {
                while (isActive) {
                    val now = System.currentTimeMillis()
                    try {
                        val pkt = DatagramPacket(buf, buf.size)
                        sock.receive(pkt)
                        parseBeacon(pkt.data, pkt.length, pkt.address, now)?.let { seen[it.nodeId] = it }
                    } catch (_: SocketTimeoutException) {
                        // fall through to expiry
                    }
                    seen.values.removeAll { now - it.seenAt > expireMs }
                    _found.value = seen.values.sortedWith(
                        compareBy<FoundNode>({ kindOrder(it.kind) }, { it.network }, { it.name }),
                    )
                }
            } catch (_: Exception) {
                if (isActive) delay(1000)
            }
        }
    }

    @Synchronized
    fun stop() {
        job?.cancel()
        job = null
        socket?.close()
        socket = null
        _found.value = emptyList()
        afterStop()
    }

    private fun kindOrder(k: String) = when (k) {
        "primary" -> 0
        "member" -> 1
        else -> 2
    }
}
