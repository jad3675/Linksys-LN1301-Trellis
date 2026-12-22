package io.github.jad3675.trellis.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.activity.compose.BackHandler
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.Dashboard
import androidx.compose.material.icons.filled.Devices
import androidx.compose.material.icons.filled.Hub
import androidx.compose.material.icons.filled.Menu
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material.icons.filled.ShowChart
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import io.github.jad3675.trellis.net.BackhaulSettings
import io.github.jad3675.trellis.net.DashboardView
import io.github.jad3675.trellis.net.NodeUpdate
import io.github.jad3675.trellis.net.NodeView
import io.github.jad3675.trellis.net.Slot
import io.github.jad3675.trellis.net.SlotInfo
import io.github.jad3675.trellis.net.RadioDefaults
import io.github.jad3675.trellis.net.SettingsRequest
import io.github.jad3675.trellis.net.Ssid

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PrimaryScreen(view: DashboardView, state: UiState, vm: AppViewModel, snackbar: SnackbarHostState) {
    var menu by remember { mutableStateOf(false) }
    // The poller refreshes dashboard tabs only; forms are never overwritten.
    DisposableEffect(Unit) {
        vm.startPolling()
        onDispose { vm.stopPolling() }
    }
    BackHandler(enabled = state.tab.inMore) { vm.selectTab(Tab.More) }
    var themeDialog by remember { mutableStateOf(false) }
    if (themeDialog) ThemeDialog(state.theme, vm::setTheme) { themeDialog = false }
    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(if (state.tab.inMore) state.tab.label else view.cluster.name, maxLines = 1) },
                navigationIcon = {
                    if (state.tab.inMore) IconButton(onClick = { vm.selectTab(Tab.More) }) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") }
                },
                actions = {
                    if (view.adoptLeft > 0) {
                        TextButton(onClick = { vm.adopt(0) }) {
                            Text("Adding · %d:%02d  Stop".format(view.adoptLeft / 60, view.adoptLeft % 60))
                        }
                    } else {
                        TextButton(onClick = { vm.adopt(300) }) { Text("Add node") }
                    }
                    IconButton(onClick = { menu = true }) { Icon(Icons.Filled.MoreVert, "Menu") }
                    DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                        DropdownMenuItem(text = { Text("Refresh") }, onClick = { menu = false; vm.refresh() })
                        DropdownMenuItem(text = { Text("Theme") }, onClick = { menu = false; themeDialog = true })
                        DropdownMenuItem(text = { Text("Sign out") }, onClick = { menu = false; vm.logout() })
                        DropdownMenuItem(text = { Text("Use a different node") }, onClick = { menu = false; vm.disconnect() })
                    }
                },
            )
        },
        bottomBar = {
            NavigationBar {
                listOf(
                    Tab.Overview to Icons.Filled.Dashboard,
                    Tab.Clients to Icons.Filled.Devices,
                    Tab.Nodes to Icons.Filled.Hub,
                    Tab.Graphs to Icons.Filled.ShowChart,
                    Tab.More to Icons.Filled.Menu,
                ).forEach { (t, icon) ->
                    val selected = state.tab == t || (t == Tab.More && state.tab.inMore)
                    NavigationBarItem(selected = selected, onClick = { vm.selectTab(t) }, icon = { Icon(icon, t.label) }, label = { Text(t.label) })
                }
            }
        },
        snackbarHost = { SnackbarHost(snackbar) },
    ) { pad ->
        Column(Modifier.padding(pad).fillMaxSize()) {
            if (state.busy) LinearProgressIndicator(Modifier.fillMaxWidth())
            when (state.tab) {
                Tab.Overview -> OverviewTab(view, state.events, vm, state.wifi)
                Tab.Clients -> ClientsTab(state.clients, vm, state.devices)
                Tab.Radios -> RadiosTab(state.wifi, vm, state.routing)
                Tab.Alerts -> AlertsTab(state.alerts, vm)
                Tab.Nodes -> NodesTab(view, vm, state.diag, state.speed, state.speedLeft)
                Tab.Graphs -> GraphsTab(view, state, vm)
                Tab.More -> MoreTab(vm)
                Tab.Events -> EventsTab(state.events)
                Tab.Wifi -> WifiTab(view, vm)
                Tab.Settings -> SettingsTab(view, vm, state.history)
                Tab.Snmp -> SnmpTab(view, state.trapTest, vm)
                Tab.Firmware -> FirmwareTab(view, state, vm)
                Tab.Tools -> ToolsTab(view, state.tools, state.toolJob, vm)
                Tab.Diagnostics -> DiagnosticsTab(view, state.diag, vm::saveDiag)
                Tab.Account -> AccountTab(vm, state.theme)
            }
        }
        state.pendingRestore?.let { p -> RestoreDialog(p, vm) }
        state.deviceSpeed?.let { d -> DeviceSpeedDialog(d, vm::closeDeviceSpeed) }
        state.clientMac?.let { mac ->
            ClientSheet(mac, state.clientDetail, state.deviceHist, state.clientGone, { id -> view.nodes.find { it.id == id }?.name ?: id.take(8) }, vm::closeClient)
        }
    }
}

