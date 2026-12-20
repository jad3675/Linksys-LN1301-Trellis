package io.github.jad3675.trellis.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.jad3675.trellis.net.DashboardView
import io.github.jad3675.trellis.net.ToolJob
import io.github.jad3675.trellis.net.ToolRequest
import io.github.jad3675.trellis.net.ToolsView

private val TOOL_LABELS = linkedMapOf(
    "ping" to "Ping", "trace" to "Trace", "dns" to "DNS lookup", "port" to "Port check",
    "mesh_ping" to "Mesh ping", "mesh_trace" to "Mesh trace", "locate" to "Find device",
)

private val TOOL_HELP = mapOf(
    "ping" to "ICMP echo from the chosen node: loss, round-trip times and jitter. \"Don't fragment\" with a large size finds the path MTU.",
    "trace" to "Each hop to the target with its loss and latency, mtr-style. Loss at a middle hop that does not carry on to later hops is usually a router answering probes slowly.",
    "dns" to "Asks a DNS server directly, with the time it took. Leave the server empty to use the node's own (normally your router).",
    "port" to "Opens a TCP connection to the target: whether something listens there, and how long the handshake takes.",
    "mesh_ping" to "Pings another node over the mesh itself (batman-adv), beneath IP.",
    "mesh_trace" to "The nodes a mesh packet passes through to reach another node.",
    "locate" to "Which node a device is on, and how, by IP address, MAC address or name.",
)

private fun ms(v: Double) = when {
    v >= 100 -> "%.0f".format(v)
    v >= 10 -> "%.1f".format(v)
    else -> "%.2f".format(v)
}

private fun isMesh(t: String) = t == "mesh_ping" || t == "mesh_trace"

@Composable
@OptIn(ExperimentalLayoutApi::class)
fun ToolsTab(view: DashboardView, tools: ToolsView?, job: ToolJob?, vm: AppViewModel) {
    val primary = view.nodes.firstOrNull { it.primary } ?: view.nodes.firstOrNull()
    var tool by rememberSaveable { mutableStateOf("ping") }
    var node by rememberSaveable { mutableStateOf(primary?.id.orEmpty()) }
    var target by rememberSaveable { mutableStateOf("") }
    var count by rememberSaveable { mutableStateOf("10") }
    var interval by rememberSaveable { mutableStateOf("1") }
    var size by rememberSaveable { mutableStateOf("56") }
    var df by rememberSaveable { mutableStateOf(false) }
    var rounds by rememberSaveable { mutableStateOf("5") }
    var type by rememberSaveable { mutableStateOf("A") }
    var server by rememberSaveable { mutableStateOf("") }
    var port by rememberSaveable { mutableStateOf("443") }
    val lim = tools?.limits ?: io.github.jad3675.trellis.net.ToolLimits()
    val others = view.nodes.filter { it.id != node }
    // Mesh tools pick a node; until one is chosen, the first other node.
    val goal = if (isMesh(tool) && others.none { it.id == target }) others.firstOrNull()?.id.orEmpty() else target
    val busy = job != null && !job.done

    fun run() {
        val t = goal.trim()
        val r = ToolRequest(node = if (tool == "locate") "" else node, tool = tool, target = t)
        vm.runTool(
            when (tool) {
                "ping" -> r.copy(count = count.toIntOrNull() ?: 0, interval = interval.toDoubleOrNull() ?: 0.0, size = size.toIntOrNull() ?: 0, df = df)
                "trace" -> r.copy(rounds = rounds.toIntOrNull() ?: 0)
                "dns" -> r.copy(type = type, server = server.trim())
                "port" -> r.copy(port = port.toIntOrNull() ?: 0)
                "mesh_ping" -> r.copy(count = count.toIntOrNull() ?: 0)
                else -> r
            },
        )
    }

    fun load(j: ToolJob) {
        val q = j.request
        if (isMesh(tool) != isMesh(q.tool)) target = ""
        tool = q.tool
        target = q.target
        if (q.node.isNotBlank()) node = q.node
        if (q.count > 0) count = q.count.toString()
        if (q.interval > 0) interval = q.interval.toString()
        if (q.size > 0) size = q.size.toString()
        if (q.rounds > 0) rounds = q.rounds.toString()
        if (q.port > 0) port = q.port.toString()
        if (q.tool == "ping") df = q.df
        if (q.tool == "dns") { type = q.type.ifBlank { "A" }; server = q.server }
        vm.showTool(j.id)
    }

    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp)) {
        Section {
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                TOOL_LABELS.forEach { (k, label) ->
                    FilterChip(selected = tool == k, onClick = {
                        if (isMesh(tool) != isMesh(k)) target = ""
                        tool = k
                    }, label = { Text(label) })
                }
            }
            Text(TOOL_HELP[tool].orEmpty(), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (tool != "locate") {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text("Run on", style = MaterialTheme.typography.bodyMedium, modifier = Modifier.width(76.dp))
                    NodeMenu(view, node, onlineOnly = true) { node = it }
                }
            }
            if (isMesh(tool)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text("To node", style = MaterialTheme.typography.bodyMedium, modifier = Modifier.width(76.dp))
                    NodeMenu(view, goal, exclude = node) { target = it }
                }
            } else {
                Field(
                    when (tool) {
                        "locate" -> "IP address, MAC address or name"
                        "dns" -> "Name (or an IP address for PTR)"
                        else -> "Host name or IP address"
                    },
                    target, { target = it },
                )
            }
            when (tool) {
                "ping" -> {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Field("Count", count, { count = it }, Modifier.weight(1f), number = true)
                        Field("Interval s", interval, { interval = it }, Modifier.weight(1f), number = true)
                        Field("Bytes", size, { size = it }, Modifier.weight(1f), number = true)
                    }
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Checkbox(df, { df = it })
                        Text("Don't fragment", style = MaterialTheme.typography.bodyMedium)
                    }
                    Text(
                        "Up to ${lim.maxCount} packets, ${"%.1f".format(lim.minInterval)} to ${"%.0f".format(lim.maxInterval)} s apart, ${lim.maxSize} bytes.",
                        style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
                "trace" -> Field("Rounds (up to ${lim.maxRounds})", rounds, { rounds = it }, number = true)
                "dns" -> {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        TypeMenu(tools?.dnsTypes?.ifEmpty { null } ?: listOf("A", "AAAA"), type) { type = it }
                        Field("Server", server, { server = it }, Modifier.weight(1f),
                            supporting = if (tools?.dnsServer.isNullOrBlank()) "Empty: the node's own" else "Empty: the node's own (${tools?.dnsServer} here)")
                    }
                }
                "port" -> Field("Port", port, { port = it }, number = true)
                "mesh_ping" -> Field("Count", count, { count = it }, number = true)
            }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Button(onClick = ::run, enabled = !busy && goal.isNotBlank()) { Text("Run") }
                if (busy) OutlinedButton(onClick = vm::stopTool) { Text("Stop") }
            }
        }
        job?.let { ToolOutput(view, it) }
        val runs = tools?.runs.orEmpty().filter { it.id != job?.id }
        if (runs.isNotEmpty()) {
            Section("Recent runs") {
                runs.forEach { r ->
                    Column(Modifier.fillMaxWidth().clickable { load(r) }.padding(vertical = 6.dp)) {
                        Row {
                            Text(title(view, r), style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f))
                            Text(ago(r.started), style = MaterialTheme.typography.labelSmall)
                        }
                        val s = summary(r)
                        if (s.isNotBlank()) Text(s, style = MaterialTheme.typography.bodySmall, color = if (r.error.isNotBlank()) Bad else MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                }
            }
        }
    }
}

