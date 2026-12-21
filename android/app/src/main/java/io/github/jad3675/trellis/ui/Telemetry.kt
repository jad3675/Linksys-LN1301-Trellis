package io.github.jad3675.trellis.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowForward
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.filled.AccountCircle
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.CellTower
import androidx.compose.material.icons.filled.NotificationsActive
import androidx.compose.material.icons.filled.MonitorHeart
import androidx.compose.material.icons.filled.NetworkCheck
import androidx.compose.material.icons.filled.Search
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material.icons.filled.SystemUpdate
import androidx.compose.material.icons.filled.BugReport
import androidx.compose.material.icons.filled.Wifi
import androidx.compose.material3.Card
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.SegmentedButton
import androidx.compose.material3.SegmentedButtonDefaults
import androidx.compose.material3.SingleChoiceSegmentedButtonRow
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.jad3675.trellis.net.Client
import io.github.jad3675.trellis.net.ClientView
import io.github.jad3675.trellis.net.DashboardView
import io.github.jad3675.trellis.net.Event
import io.github.jad3675.trellis.net.NodeView
import java.time.Duration
import java.time.Instant
import kotlin.math.roundToInt

// ------------------------------------------------------------------ shared

fun bandSplit(clients: List<Client>): String {
    val byBand = clients.filter { !it.wired }.groupingBy { it.band.ifBlank { "?" } }.eachCount().toSortedMap()
    val wired = clients.count { it.wired && !it.idle }
    return (byBand.map { "${it.value} on ${bandName(it.key)}" } + listOfNotNull(if (wired > 0) "$wired wired" else null)).joinToString(", ")
}

private val eventLabels: Map<String, Pair<String, (StatusColors) -> Color>> = mapOf(
    "node_down" to ("Node down" to { it.bad }), "node_up" to ("Node up" to { it.ok }),
    "backhaul_degraded" to ("Backhaul degraded" to { it.warn }), "backhaul_recovered" to ("Backhaul recovered" to { it.ok }),
    "node_joined" to ("Node joined" to { it.info }), "node_removed" to ("Node removed" to { it.idle }),
    "primary_changed" to ("Primary changed" to { it.info }),
    "upgrade_started" to ("Upgrade started" to { it.info }), "node_upgraded" to ("Node upgraded" to { it.ok }),
    "upgrade_failed" to ("Upgrade failed" to { it.bad }),
    "upgrade_scheduled" to ("Upgrade scheduled" to { it.info }),
    "upgrade_unscheduled" to ("Schedule cancelled" to { it.warn }),
    "firmware_fallback" to ("Firmware fell back" to { it.bad }),
    "routing_changed" to ("Routing switched" to { it.ok }),
    "routing_rolled_back" to ("Routing switched back" to { it.bad }),
)

