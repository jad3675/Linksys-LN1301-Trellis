package io.github.jad3675.trellis.net

import io.github.jad3675.trellis.ui.devEventText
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
    fun scheduleAndIdleLinks() {
        val st = TrellisJson.decodeFromString(UpgradeStatus.serializer(),
            """{"image":null,"running":false,"nodes":[],"self":"a","scheduled_at":"2026-12-17T08:00:00Z","scheduled_self":true,"now":"2026-12-16T13:07:26Z","clock_synced":false}""")
        assertEquals("2026-12-17T08:00:00Z", st.scheduledAt)
        assertTrue(st.scheduledSelf)
        assertFalse(st.clockSynced)
        val nb = TrellisJson.decodeFromString(NeighborView.serializer(), """{"mac":"02:aa","tx_rate":1200.9,"idle":true,"rate_age":300,"iface":"m"}""")
        assertTrue(nb.idle)
        assertEquals(300L, nb.rateAge)
        // "at" is left out entirely when starting now: the daemon rejects nothing,
        // but an explicit null must not be mistaken for a time.
        val now = TrellisJson.parseToJsonElement(TrellisJson.encodeToString(UpgradeStart.serializer(), UpgradeStart(true))).jsonObject
        assertEquals(setOf("include_self"), now.keys)
        val later = TrellisJson.parseToJsonElement(TrellisJson.encodeToString(UpgradeStart.serializer(), UpgradeStart(false, "2026-12-17T08:00:00Z"))).jsonObject
        assertEquals("\"2026-12-17T08:00:00Z\"", later["at"].toString())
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

    // Radio management (0.7.0), dumped from the Go integration test.
    @Test
    fun decodesWifi() {
        val w = TrellisJson.decodeFromString(WifiView.serializer(), res("wifi.json"))
        assertEquals("on", w.mode)
        assertTrue(w.roaming)
        val member = w.nodes.single { it.radios.any { r -> r.nets.any { n -> n.ssid == "Loud" } } }
        val r = member.radios.first { it.band == "2g" }
        assertEquals(1, r.netsAll)
        assertEquals(-45, r.nets.single().signal)
        assertTrue(member.radios.first { it.band == "5g" }.dfs)
        assertFalse(w.survey.running)
        assertTrue(w.recent.isEmpty() || w.recent.first().mac.isNotBlank())

        val c = TrellisJson.decodeFromString(ClientDetail.serializer(), res("client.json"))
        assertEquals("aa:bb:cc:00:00:01", c.mac)
        assertTrue(c.caps!!.btm)
        assertTrue(c.nodeName.isNotBlank())
        assertTrue(c.steer.signals.isNotEmpty())

        val rich = TrellisJson.decodeFromString(WifiView.serializer(), res("wifi_rich.json"))
        assertEquals(2, rich.plan!!.moves.count { it.kind == "channel" })
        assertTrue(rich.plan!!.moves.any { it.dfs && it.to == 52 })
        assertEquals(15.4, rich.nodes.first().radios.first { it.role == "mesh" }.util!!.busy, 0.01)
    }

    @Test
    fun decodesSlotsSpeedAndDeviceHistory() {
        val hd = TrellisJson.decodeFromString(DeviceDetail.serializer(), res("device_history.json"))
        assertTrue(hd.hours.size > 200)
        assertEquals("roam", hd.events[0].kind)
        assertTrue(hd.events[0].ft)
        assertEquals("office", hd.nodes[hd.events[0].node])
        assertTrue(devEventText(hd.events[0], hd.nodes).startsWith("Roamed upstairs → office"))
        assertEquals("Dropped off office and was back after 14 s", devEventText(hd.events[5], hd.nodes))
        val sp = TrellisJson.decodeFromString(LinkResults.serializer(), res("speed.json"))
        assertEquals(3, sp.results.size)
        assertEquals(412.6, sp.results[0].downMbps, 0.01)
        val dv = TrellisJson.decodeFromString(DevicesView.serializer(), res("devices.json"))
        assertEquals(23, dv.usage.devices)
        assertEquals(7, dv.devices.first { it.name == "ring-doorbell" }.drops24h)
        // Slots as the daemon sends them.
        val r = TrellisJson.decodeFromString(Report.serializer(),
            """{"role":"member","applied_version":3,"slots":{"current":2,"next":2,"recovery":true,"trial":"2:0.9.0-r1",""" +
                """"slots":[{"n":1,"version":"0.8.1-r1","active":false,"next":false},{"n":2,"version":"0.9.0-r1","active":true,"next":true,"trial":true}]}}""")
        assertEquals(2, r.slots!!.current)
        assertTrue(r.slots!!.slots[1].trial)
        val caps = TrellisJson.decodeFromString(ClientCaps.serializer(), """{"btm":true,"ft":true}""")
        assertTrue(caps.ft)
    }

    @Test
    fun decodesAlertsHistoryAndPower() {
        val al = TrellisJson.decodeFromString(AlertsView.serializer(), res("alerts.json"))
        assertEquals(2, al.targets.size)
        assertEquals("ntfy", al.targets[0].kind)
        assertEquals("the service answered 404 Not Found", al.targets[1].status.lastError)
        assertEquals(listOf("node_down", "node_up", "upgrade_failed"), al.targets[1].events)
        assertEquals("Radar detected", al.titles["radar_detected"])
        // Saving sends no status back.
        val out = TrellisJson.encodeToString(AlertsSave.serializer(), AlertsSave(al.targets.map { it.target() }))
        assertFalse(out.contains("status"))
        assertTrue(out.contains("\"url\":\"https://ntfy.sh/x\""))

        val h = TrellisJson.decodeFromString(HistoryList.serializer(), res("history.json"))
        assertEquals(27L, h.versions.first().version)
        assertEquals("nightly channel plan", h.versions.first().source)
        assertTrue(h.versions.last().changes.isEmpty())

        val w = TrellisJson.decodeFromString(WifiView.serializer(), res("wifi_rich.json"))
        val p = w.plan!!.moves.filter { it.kind == "power" }
        assertEquals(2, p.size)
        assertEquals(17, p[0].toPower)
        assertEquals(0, p[0].fromPower)
        assertTrue(p[1].reason.contains("-76"))
        assertEquals(17.0, w.nodes[1].radios.first { it.band == "2g" }.txPower, 0.01)
    }

    @Test
    fun toolsFixture() {
        val v = TrellisJson.decodeFromString(ToolsView.serializer(), res("tools.json"))
        assertEquals(4, v.runs.size)
        val trace = v.runs[0]
        assertEquals("trace", trace.request.tool)
        assertEquals("garage", trace.nodeName)
        assertEquals(6, trace.hops.size)
        assertEquals("", trace.hops[3].addr)
        assertEquals(100.0, trace.hops[3].loss, 0.0)
        assertEquals(19, v.runs[1].ping!!.recv)
        assertEquals("NOERROR", v.runs[2].dns!!.rcode)
        assertEquals(1472, v.limits.maxSize)
        // Requests go out with every option; zero means "the default" to the daemon.
        val body = TrellisJson.encodeToString(ToolRequest.serializer(), ToolRequest(tool = "port", target = "nas.lan", port = 445))
        assertTrue(body.contains("\"port\":445") && body.contains("\"tool\":\"port\""))
    }
}