// ------------------------------------------------------------------ nodes

@Composable
private fun NodesTab(
    view: DashboardView, vm: AppViewModel, diagBusy: String?,
    speed: List<io.github.jad3675.trellis.net.LinkResult>? = null, speedLeft: Int = 0,
) {
    var editing by remember { mutableStateOf<NodeView?>(null) }
    var confirm by remember { mutableStateOf<Pair<String, () -> Unit>?>(null) }
    LazyColumn(contentPadding = PaddingValues(12.dp)) {
        if (view.staging) item {
            Text(
                "Backhaul change in progress: members switch first, then the primary.",
                color = Warn, modifier = Modifier.padding(8.dp),
            )
        }
        items(view.pending, key = { "p" + it.id }) { p ->
            Section {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(p.name, style = MaterialTheme.typography.titleMedium)
                    Pill("wants to join", Warn)
                }
                Text("Node ${groupId(p.id.take(8))} from ${p.addr}, ${ago(p.at)}", style = MaterialTheme.typography.bodySmall)
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Button(onClick = { vm.approve(p.id) }) { Text("Approve") }
                    OutlinedButton(onClick = { vm.dismiss(p.id) }) { Text("Dismiss") }
                }
            }
        }
        item {
            Text(
                "Nodes (${view.nodes.size}) · config v${view.cluster.version}",
                style = MaterialTheme.typography.titleSmall,
                modifier = Modifier.padding(8.dp),
            )
        }
        items(view.nodes, key = { it.id }) { n ->
            NodeCard(
                n, view.cluster.version,
                onEdit = { editing = n },
                onGraphs = { vm.showGraphs(n.id) },
                onReboot = { confirm = "Reboot ${n.name}?" to { vm.reboot(n.id) } },
                onSlot = { s ->
                    val known = s.version.isNotBlank()
                    val what = if (known) "Trellis ${s.version}" else
                        "firmware Trellis does not recognise (possibly the original Linksys firmware, which takes the node out of the mesh)"
                    confirm = ("Reboot ${n.name} into slot ${s.n} ($what)? It is offline for about two minutes." +
                        if (known) " If that firmware cannot rejoin, the node comes back to this slot by itself." else "") to
                        { vm.switchSlot(n.id, s.n, !known) }
                },
                onRemove = { confirm = "Remove ${n.name}? It resets itself and waits to be adopted again." to { vm.forget(n.id) } },
                logs = { DiagButton(n.id, n.name, "Logs", diagBusy, vm::saveDiag) },
            )
        }
        item { MeshSpeedCard(view, speed, speedLeft, vm::testLinks) }
    }
    editing?.let { n -> EditNodeDialog(n, onSave = { vm.updateNode(n.id, it) }) { editing = null } }
    confirm?.let { (text, action) -> Confirm("Are you sure?", text, "Yes", action) { confirm = null } }
}