@Composable
fun EventRow(e: Event) {
    val (label, role) = eventLabels[e.kind] ?: (e.kind to { c: StatusColors -> c.idle })
    val color = role(LocalStatus.current)
    Column(Modifier.fillMaxWidth().padding(vertical = 6.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(ago(e.at), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            Pill(label, color)
            Text("  " + e.nodeName + if (e.peerName.isNotBlank()) " / ${e.peerName}" else "", style = MaterialTheme.typography.bodyMedium)
        }
        if (e.detail.isNotBlank()) Text(e.detail, style = MaterialTheme.typography.bodySmall)
    }
}

// ------------------------------------------------------------------ overview

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun OverviewTab(view: DashboardView, events: List<Event>?, vm: AppViewModel, wifi: io.github.jad3675.trellis.net.WifiView? = null) {
    var selected by rememberSaveable { mutableStateOf<String?>(null) }
    val online = view.nodes.count { it.online }
    val clients = view.nodes.filter { it.online }.flatMap { n -> n.report?.status?.clients.orEmpty() }
    val live = clients.filter { !it.idle }
    // The weakest link traffic actually uses; links no route uses don't count.
    val worst = linkPairs(view).let { all -> all.filterNot { it.unused }.ifEmpty { all } }.minByOrNull { it.score }
    fun name(id: String) = view.nodes.find { it.id == id }?.name ?: id.take(8)
    val day = events.orEmpty().filter { runCatching { Duration.between(Instant.parse(it.at), Instant.now()).toHours() < 24 }.getOrDefault(false) }

    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp)) {
        FlowRow(maxItemsInEachRow = 2, horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Tile("Nodes online", "$online / ${view.nodes.size}", if (online < view.nodes.size) "some are offline" else "all reporting")
            Tile("Clients", live.size.toString(), bandSplit(clients).ifBlank { "none" })
            Tile("Weakest link", worst?.quality ?: "-",
                worst?.let { "${name(it.a)} / ${name(it.b)}" + if (it.signal != 0) ", ${it.signal} dBm" else "" } ?: "no mesh links")
            Tile("Events (24 h)", day.size.toString(), day.firstOrNull()?.kind?.replace('_', ' ')?.let { "latest: $it" } ?: "quiet")
            Tile("Config", "v${view.cluster.version}", if (view.staging) "rolling out" else "applied")
        }
        wifi?.let { w -> InsightsCard(w.insights.filter { it.level == "warn" }, vm, limit = 3) }
        Section("Topology") {
            TopologyMap(view, selected) { selected = it }
            Text(
                "Numbers are clients per node. Lines are mesh links, coloured by quality, thicker for faster PHY rates while carrying traffic, faded when idle and dotted when no route uses them; " +
                    "dashed lines are wired uplinks. Tap a node.",
                style = MaterialTheme.typography.bodySmall,
            )
        }
        view.nodes.find { it.id == selected }?.let { NodeClients(it, vm) }
        Section("Recent events") {
            val list = events.orEmpty().take(8)
            if (list.isEmpty()) Text("Nothing has happened yet.", style = MaterialTheme.typography.bodySmall)
            list.forEach { EventRow(it) }
            TextButton(onClick = { vm.selectTab(Tab.Events) }) { Text("All events") }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun androidx.compose.foundation.layout.FlowRowScope.Tile(label: String, big: String, sub: String) {
    Card(Modifier.weight(1f)) {
        Column(Modifier.padding(12.dp)) {
            Text(label.uppercase(), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            Text(big, style = MaterialTheme.typography.headlineSmall)
            Text(sub, style = MaterialTheme.typography.bodySmall, maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun NodeClients(n: NodeView, vm: AppViewModel) {
    val cl = n.report?.status?.clients.orEmpty()
    Section(n.name) {
        if (cl.isEmpty()) Text("No clients on this node.", style = MaterialTheme.typography.bodySmall)
        cl.forEach { c ->
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(vertical = 3.dp)) {
                Column(Modifier.weight(1f)) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(c.hostname.ifBlank { c.mac }, style = MaterialTheme.typography.bodyMedium)
                        if (c.idle) Pill("idle", Idle)
                    }
                    Text(
                        listOf(c.ip, if (c.wired) "Wired · ${c.ifname}" else "${c.ssid} · ${bandName(c.band)}").filter { it.isNotBlank() }.joinToString(" · "),
                        style = MaterialTheme.typography.bodySmall,
                    )
                }
                if (!c.wired) {
                    SignalBar(c.signal)
                    Text(" ${c.signal}", style = MaterialTheme.typography.bodySmall)
                }
            }
        }
        OutlinedButton(onClick = { vm.showGraphs(n.id) }) { Text("Graphs") }
    }
}

// ------------------------------------------------------------------ clients

private enum class Kind { All, Wifi, Wired }
private enum class Sort(val label: String) { Node("Node"), Name("Name"), Signal("Signal"), Traffic("Traffic now"), Connected("Connected"), Airtime("Airtime per MB") }

@Composable
fun ClientsTab(data: io.github.jad3675.trellis.net.ClientList?, vm: AppViewModel, devices: io.github.jad3675.trellis.net.DevicesView? = null) {
    if (data == null) {
        Text("Loading clients…", Modifier.padding(16.dp)); return
    }
    var filter by rememberSaveable { mutableStateOf("") }
    var kind by rememberSaveable { mutableStateOf(Kind.All) }
    var sort by rememberSaveable { mutableStateOf(Sort.Node) }
    var sortMenu by rememberSaveable { mutableStateOf(false) }
    val f = filter.trim().lowercase()
    val rows = data.clients
        .filter { kind == Kind.All || (kind == Kind.Wired) == it.wired }
        .filter { c -> f.isEmpty() || listOf(c.mac, c.ip, c.hostname, c.nodeName, c.ssid, c.ifname).any { it.lowercase().contains(f) } }
        .let { l ->
            when (sort) {
                Sort.Node -> l.sortedWith(compareBy({ it.nodeName }, { it.hostname.ifBlank { it.mac } }))
                Sort.Name -> l.sortedBy { it.hostname.ifBlank { "~" + it.mac }.lowercase() }
                Sort.Signal -> l.sortedByDescending { if (it.wired) -999 else it.signal }
                Sort.Traffic -> l.sortedByDescending { it.txBps + it.rxBps }
                Sort.Connected -> l.sortedByDescending { it.connected }
                Sort.Airtime -> l.sortedByDescending { it.airCost }
            }
        }
    LazyColumn(contentPadding = PaddingValues(12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        item {
            OutlinedTextField(
                filter, { filter = it }, Modifier.fillMaxWidth(), singleLine = true,
                leadingIcon = { Icon(Icons.Filled.Search, null) }, placeholder = { Text("Name, MAC, IP, node or SSID") },
            )
        }
        item {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                listOf(Kind.All to "All", Kind.Wifi to "Wi-Fi", Kind.Wired to "Wired").forEach { (k, l) ->
                    FilterChip(selected = kind == k, onClick = { kind = k }, label = { Text(l) },
                        leadingIcon = if (kind == k) { { Icon(Icons.Filled.Check, null) } } else null)
                }
                Column {
                    TextButton(onClick = { sortMenu = true }) { Text("Sort: ${sort.label}") }
                    DropdownMenu(sortMenu, { sortMenu = false }) {
                        Sort.entries.forEach { s -> DropdownMenuItem(text = { Text(s.label) }, onClick = { sort = s; sortMenu = false }) }
                    }
                }
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("${rows.size} of ${data.clients.size} clients", style = MaterialTheme.typography.labelSmall, modifier = Modifier.weight(1f))
                TextButton(onClick = vm::deviceSpeed) { Text("Test this phone") }
            }
        }
        items(rows, key = { it.mac + it.node }) { c -> ClientCard(c) { vm.openClient(c.mac) } }
        item {
            Text(
                "Tap a client for its signal history and steering record. Airtime per MB is how long the radio spent on the client for " +
                    "each megabyte moved: slow, distant clients cost everyone else airtime. " +
                    "IPs and names are learned from each client's own ARP and DHCP traffic. Wired devices are those on a node's " +
                    "spare ports; a device on a switch shared with another node is not listed. Wired traffic is not counted per device.",
                style = MaterialTheme.typography.bodySmall,
            )
        }
        item { RecentDevices(devices, data, vm::openClient) }
        item {
            Section("Recent roams") {
                if (data.roams.isEmpty()) Text("No roams recorded yet.", style = MaterialTheme.typography.bodySmall)
                data.roams.take(30).forEach { r ->
                    val who = data.clients.find { it.mac == r.mac }?.hostname?.takeIf { it.isNotBlank() } ?: r.mac
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(ago(r.at) + "  ", style = MaterialTheme.typography.labelSmall)
                        Text("$who  ", style = MaterialTheme.typography.bodySmall)
                        Text(r.fromName.ifBlank { r.from.take(8) }, style = MaterialTheme.typography.bodySmall)
                        Icon(Icons.AutoMirrored.Filled.ArrowForward, null, Modifier.padding(horizontal = 2.dp))
                        Text(r.toName.ifBlank { r.to.take(8) }, style = MaterialTheme.typography.bodySmall)
                    }
                }
            }
        }
    }
}

@Composable
private fun ClientCard(c: ClientView, onClick: () -> Unit) {
    Card(onClick = onClick, modifier = Modifier.fillMaxWidth()) {
        Column(Modifier.padding(12.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(c.hostname.ifBlank { c.mac }, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        if (c.idle) Pill("idle ${fmtAgoMs(c.inactive)}", Idle)
                        if (c.roams > 0) Pill("${c.roams} roam${if (c.roams == 1) "" else "s"}", Info)
                        if (c.steer?.sticky == true) Pill("sticky", Warn)
                    }
                    if (c.hostname.isNotBlank()) Text(c.mac, style = MaterialTheme.typography.labelSmall, fontFamily = FontFamily.Monospace)
                }
                if (!c.wired) {
                    SignalBar(c.signal)
                    Text(" ${c.signal} dBm", style = MaterialTheme.typography.bodySmall)
                }
            }
            val conn = if (c.wired) {
                "Wired · ${c.ifname}" + listOf(fmtSpeed(c.speed), if (c.vlan > 0) "VLAN ${c.vlan}" else "").filter { it.isNotBlank() }.joinToString("") { " · $it" }
            } else "${c.ssid} · ${bandName(c.band)}"
            Text(listOf(c.ip.ifBlank { "no IP yet" }, c.nodeName, conn).joinToString("  ·  "), style = MaterialTheme.typography.bodySmall)
            if (!c.idle) Row {
                Text(
                    if (c.wired) "" else "PHY ${c.txRate.roundToInt()} / ${c.rxRate.roundToInt()} Mb/s   ↓ ${fmtBps(c.txBps)}  ↑ ${fmtBps(c.rxBps)}",
                    style = MaterialTheme.typography.bodySmall, modifier = Modifier.weight(1f),
                )
                Text(fmtDur(c.connected), style = MaterialTheme.typography.bodySmall)
            }
            if (!c.wired && c.airCost > 0) Text("Airtime ${c.airCost.roundToInt()} ms per MB", style = MaterialTheme.typography.labelSmall)
        }
    }
}

// ------------------------------------------------------------------ graphs

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GraphsTab(view: DashboardView, state: UiState, vm: AppViewModel) {
    var menu by rememberSaveable { mutableStateOf(false) }
    val node = state.graphNode.ifBlank { view.self }
    val current = view.nodes.find { it.id == node }
    val macNames = view.nodes.flatMap { it.neighbors }.filter { it.name.isNotBlank() }.associate { it.mac.lowercase() to it.name }
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Column {
                OutlinedButton(onClick = { menu = true }) { Text(current?.name ?: "Node") }
                DropdownMenu(menu, { menu = false }) {
                    view.nodes.forEach { n ->
                        DropdownMenuItem(text = { Text(n.name + if (n.online) "" else " (offline)") }, onClick = { menu = false; vm.setGraph(node = n.id) })
                    }
                }
            }
            SingleChoiceSegmentedButtonRow(Modifier.padding(start = 12.dp)) {
                listOf("1h" to "Hour", "24h" to "Day").forEachIndexed { i, (r, label) ->
                    SegmentedButton(selected = state.graphRange == r, onClick = { vm.setGraph(range = r) },
                        shape = SegmentedButtonDefaults.itemShape(i, 2)) { Text(label) }
                }
            }
        }
        Text(if (state.graphRange == "1h") "10-second samples" else "1-minute averages", style = MaterialTheme.typography.labelSmall,
            modifier = Modifier.padding(vertical = 6.dp))
        val m = state.metrics
        when {
            state.metricsKey != "$node|${state.graphRange}" -> Text("Loading…")
            state.metricsError != null -> Text(state.metricsError, color = Bad)
            m != null -> MetricsCharts(m, macNames, view.cluster.backhaul.routing == "batman_v", routingMarks(state.events))
        }
        Text("Each node keeps its history in memory; it starts over when the node restarts.", style = MaterialTheme.typography.bodySmall)
    }
}

