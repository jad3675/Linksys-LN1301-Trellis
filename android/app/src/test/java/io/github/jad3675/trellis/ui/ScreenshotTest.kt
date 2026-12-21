package io.github.jad3675.trellis.ui

import android.app.Application
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Surface
import androidx.compose.runtime.remember
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onRoot
import androidx.test.core.app.ApplicationProvider
import com.github.takahirom.roborazzi.captureRoboImage
import androidx.compose.ui.test.onNodeWithText
import org.junit.Assert.assertEquals
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.rememberScrollState
import io.github.jad3675.trellis.net.HistoryList
import io.github.jad3675.trellis.net.AlertsView
import com.github.takahirom.roborazzi.captureScreenRoboImage
import io.github.jad3675.trellis.net.WifiView
import io.github.jad3675.trellis.net.ClientDetail
import io.github.jad3675.trellis.net.ClientList
import io.github.jad3675.trellis.net.DashboardView
import io.github.jad3675.trellis.net.EventList
import io.github.jad3675.trellis.net.Metrics
import io.github.jad3675.trellis.net.UpgradeStatus
import io.github.jad3675.trellis.net.FoundNode
import io.github.jad3675.trellis.net.Info
import io.github.jad3675.trellis.net.LocalStatus
import io.github.jad3675.trellis.net.Pending
import io.github.jad3675.trellis.net.TrellisJson
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/**
 * Renders the real screens with data captured from a daemon. Images land in
 * app/build/outputs/roborazzi when run with `recordRoborazziDebug`.
 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = "w411dp-h891dp-xxhdpi")
class ScreenshotTest {
    @get:Rule val rule = createComposeRule()

    private fun res(name: String) = javaClass.classLoader!!.getResource(name)!!.readText()

    private fun dashboard(): DashboardView {
        val v = TrellisJson.decodeFromString(DashboardView.serializer(), res("view.json"))
        // Add a pending node so the approval card is visible too.
        return v.copy(pending = listOf(Pending(id = "4a6e86f51b830b024207446ddbe24cab", name = "trellis-4a6e86f5", addr = "10.9.0.2:42530")))
    }

    private fun primary(tab: Tab, file: String, view: DashboardView = dashboard(), state: UiState = UiState(tab = tab), dark: Boolean = false) {
        val vm = AppViewModel(ApplicationProvider.getApplicationContext<Application>())
        rule.setContent {
            TrellisTheme(dark) {
                PrimaryScreen(view, state, vm, remember { SnackbarHostState() })
            }
        }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/$file.png")
    }

    // 0.3.0 fixtures, generated from the daemon's Go types.
    private fun view2() = TrellisJson.decodeFromString(DashboardView.serializer(), res("view2.json"))
    private fun eventList() = TrellisJson.decodeFromString(EventList.serializer(), res("events.json")).events

    @Test fun nodes() = primary(Tab.Nodes, "1-nodes", view2())
    @Test fun wifi() = primary(Tab.Wifi, "2-wifi")
    @Test fun settings() = primary(Tab.Settings, "3-settings")
    @Test fun overview() = primary(Tab.Overview, "7-overview", view2(), UiState(tab = Tab.Overview, events = eventList()))
    @Test fun clients() = primary(Tab.Clients, "8-clients", view2(),
        UiState(tab = Tab.Clients, clients = TrellisJson.decodeFromString(ClientList.serializer(), res("clients.json"))))
    @Test fun graphs() {
        val v = view2()
        primary(Tab.Graphs, "9-graphs", v, UiState(tab = Tab.Graphs, graphNode = v.self, metricsKey = "${v.self}|1h",
            metrics = TrellisJson.decodeFromString(Metrics.serializer(), res("metrics.json"))))
    }
    @Test fun events() = primary(Tab.Events, "10-events", view2(), UiState(tab = Tab.Events, events = eventList()))
    @Test fun more() = primary(Tab.More, "11-more", view2())
    @Test fun snmp() = primary(Tab.Snmp, "12-snmp", view2())
    @Test fun firmware() = primary(Tab.Firmware, "13-firmware", view2(),
        UiState(tab = Tab.Firmware, firmware = TrellisJson.decodeFromString(UpgradeStatus.serializer(), res("firmware.json"))))

    // Dark theme: the screens with the most status colour, charts and canvas drawing.
    @Test fun overviewDark() = primary(Tab.Overview, "d7-overview", view2(), UiState(tab = Tab.Overview, events = eventList()), dark = true)
    @Test fun nodesDark() = primary(Tab.Nodes, "d1-nodes", view2(), dark = true)
    @Test fun clientsDark() = primary(Tab.Clients, "d8-clients", view2(),
        UiState(tab = Tab.Clients, clients = TrellisJson.decodeFromString(ClientList.serializer(), res("clients.json"))), dark = true)
    @Test fun graphsDark() {
        val v = view2()
        primary(Tab.Graphs, "d9-graphs", v, UiState(tab = Tab.Graphs, graphNode = v.self, metricsKey = "${v.self}|1h",
            metrics = TrellisJson.decodeFromString(Metrics.serializer(), res("metrics.json"))), dark = true)
    }
    @Test fun firmwareDark() = primary(Tab.Firmware, "d13-firmware", view2(),
        UiState(tab = Tab.Firmware, firmware = TrellisJson.decodeFromString(UpgradeStatus.serializer(), res("firmware.json"))), dark = true)
    @Test fun eventsDark() = primary(Tab.Events, "d10-events", view2(), UiState(tab = Tab.Events, events = eventList()), dark = true)
    // Idle mesh links on the map: faded, labelled idle, with the held rate.
    private fun idleView(): DashboardView {
        val v = view2()
        return v.copy(nodes = v.nodes.mapIndexed { i, n ->
            n.copy(neighbors = n.neighbors.map { nb -> if (i == 0) nb else nb.copy(idle = true, rateAge = 5400, txRate = if (nb.txRate > 0) nb.txRate else 0.0) })
        })
    }
    @Test fun overviewIdle() = primary(Tab.Overview, "16-overview-idle", idleView(), UiState(tab = Tab.Overview, events = eventList()))
    @Test fun firmwareScheduled() {
        val f = TrellisJson.decodeFromString(UpgradeStatus.serializer(), res("firmware.json"))
        val now = java.time.Instant.now()
        primary(Tab.Firmware, "17-firmware-scheduled", view2(), UiState(tab = Tab.Firmware, firmware = f.copy(
            running = false, nodes = emptyList(), scheduledAt = now.plusSeconds(6 * 3600 + 720).toString(), scheduledSelf = true,
            now = now.toString(), clockSynced = false,
        )))
    }
    // Radio management (0.7.0): a rich mock shaped like a seven-node house.
    private fun wifiRich() = TrellisJson.decodeFromString(WifiView.serializer(), res("wifi_rich.json"))
    @Test fun radios() = primary(Tab.Radios, "18-radios", view2(), UiState(tab = Tab.Radios, wifi = wifiRich()))
    @Test fun radiosDark() = primary(Tab.Radios, "d18-radios", view2(), UiState(tab = Tab.Radios, wifi = wifiRich()), dark = true)
    @Test fun overviewInsights() = primary(Tab.Overview, "19-overview-insights", view2(), UiState(tab = Tab.Overview, events = eventList(), wifi = wifiRich()))
    @Test fun clientsSticky() = primary(Tab.Clients, "20-clients-sticky", view2(),
        UiState(tab = Tab.Clients, clients = TrellisJson.decodeFromString(ClientList.serializer(), res("clients_rich.json"))))
    @Test fun clientSheet() {
        val d = TrellisJson.decodeFromString(ClientDetail.serializer(), res("client_rich.json"))
        val vm = AppViewModel(ApplicationProvider.getApplicationContext<Application>())
        rule.setContent {
            TrellisTheme(false) {
                PrimaryScreen(view2(), UiState(tab = Tab.Clients, clientMac = d.mac, clientDetail = d,
                    clients = TrellisJson.decodeFromString(ClientList.serializer(), res("clients_rich.json"))), vm, remember { SnackbarHostState() })
            }
        }
        rule.waitForIdle()
        captureScreenRoboImage("build/outputs/roborazzi/21-client-sheet.png")
    }

    // Alerts and configuration history (0.8.0).
    @Test fun alerts() = primary(Tab.Alerts, "22-alerts", view2(),
        UiState(tab = Tab.Alerts, alerts = TrellisJson.decodeFromString(AlertsView.serializer(), res("alerts.json"))))
    @Test fun history() {
        val h = TrellisJson.decodeFromString(HistoryList.serializer(), res("history.json")).versions
        val vm = AppViewModel(ApplicationProvider.getApplicationContext<Application>())
        rule.setContent {
            TrellisTheme(false) {
                androidx.compose.material3.Surface {
                    androidx.compose.foundation.layout.Column(Modifier.verticalScroll(rememberScrollState()).padding(12.dp)) { HistoryCard(h, vm) }
                }
            }
        }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/23-history.png")
    }
    @Test fun restoreDialog() {
        val vm = AppViewModel(ApplicationProvider.getApplicationContext<Application>())
        rule.setContent {
            TrellisTheme(false) {
                RestoreDialog(PendingRestore("Restore v25", listOf("backhaul › channel: 157 → 149", "wifi › steer: on → observe", "nodes[Office] › tx power 2.4 GHz: 17 → (none)"), version = 25), vm)
            }
        }
        rule.waitForIdle()
        captureScreenRoboImage("build/outputs/roborazzi/24-restore.png")
    }

    // Firmware slots, mesh speed, device history (0.9.0).
    private fun viewSlots(): DashboardView {
        val v = view2()
        fun slots(trial: Boolean, failed: Boolean) = io.github.jad3675.trellis.net.SlotInfo(
            current = if (trial) 2 else 1, next = if (trial) 2 else 1, recovery = true,
            trial = if (trial) "2:0.9.0-r1" else "", failed = if (failed) "2:0.9.0-r1" else "",
            slots = listOf(
                io.github.jad3675.trellis.net.Slot(1, if (trial || failed) "0.8.1-r1" else "0.9.0-r1", active = !trial, next = !trial),
                io.github.jad3675.trellis.net.Slot(2, if (trial || failed) "0.9.0-r1" else "0.8.1-r1", active = trial, next = trial, trial = trial, failed = failed),
            ),
        )
        return v.copy(nodes = v.nodes.mapIndexed { i, n ->
            n.copy(report = n.report?.copy(slots = slots(trial = i == 1, failed = i == 2)))
        })
    }
    @Test fun slots() = primary(Tab.Nodes, "25-slots", viewSlots())
    @Test fun meshSpeed() {
        val r = TrellisJson.decodeFromString(io.github.jad3675.trellis.net.LinkResults.serializer(), res("speed.json")).results
        rule.setContent {
            TrellisTheme(false) {
                androidx.compose.material3.Surface {
                    androidx.compose.foundation.layout.Column(Modifier.verticalScroll(rememberScrollState()).padding(12.dp)) {
                        MeshSpeedCard(view2(), r, 0) {}
                    }
                }
            }
        }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/26-mesh-speed.png")
    }
    @Test fun routing() {
        val rv = TrellisJson.decodeFromString(io.github.jad3675.trellis.net.RoutingView.serializer(), res("routing.json"))
        val vm = AppViewModel(ApplicationProvider.getApplicationContext<Application>())
        rule.setContent {
            TrellisTheme(false) {
                androidx.compose.material3.Surface {
                    androidx.compose.foundation.layout.Column(Modifier.verticalScroll(rememberScrollState()).padding(12.dp)) {
                        RoutingCard(rv, vm)
                    }
                }
            }
        }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/29-routing.png")
    }
    // Mesh link charts across a switch to BATMAN_V: TQ before, estimated
    // throughput after, the switch marked, the current algorithm first.
    @Test fun meshChartsAcrossSwitch() {
        val sw = 150
        val links = listOf(Triple("02:00:00:00:0a:01", 236.0, 610.0), Triple("02:00:00:00:0a:02", 221.0, 520.0), Triple("02:00:00:00:0a:03", 198.0, 365.0))
        val series = mutableMapOf<String, List<Double?>>()
        links.forEachIndexed { k, (mac, tq, tp) ->
            series["link.$mac.tq"] = List(360) { i -> if (i < sw) tq + 8 * kotlin.math.sin(i / 9.0 + k) else null }
            series["link.$mac.tput"] = List(360) { i -> if (i < sw) null else tp + 40 * kotlin.math.sin(i / 13.0 + k) }
        }
        val start = 1_797_854_880L
        val m = io.github.jad3675.trellis.net.Metrics(step = 10, start = start, series = series)
        val names = mapOf("02:00:00:00:0a:01" to "dining", "02:00:00:00:0a:02" to "living", "02:00:00:00:0a:03" to "office")
        val marks = routingMarks(listOf(io.github.jad3675.trellis.net.Event(at = java.time.Instant.ofEpochSecond(start + sw * 10L).toString(),
            kind = "routing_changed", detail = "All 7 nodes run BATMAN_V.")))
        assertEquals(listOf("to BATMAN_V"), marks.map { it.short })
        rule.setContent {
            TrellisTheme(false) {
                androidx.compose.material3.Surface {
                    androidx.compose.foundation.layout.Column(Modifier.verticalScroll(rememberScrollState()).padding(12.dp)) {
                        MetricsCharts(m, names, routingV = true, marks = marks)
                    }
                }
            }
        }
        rule.onNodeWithText("Mesh link quality: estimated throughput (BATMAN_V)").assertExists()
        rule.onNodeWithText("Mesh link quality: TQ (BATMAN_IV)").assertExists()
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/31-mesh-charts.png")
    }
    // A window entirely under BATMAN_V has no TQ chart at all.
    @Test fun noEmptyTqChart() {
        val m = io.github.jad3675.trellis.net.Metrics(step = 10, start = 1_797_854_880L,
            series = mapOf("link.02:00:00:00:0a:01.tput" to List(60) { 500.0 }, "link.02:00:00:00:0a:01.signal" to List(60) { -60.0 }))
        rule.setContent { TrellisTheme(false) { androidx.compose.material3.Surface { androidx.compose.foundation.layout.Column { MetricsCharts(m, emptyMap(), routingV = true) } } } }
        rule.onNodeWithText("Mesh link quality: estimated throughput (BATMAN_V)").assertExists()
        rule.onNodeWithText("Mesh link quality: TQ (BATMAN_IV)").assertDoesNotExist()
    }
    @Test fun deviceHistory() {
        val d = TrellisJson.decodeFromString(ClientDetail.serializer(), res("client_rich.json"))
        val hd = TrellisJson.decodeFromString(io.github.jad3675.trellis.net.DeviceDetail.serializer(), res("device_history.json"))
        rule.setContent {
            TrellisTheme(false) {
                androidx.compose.material3.Surface {
                    androidx.compose.foundation.layout.Column(Modifier.verticalScroll(rememberScrollState()).padding(12.dp)) {
                        DeviceHistSection(hd.copy(mac = d.mac))
                    }
                }
            }
        }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/27-device-history.png")
    }
    @Test fun recentlySeen() {
        val dv = TrellisJson.decodeFromString(io.github.jad3675.trellis.net.DevicesView.serializer(), res("devices.json"))
        val live = TrellisJson.decodeFromString(ClientList.serializer(), res("clients_rich.json"))
        rule.setContent {
            TrellisTheme(false) {
                androidx.compose.material3.Surface {
                    androidx.compose.foundation.layout.Column(Modifier.padding(12.dp)) { RecentDevices(dv, live) {} }
                }
            }
        }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/28-recently-seen.png")
    }

    private fun toolsView() = TrellisJson.decodeFromString(io.github.jad3675.trellis.net.ToolsView.serializer(), res("tools.json"))
    @Test fun toolsTrace() {
        val tv = toolsView()
        primary(Tab.Tools, "30-tools-trace", view2(), UiState(tab = Tab.Tools, tools = tv, toolJob = tv.runs[0]))
    }
    @Test fun toolsPingDark() {
        val tv = toolsView()
        primary(Tab.Tools, "d30-tools-ping", view2(), UiState(tab = Tab.Tools, tools = tv, toolJob = tv.runs[1]), dark = true)
    }

    @Test fun diagnostics() = primary(Tab.Diagnostics, "15-diagnostics", view2(), UiState(tab = Tab.Diagnostics, diag = DIAG_ALL))
    @Test fun diagnosticsDark() = primary(Tab.Diagnostics, "d15-diagnostics", view2(), UiState(tab = Tab.Diagnostics), dark = true)
    @Test fun accountDark() = primary(Tab.Account, "d14-account", view2(), UiState(tab = Tab.Account, theme = ThemeMode.Dark), dark = true)

    @Test
    fun member() {
        val local = TrellisJson.decodeFromString(LocalStatus.serializer(), res("local2.json"))
        val m = TrellisJson.decodeFromString(Metrics.serializer(), res("metrics.json"))
        rule.setContent { TrellisTheme { Surface { MemberScreen(local, false, {}, {}, {}, {}, {}, metrics = m) } } }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/4-member.png")
    }

    @Test
    fun trust() {
        rule.setContent {
            TrellisTheme {
                Surface { ConnectScreen("192.168.88.20", false, {}) }
                TrustDialog("f803b6da0499eb2aeb11f6e89a0cf376", "https://192.168.88.20/", {}, {})
            }
        }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/5-trust.png")
    }

    @Test
    fun discovery() {
        val found = listOf(
            FoundNode("f803b6da0499eb2aeb11f6e89a0cf376", "office", "primary", "Home", true, "192.168.88.20", 0),
            FoundNode("4a6e86f51b830b024207446ddbe24cab", "kitchen", "member", "Home", false, "192.168.88.31", 0),
            FoundNode("0d1ed3d20000000000000000000000aa", "trellis-0d1ed3d2", "seeking", "", false, "192.168.88.44", 0),
        )
        rule.setContent { TrellisTheme { Surface { ConnectScreen("", false, {}, found) } } }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/0-discovery.png")
    }

    @Test
    fun setup() {
        rule.setContent { TrellisTheme { Surface { SetupScreen(Info(name = "trellis-0d1ed3d2", role = "seeking"), false, {}, {}) } } }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/6-setup.png")
    }
}