@Composable
@OptIn(ExperimentalLayoutApi::class)
private fun NodeCard(
    n: NodeView, version: Long, onEdit: () -> Unit, onGraphs: () -> Unit, onReboot: () -> Unit, onRemove: () -> Unit,
    onSlot: (Slot) -> Unit = {},
    logs: @Composable () -> Unit = {},
) {
    val r = n.report
    val st = r?.status
    Section {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(n.name, style = MaterialTheme.typography.titleMedium)
            if (n.primary) Pill("primary", MaterialTheme.colorScheme.primary)
            if (n.online) Pill("online", Ok) else Pill("offline", Bad)
            if (r != null && n.online && r.appliedVersion in 1 until version) Pill("v${r.appliedVersion}", Warn)
            if (r != null && r.failedVersion > 0) Pill("v${r.failedVersion} failed", Bad)
            if (r?.verifying == true) Pill("verifying", Warn)
        }
        KeyValue("Address", st?.ipv4?.joinToString(", ").orEmpty())
        KeyValue("Uplink", if (st?.wired?.isNotEmpty() == true) "wired (${st.wired.joinToString(", ")})" else "mesh only")
        KeyValue("Uptime", uptime(st?.uptime ?: 0))
        KeyValue("CPU", if (st != null) "${st.cpuPct.toInt()}% · load " + st.load.joinToString(" ") { "%.2f".format(it) } else "")
        KeyValue("Memory", if (st != null && st.memTotal > 0) "${(st.memTotal - st.memAvail) * 100 / st.memTotal}% of ${fmtBytes(st.memTotal)}" else "")
        val cl = st?.clients.orEmpty()
        KeyValue("Clients", "${cl.count { !it.idle }}" + bandSplit(cl).let { if (it.isNotBlank()) " · $it" else "" })
        KeyValue("Backhaul", r?.backhaulRadio?.let { it + if (r.sharedRadio) " (shared)" else "" }.orEmpty())
        KeyValue("Radios", st?.ifaces?.filter { it.channel > 0 }?.joinToString("  ") { "${it.ifname} ch${it.channel}/${it.width}" }.orEmpty())
        if (n.neighbors.isEmpty()) {
            KeyValue("Mesh links", "none")
        } else {
            n.neighbors.forEach { nb ->
                val score = linkScore(nb.tq, nb.throughput)
                val qual = linkQual(nb.tq, nb.throughput)
                Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(vertical = 2.dp)) {
                    Box(
                        Modifier.width((4 + score * 60).dp).height(8.dp)
                            .background(linkColor(nb.tq, nb.throughput, LocalStatus.current), RoundedCornerShape(3.dp)),
                    )
                    Text(
                        "  ${nb.name.ifBlank { nb.mac }}" + (if (qual.isNotBlank()) " · $qual" else "") + (if (nb.signal != 0) " · ${nb.signal} dBm" else "") +
                            (if (nb.unused) " · no route" else "") +
                            linkRateText(nb.txRate, nb.idle, nb.rateAge).let { if (it.isNotBlank()) " · $it" else "" },
                        style = MaterialTheme.typography.bodySmall,
                    )
                }
            }
        }
        KeyValue("Last report", if (n.self) "this node" else ago(n.lastSeen))
        KeyValue("Firmware", r?.firmware?.ifBlank { "unknown" } ?: "unknown")
        KeyValue("Release", st?.release.orEmpty())
        r?.slots?.let { si -> SlotsBlock(si, n.online, onSlot) }
        KeyValue("Node ID", groupId(n.id), mono = true)
        if (r?.applyError?.isNotBlank() == true) Text(r.applyError, color = Bad, style = MaterialTheme.typography.bodySmall)
        r?.warnings?.forEach { Text(it, color = Warn, style = MaterialTheme.typography.bodySmall) }
        // Five buttons do not fit one row on a phone; wrap them.
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedButton(onClick = onEdit) { Text("Edit") }
            OutlinedButton(onClick = onGraphs) { Text("Graphs") }
            logs()
            OutlinedButton(onClick = onReboot) { Text("Reboot") }
            if (!n.self) OutlinedButton(onClick = onRemove) { Text("Remove", color = Bad) }
        }
    }
}