private fun title(view: DashboardView, j: ToolJob): String {
    val q = j.request
    val what = if (isMesh(q.tool)) view.nodes.firstOrNull { it.id == q.target }?.name ?: q.target else q.target
    val label = TOOL_LABELS[q.tool] ?: q.tool
    return if (q.tool == "locate") "$label: $what" else "$label $what from ${j.nodeName.ifBlank { j.node.take(8) }}"
}

private fun summary(r: ToolJob): String = when {
    !r.done -> "running"
    r.error.isNotBlank() -> r.error
    r.ping != null && r.ping.sent > 0 -> "%.0f%% loss".format(r.ping.loss) + if (r.ping.recv > 0) ", ${ms(r.ping.avg)} ms avg" else ""
    r.dns != null -> "${r.dns.rcode}, ${r.dns.answers.size} answers, ${ms(r.dns.ms)} ms"
    r.port != null -> if (r.port.open) "open, ${ms(r.port.ms)} ms" else "closed"
    r.request.tool == "locate" -> r.lines.firstOrNull().orEmpty()
    else -> ""
}

@Composable
private fun Stat(label: String, big: String, sub: String, modifier: Modifier = Modifier) {
    Column(modifier) {
        Text(label.uppercase(), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Text(big, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold)
        Text(sub, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
private fun ToolOutput(view: DashboardView, j: ToolJob) {
    Section {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(title(view, j), style = MaterialTheme.typography.titleMedium, modifier = Modifier.weight(1f, fill = false))
            when {
                !j.done -> Pill("running", MaterialTheme.colorScheme.primary)
                j.error.isNotBlank() -> Pill("failed", Bad)
                else -> Pill("done", Ok)
            }
        }
        if (j.error.isNotBlank()) Text(j.error, color = Bad, style = MaterialTheme.typography.bodySmall)
        j.ping?.takeIf { it.sent > 0 }?.let { p ->
            Row(Modifier.fillMaxWidth()) {
                Stat("Loss", "%.0f%%".format(p.loss), "${p.recv} of ${p.sent} back", Modifier.weight(1f))
                if (p.recv > 0) Stat("Average", "${ms(p.avg)} ms", "${ms(p.min)} to ${ms(p.max)}", Modifier.weight(1f))
                if (p.recv > 1) Stat("Jitter", "${ms(p.jitter)} ms", "between replies", Modifier.weight(1f))
            }
        }
        if (j.hops.isNotEmpty()) {
            j.hops.forEach { x ->
                Row(Modifier.fillMaxWidth().padding(vertical = 2.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text("${x.ttl}", style = MaterialTheme.typography.bodySmall, modifier = Modifier.width(22.dp))
                    Column(Modifier.weight(1f)) {
                        Text(if (x.addr.isBlank()) "no answer" else x.name.ifBlank { x.addr }, style = MaterialTheme.typography.bodySmall,
                            color = if (x.addr.isBlank()) MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.onSurface)
                        val sub = listOfNotNull(x.addr.takeIf { x.name.isNotBlank() }, x.note.ifBlank { null }).joinToString(" · ")
                        if (sub.isNotBlank()) Text(sub, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    Text("%.0f%%".format(x.loss), style = MaterialTheme.typography.bodySmall, color = if (x.loss >= 50) Bad else MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.width(44.dp))
                    Text(if (x.recv > 0) "${ms(x.avg)} ms" else "-", style = MaterialTheme.typography.bodySmall, modifier = Modifier.width(64.dp))
                    Text(if (x.recv > 0) "${ms(x.best)}–${ms(x.worst)}" else "", style = MaterialTheme.typography.labelSmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.width(76.dp))
                }
            }
            HorizontalDivider()
        }
        j.dns?.let { d ->
            Row(Modifier.fillMaxWidth()) {
                Stat("Result", d.rcode.ifBlank { "-" }, "${d.answers.size} answer${if (d.answers.size == 1) "" else "s"}" + if (d.authoritative) " · authoritative" else "", Modifier.weight(1f))
                Stat("Time", "${ms(d.ms)} ms", "from ${d.server}" + if (d.tcp) " (TCP)" else "", Modifier.weight(1f))
            }
            (d.answers + d.authority).forEach { a ->
                Text("${a.type}  ${a.data}", style = MaterialTheme.typography.bodySmall, fontFamily = FontFamily.Monospace)
            }
        }
        j.port?.let { p ->
            Row(Modifier.fillMaxWidth()) {
                Stat("Port", if (p.open) "Open" else "Closed", if (p.open) p.addr else "${p.addr}: ${p.error.ifBlank { "no answer" }}", Modifier.weight(1f))
                if (p.open) Stat("Connect", "${ms(p.ms)} ms", "TCP handshake", Modifier.weight(1f))
            }
        }
        if (j.request.tool == "locate") {
            if (j.locate.isEmpty()) Text(j.lines.joinToString(" "), style = MaterialTheme.typography.bodySmall)
            j.locate.forEach { x ->
                Column(Modifier.padding(vertical = 3.dp)) {
                    Text(listOf(x.hostname, x.ip).filter { it.isNotBlank() }.joinToString(" · ").ifBlank { x.mac }, style = MaterialTheme.typography.bodyMedium)
                    Text(
                        if (x.connected) "${x.nodeName}, ${x.via}" + (if (x.signal != 0) ", ${x.signal} dBm" else "")
                        else "Last seen on ${x.nodeName.ifBlank { "?" }} ${ago(x.lastSeen)}",
                        style = MaterialTheme.typography.bodySmall,
                    )
                    Text(x.mac, style = MaterialTheme.typography.labelSmall, fontFamily = FontFamily.Monospace, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        } else if (j.lines.isNotEmpty() || !j.done) {
            Column(Modifier.horizontalScroll(rememberScrollState())) {
                Text(
                    j.lines.joinToString("\n").ifBlank { "Starting…" },
                    fontFamily = FontFamily.Monospace, fontSize = 11.sp, lineHeight = 15.sp,
                )
            }
        }
    }
}

@Composable
private fun NodeMenu(view: DashboardView, value: String, exclude: String? = null, onlineOnly: Boolean = false, onPick: (String) -> Unit) {
    var open by rememberSaveable { mutableStateOf(false) }
    Column {
        OutlinedButton(onClick = { open = true }) { Text(view.nodes.firstOrNull { it.id == value }?.name ?: "Pick a node") }
        DropdownMenu(open, { open = false }) {
            view.nodes.filter { it.id != exclude }.forEach { n ->
                DropdownMenuItem(
                    text = { Text(n.name + if (n.online) "" else " (offline)") },
                    enabled = n.online || !onlineOnly,
                    onClick = { onPick(n.id); open = false },
                )
            }
        }
    }
}

@Composable
private fun TypeMenu(types: List<String>, value: String, onPick: (String) -> Unit) {
    var open by rememberSaveable { mutableStateOf(false) }
    Column {
        OutlinedButton(onClick = { open = true }) { Text(value) }
        DropdownMenu(open, { open = false }) {
            types.forEach { t -> DropdownMenuItem(text = { Text(t) }, onClick = { onPick(t); open = false }) }
        }
    }
}