// ------------------------------------------------------------------ events

@Composable
fun EventsTab(events: List<Event>?) {
    LazyColumn(contentPadding = PaddingValues(12.dp)) {
        item {
            Text(
                "Kept on the primary (last 200). With SNMP traps set up, each one is also sent as a notification.",
                style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(bottom = 8.dp),
            )
        }
        if (events == null) item { Text("Loading…") }
        else if (events.isEmpty()) item { Text("Nothing has happened yet.") }
        else items(events) { EventRow(it); HorizontalDivider() }
    }
}

// ------------------------------------------------------------------ more

@Composable
fun MoreTab(vm: AppViewModel) {
    val entries = listOf(
        Triple(Tab.Radios, Icons.Filled.CellTower, "Airtime, channel and power plan, client steering"),
        Triple(Tab.Alerts, Icons.Filled.NotificationsActive, "Push to your phone, Discord or Slack"),
        Triple(Tab.Events, Icons.AutoMirrored.Filled.List, "Node, backhaul and upgrade history"),
        Triple(Tab.Wifi, Icons.Filled.Wifi, "Networks every node broadcasts"),
        Triple(Tab.Settings, Icons.Filled.Settings, "Network, radios, mesh backhaul, SSH"),
        Triple(Tab.Snmp, Icons.Filled.MonitorHeart, "Polling, traps, MIB"),
        Triple(Tab.Firmware, Icons.Filled.SystemUpdate, "Upgrade every node from the primary"),
        Triple(Tab.Tools, Icons.Filled.NetworkCheck, "Ping, trace, DNS, port check, find a device"),
        Triple(Tab.Diagnostics, Icons.Filled.BugReport, "Download logs for offline troubleshooting"),
        Triple(Tab.Account, Icons.Filled.AccountCircle, "Admin password, theme, this phone"),
    )
    LazyColumn(contentPadding = PaddingValues(vertical = 8.dp)) {
        items(entries) { (tab, icon, sub) ->
            ListItem(
                headlineContent = { Text(tab.label) },
                supportingContent = { Text(sub) },
                leadingContent = { Icon(icon, null) },
                modifier = Modifier.clickable { vm.selectTab(tab) },
            )
        }
    }
}