/** Dual-boot firmware slots: what each holds, which runs, and a way to boot the other. */
@Composable
@OptIn(ExperimentalLayoutApi::class)
private fun SlotsBlock(si: SlotInfo, online: Boolean, onSlot: (Slot) -> Unit) {
    Text("Firmware slots", style = MaterialTheme.typography.labelMedium, modifier = Modifier.padding(top = 6.dp))
    si.slots.forEach { s ->
        FlowRow(verticalArrangement = Arrangement.Center, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("Slot ${s.n}: ${s.version.ifBlank { "unknown" }}", style = MaterialTheme.typography.bodySmall,
                modifier = Modifier.align(Alignment.CenterVertically))
            if (s.active) Pill("running", Ok)
            if (s.next && !s.active) Pill("boots next", Warn)
            if (s.trial) Pill(if (s.active) "on trial" else "trial", Warn)
            if (s.failed) Pill("did not come up", Bad)
            if (!s.active && online) TextButton(onClick = { onSlot(s) }) { Text("Boot slot ${s.n}") }
        }
    }
    if (si.slots.any { it.active && it.trial }) {
        Text(
            "New firmware on probation: it stays once the node rejoins, otherwise the node goes back to the other slot.",
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
    if (!si.recovery) {
        Text("Automatic recovery is off in the bootloader: a firmware that cannot boot will not fall back by itself.",
            style = MaterialTheme.typography.bodySmall, color = Warn)
    }
}

@Composable
private fun EditNodeDialog(n: NodeView, onSave: (NodeUpdate) -> Unit, onDismiss: () -> Unit) {
    var name by remember { mutableStateOf(n.name) }
    var c2 by remember { mutableStateOf(n.channel2g) }
    var c5 by remember { mutableStateOf(n.channel5g) }
    var bh by remember { mutableStateOf(n.backhaulRadio) }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Edit ${n.name}") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Field("Name (also the hostname)", name, { name = it })
                Field("2.4 GHz channel", c2, { c2 = it }, supporting = "Number or auto; blank = network default")
                Field("5 GHz channel", c5, { c5 = it }, supporting = "Give neighbouring nodes different channels")
                Field("Backhaul radio override", bh, { bh = it }, supporting = "Leave blank unless auto picked the wrong radio")
            }
        },
        confirmButton = {
            TextButton(onClick = {
                onDismiss()
                onSave(NodeUpdate(name.trim(), c2.trim(), c5.trim(), bh.trim()))
            }) { Text("Save") }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

// ------------------------------------------------------------------ wifi

private val allSecurities = listOf(
    "wpa2-wpa3" to "WPA2/WPA3", "wpa3" to "WPA3 only", "wpa2" to "WPA2 only", "open" to "Open (no password)",
)

@Composable
private fun WifiTab(view: DashboardView, vm: AppViewModel) {
    // Edited locally; nothing is sent until Save. Re-keyed on the document
    // version so a save (or someone else's edit) reloads the list.
    val list = remember(view.cluster.version) { mutableStateListOf(*view.cluster.ssids.toTypedArray()) }
    LazyColumn(contentPadding = PaddingValues(12.dp)) {
        item {
            Text(
                "Every node broadcasts these. Tagged VLANs are carried over the mesh and on every Ethernet port.",
                style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(8.dp),
            )
        }
        itemsIndexed(list, key = { i, s -> s.id.ifBlank { "new$i" } }) { i, s ->
            SsidEditor(s, onChange = { list[i] = it }, onDelete = { list.removeAt(i) }, roaming = view.cluster.roaming)
        }
        item {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.padding(8.dp)) {
                OutlinedButton(onClick = { list.add(Ssid()) }, enabled = list.size < 4) { Text("Add network") }
                Button(onClick = { vm.saveSsids(list.toList()) }) { Text("Save") }
            }
        }
    }
}

@Composable
private fun SsidEditor(s: Ssid, onChange: (Ssid) -> Unit, onDelete: () -> Unit, roaming: Boolean = true) {
    var confirmDelete by remember { mutableStateOf(false) }
    Section {
        Field("Name", s.name, { onChange(s.copy(name = it)) })
        Picker("Security", s.security, allSecurities, { onChange(s.copy(security = it, key = if (it == "open") "" else s.key)) })
        if (s.security != "open") Field("Password", s.key, { onChange(s.copy(key = it)) }, secret = true)
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            listOf("2g" to "2.4 GHz", "5g" to "5 GHz").forEach { (b, label) ->
                FilterChip(
                    selected = b in s.bands,
                    onClick = { onChange(s.copy(bands = if (b in s.bands) s.bands - b else s.bands + b)) },
                    label = { Text(label) },
                    leadingIcon = if (b in s.bands) {
                        { Icon(Icons.Filled.Check, null) }
                    } else null,
                )
            }
        }
        Field(
            "VLAN (0 = untagged LAN)", if (s.vlan == 0) "0" else s.vlan.toString(),
            { onChange(s.copy(vlan = it.filter(Char::isDigit).take(4).toIntOrNull() ?: 0)) }, number = true,
        )
        Toggle("Hidden", s.hidden) { onChange(s.copy(hidden = it)) }
        Toggle("Isolate clients", s.isolate) { onChange(s.copy(isolate = it)) }
        Toggle("Disabled", s.disabled) { onChange(s.copy(disabled = it)) }
        // 802.11r needs a password and the network-wide roaming switch.
        val ftOff = s.security == "open" || !roaming
        Toggle("Fast roaming (802.11r)", !ftOff && !s.noFastRoaming, enabled = !ftOff) { onChange(s.copy(noFastRoaming = !it)) }
        Text(
            when {
                s.security == "open" -> "Fast roaming needs a password."
                !roaming -> "Turn on roaming in Settings first."
                else -> "Devices move between nodes in tens of milliseconds instead of hundreds. Some older devices mishandle it; turn it off here if one keeps dropping."
            },
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        TextButton(onClick = { confirmDelete = true }) { Text("Delete", color = Bad) }
    }
    if (confirmDelete) Confirm("Delete ${s.name.ifBlank { "this network" }}?", "Takes effect when you save.", "Delete", onDelete) { confirmDelete = false }
}

@Composable
private fun Toggle(label: String, value: Boolean, enabled: Boolean = true, onChange: (Boolean) -> Unit) {
    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
        Text(label, Modifier.weight(1f), color = if (enabled) Color.Unspecified else MaterialTheme.colorScheme.onSurfaceVariant)
        Switch(checked = value, onCheckedChange = onChange, enabled = enabled)
    }
}

