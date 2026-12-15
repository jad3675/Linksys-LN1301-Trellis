package io.github.jad3675.trellis.net

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress

class DiscoveryTest {
    private val id = "f803b6da0499eb2aeb11f6e89a0cf376"
    private val lan = InetAddress.getByName("192.168.88.20")

    private fun beacon(extra: String = "") =
        """{"v":1,"kind":"primary","node":"$id","name":"office","cluster":"bfdbd753b8eeb1af","network":"Home","epoch":1,"version":3,"api_port":4748$extra}"""

    private fun parse(json: String, from: InetAddress = lan) =
        json.toByteArray().let { parseBeacon(it, it.size, from, 1000L) }

    @Test
    fun parsesDaemonBeacon() {
        val n = parse(beacon(""","admin_port":443,"adopting":true"""))!!
        assertEquals(id, n.nodeId)
        assertEquals("office", n.name)
        assertEquals("Home", n.network)
        assertEquals("192.168.88.20", n.address)
        assertTrue(n.adopting)
    }

    // A datagram captured from a real daemon (beacon.json).
    @Test
    fun parsesCapturedBeacon() {
        val bytes = javaClass.classLoader!!.getResource("beacon.json")!!.readBytes()
        val n = parseBeacon(bytes, bytes.size, InetAddress.getByName("10.8.0.1"), 0L)!!
        assertEquals("office", n.name)
        assertEquals("primary", n.kind)
        assertEquals("Home", n.network)
        assertEquals("10.8.0.1", n.address)
    }

    @Test
    fun nonDefaultAdminPortAndOlderDaemons() {
        assertEquals("192.168.88.20:8443", parse(beacon(""","admin_port":8443"""))!!.address)
        // Daemons before admin_port existed: assume 443.
        assertEquals("192.168.88.20", parse(beacon())!!.address)
    }

    @Test
    fun rejectsJunk() {
        assertNull(parse("not json"))
        assertNull(parse(beacon().replace("\"v\":1", "\"v\":2")))
        assertNull(parse(beacon().replace(id, "nothex")))
        assertNull(parse(beacon().replace("primary", "router")))
        assertNull(parse(beacon(), InetAddress.getByName("fe80::1")))
    }

    @Test
    fun listenerHearsDatagrams() {
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        val l = BeaconListener(port = 0)
        l.start(scope)
        try {
            val port = l.localPort!!
            DatagramSocket().use { s ->
                val b = beacon().toByteArray()
                s.send(DatagramPacket(b, b.size, InetAddress.getLoopbackAddress(), port))
            }
            val deadline = System.currentTimeMillis() + 5000
            while (l.found.value.isEmpty() && System.currentTimeMillis() < deadline) Thread.sleep(50)
            assertEquals(listOf(id), l.found.value.map { it.nodeId })
        } finally {
            l.stop()
            scope.cancel()
        }
    }
}
