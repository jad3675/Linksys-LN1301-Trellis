package io.github.jad3675.trellis.net

import kotlinx.serialization.json.jsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ModelsTest {
    private fun res(name: String) = javaClass.classLoader!!.getResource(name)!!.readText()

    // Fixtures are real responses captured from a daemon.
    @Test
    fun decodesDaemonResponses() {
        val info = TrellisJson.decodeFromString(Info.serializer(), res("info.json"))
        assertEquals("primary", info.role)
        assertEquals("office", info.name)

        val view = TrellisJson.decodeFromString(DashboardView.serializer(), res("view.json"))
        assertEquals(info.node, view.self)
        assertEquals(149, view.cluster.backhaul.channel)
        assertTrue(view.cluster.ssids.isNotEmpty())
        val me = view.nodes.single { it.self }
        assertTrue(me.primary)
        assertEquals("office", me.name)

        val local = TrellisJson.decodeFromString(LocalStatus.serializer(), res("local.json"))
        assertEquals(info.node, local.node)
    }

    // Generated from the daemon's own Go types (0.3.0).
    @Test
    fun decodesTelemetryAndFirmware() {
        val view = TrellisJson.decodeFromString(DashboardView.serializer(), res("view2.json"))
        val office = view.nodes.single { it.self }
        val st = office.report!!.status!!
        assertEquals("0.3.0-r1", office.report!!.firmware)
        assertEquals(7.5, st.cpuPct, 0.001)
        assertEquals(1000, st.portSpeed["lan1"])
        val nas = st.clients.single { it.hostname == "synology-nas" }
        assertTrue(nas.wired && nas.ifname == "lan1" && nas.speed == 1000 && !nas.idle)
        assertTrue(st.clients.single { it.hostname == "brother-printer" }.idle)
        val pixel = st.clients.single { it.hostname == "johns-pixel" }
        assertEquals(-52, pixel.signal)
        assertEquals(12.5e6, pixel.txBps, 1.0)
        assertEquals("upstairs", office.neighbors.first().name)
        assertEquals(-69, office.neighbors.first().signal)
        assertTrue(office.neighbors.first().node.isNotBlank())
        assertEquals("zabbix", view.cluster.snmp.user)
        assertEquals("", view.cluster.snmp.authPass) // never sent to the UI
        assertEquals("v3", view.cluster.snmp.traps.single().version)

        val cl = TrellisJson.decodeFromString(ClientList.serializer(), res("clients.json"))
        assertEquals(9, cl.clients.size)
        assertEquals(2, cl.clients.first().roams)
        assertEquals("office", cl.clients.first().nodeName)
        assertEquals(30, cl.clients.single { it.ip == "192.168.30.12" }.vlan)
        assertEquals("upstairs", cl.roams.first().fromName)

        val ev = TrellisJson.decodeFromString(EventList.serializer(), res("events.json")).events
        assertEquals("backhaul_degraded", ev.first().kind)
        assertEquals("upstairs", ev.first().peerName)

        val m = TrellisJson.decodeFromString(Metrics.serializer(), res("metrics.json"))
        assertEquals(10, m.step)
        val clients = m.series["clients"]!!
        assertEquals(360, clients.size)
        assertTrue("gaps decode as null", clients.any { it == null })
        assertTrue(m.series.keys.any { it.startsWith("link.") && it.endsWith(".tq") })

        val fw = TrellisJson.decodeFromString(UpgradeStatus.serializer(), res("firmware.json"))
        assertTrue(fw.running && fw.image!!.info!!.valid)
        assertEquals(listOf("done", "downloading", "queued"), fw.nodes.map { it.state })
        assertEquals(fw.self, fw.nodes.last().node)

        val local = TrellisJson.decodeFromString(LocalStatus.serializer(), res("local2.json"))
        assertEquals("office", local.meshPeers.first().name)
    }

    @Test
    fun snmpUsesDaemonFieldNames() {
        val obj = TrellisJson.parseToJsonElement(TrellisJson.encodeToString(Snmp.serializer(), Snmp(enabled = true, user = "z"))).jsonObject
        assertTrue(obj.keys.containsAll(listOf("enabled", "user", "auth_pass", "priv_pass", "v2c", "community", "sources", "traps", "min_tq", "min_signal")))
    }

    @Test
    fun nodeUpdateOmitsUntouchedFields() {
        val json = TrellisJson.encodeToString(NodeUpdate.serializer(), NodeUpdate(name = "kitchen"))
        val obj = TrellisJson.parseToJsonElement(json).jsonObject
        assertEquals(setOf("name"), obj.keys)
    }

    @Test
    fun settingsUsesDaemonFieldNames() {
        val s = SettingsRequest("Home", "US", true, RadioDefaults(), BackhaulSettings(149, 80, false), emptyList())
        val obj = TrellisJson.parseToJsonElement(TrellisJson.encodeToString(SettingsRequest.serializer(), s)).jsonObject
        assertEquals(setOf("name", "country", "roaming", "radios", "backhaul", "ssh_keys"), obj.keys)
        assertEquals(setOf("channel", "width", "rotate_key"), obj["backhaul"]!!.jsonObject.keys)
        assertFalse(obj.containsKey("sshKeys"))
    }
}