// ------------------------------------------------------------------ settings

@Composable
private fun SettingsTab(view: DashboardView, vm: AppViewModel, history: List<io.github.jad3675.trellis.net.HistEntry>?) {
    val c = view.cluster
    var name by remember(c.version) { mutableStateOf(c.name) }
    var country by remember(c.version) { mutableStateOf(c.country) }
    var roaming by remember(c.version) { mutableStateOf(c.roaming) }
    var ch2 by remember(c.version) { mutableStateOf(c.radios.channel2g) }
    var w2 by remember(c.version) { mutableStateOf(c.radios.width2g.toString()) }
    var ch5 by remember(c.version) { mutableStateOf(c.radios.channel5g) }
    var w5 by remember(c.version) { mutableStateOf(c.radios.width5g.toString()) }
    var b11 by remember(c.version) { mutableStateOf(c.radios.legacy2g) }
    var bch by remember(c.version) { mutableStateOf(c.backhaul.channel.toString()) }
    var bw by remember(c.version) { mutableStateOf(c.backhaul.width.toString()) }
    var rotate by remember(c.version) { mutableStateOf(false) }
    var keys by remember(c.version) { mutableStateOf(c.sshKeys.joinToString("\n")) }
    var confirmBackhaul by remember { mutableStateOf(false) }
    val widths2 = listOf("20" to "20 MHz", "40" to "40 MHz")
    val widths5 = listOf("20" to "20 MHz", "40" to "40 MHz", "80" to "80 MHz", "160" to "160 MHz")
    val legacy2g = listOf("" to "On: 5.5 and 11 Mbps (default)", "full" to "On: all rates, beacons at 1 Mbps", "off" to "Off: OFDM only")

    fun request() = SettingsRequest(
        name = name.trim(), country = country.trim().uppercase(), roaming = roaming,
        radios = RadioDefaults(ch2.trim(), ch5.trim(), w2.toInt(), w5.toInt(), b11),
        backhaul = BackhaulSettings(bch.trim().toIntOrNull() ?: 0, bw.toInt(), rotate),
        sshKeys = keys.lines().map { it.trim() }.filter { it.isNotEmpty() },
    )
    val backhaulChanged = bch.trim() != c.backhaul.channel.toString() || bw != c.backhaul.width.toString() ||
        rotate || country.trim().uppercase() != c.country

    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp)) {
        Section("Network") {
            Field("Name", name, { name = it })
            Field("Country code", country, { country = it.uppercase().take(2) })
            Toggle("Fast roaming (802.11r/k/v)", roaming) { roaming = it }
            Text("Turn off only if an old client refuses to connect.", style = MaterialTheme.typography.bodySmall)
        }
        Section("Client radios (nodes can override)") {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Field("2.4 GHz channel", ch2, { ch2 = it }, modifier = Modifier.weight(1f))
                Picker("Width", w2, widths2, { w2 = it }, modifier = Modifier.weight(1f))
            }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Field("5 GHz channel", ch5, { ch5 = it }, modifier = Modifier.weight(1f))
                Picker("Width", w5, widths5, { w5 = it }, modifier = Modifier.weight(1f))
            }
            Picker("802.11b compatibility (2.4 GHz)", b11, legacy2g, { b11 = it }, modifier = Modifier.fillMaxWidth())
            Text(
                "Some devices only see 802.11b beacons: pet trackers that detect home by Wi-Fi (Tractive, for one) and some " +
                    "older IoT gadgets. 5.5 and 11 Mbps makes the network visible to them at little cost; 1 Mbps reaches a little " +
                    "farther but each beacon takes about six times the airtime.",
                style = MaterialTheme.typography.bodySmall,
            )
        }
        Section("Mesh backhaul") {
            Text(
                "All nodes must share this channel. Changes are staged (members first, primary last) but mesh-only " +
                    "nodes still drop briefly. In the US prefer 149 to 165: no radar detection, full power.",
                style = MaterialTheme.typography.bodySmall,
            )
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Field("Channel", bch, { bch = it.filter(Char::isDigit).take(3) }, number = true, modifier = Modifier.weight(1f))
                Picker("Width", bw, widths5, { bw = it }, modifier = Modifier.weight(1f))
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                Checkbox(checked = rotate, onCheckedChange = { rotate = it })
                Text("Generate a new mesh key")
            }
            Text("Mesh ID ${c.backhaul.meshId}", style = MaterialTheme.typography.bodySmall)
        }
        Section("SSH access") {
            Text("Password login is off on all nodes. One OpenSSH public key per line.", style = MaterialTheme.typography.bodySmall)
            Field("Public keys", keys, { keys = it }, singleLine = false)
        }
        Button(
            onClick = { if (backhaulChanged) confirmBackhaul = true else vm.saveSettings(request()) },
            modifier = Modifier.fillMaxWidth().padding(vertical = 8.dp),
        ) { Text("Save") }
        HistoryCard(history, vm)
    }
    if (confirmBackhaul) Confirm(
        "Change the mesh backhaul?",
        "Every node retunes its backhaul. Mesh-only nodes lose their link for a moment; any node that cannot " +
            "reach the primary afterwards falls back to the old settings and reports a failure.",
        "Apply", { vm.saveSettings(request()) },
    ) { confirmBackhaul = false }
}

// ------------------------------------------------------------------ account

@Composable
private fun AccountTab(vm: AppViewModel, theme: ThemeMode) {
    var cur by remember { mutableStateOf("") }
    var n1 by remember { mutableStateOf("") }
    var n2 by remember { mutableStateOf("") }
    var confirmForget by remember { mutableStateOf(false) }
    val mismatch = n2.isNotEmpty() && n1 != n2
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp)) {
        Section("Change admin password") {
            Text("Replicated to every node so any of them can be promoted.", style = MaterialTheme.typography.bodySmall)
            Field("Current password", cur, { cur = it }, secret = true)
            Field("New password (10+ characters)", n1, { n1 = it }, secret = true)
            Field("Repeat", n2, { n2 = it }, secret = true, supporting = if (mismatch) "Passwords do not match" else null)
            Button(
                onClick = { vm.changePassword(cur, n1); cur = ""; n1 = ""; n2 = "" },
                enabled = cur.isNotEmpty() && n1.isNotEmpty() && !mismatch,
            ) { Text("Change password") }
        }
        Section("Appearance") {
            ThemeChoices(theme, vm::setTheme)
        }
        Section("This phone") {
            Text("Forget the node address, trusted node identities and the saved password.", style = MaterialTheme.typography.bodySmall)
            OutlinedButton(onClick = { confirmForget = true }) { Text("Forget this network", color = Bad) }
        }
    }
    if (confirmForget) Confirm(
        "Forget this network?", "You will need the node address and password to connect again.", "Forget",
        { vm.forgetEverything() },
    ) { confirmForget = false }
}
