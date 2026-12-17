package io.github.jad3675.trellis.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.unit.dp
import io.github.jad3675.trellis.net.DashboardView
import io.github.jad3675.trellis.net.DeviceSpeed
import io.github.jad3675.trellis.net.LinkResult
import java.net.URLEncoder
import kotlin.math.roundToInt

private fun mbps(v: Double) = if (v >= 100) v.roundToInt().toString() else "%.1f".format(v)

/** Node-to-node throughput and latency over the mesh. */
@Composable
@OptIn(ExperimentalLayoutApi::class)
fun MeshSpeedCard(view: DashboardView, results: List<LinkResult>?, left: Int, onRun: (List<Pair<String, String>>) -> Unit) {
    val primary = view.nodes.firstOrNull { it.primary } ?: view.nodes.firstOrNull() ?: return
    val others = view.nodes.filter { it.id != primary.id && it.online }
    var from by rememberSaveable { mutableStateOf((others.firstOrNull() ?: primary).id) }
    var to by rememberSaveable { mutableStateOf(primary.id) }
    Section("Mesh speed") {
        Text(
            "Measures the path between two nodes: the first pulls from and pushes to the second for 8 seconds each way " +
                "while timing small requests. Wi-Fi clients on a node share what its path to the wired node can carry.",
            style = MaterialTheme.typography.bodySmall,
        )
        FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            NodePicker(view, from) { from = it }
            Text("→", modifier = Modifier.padding(top = 12.dp))
            NodePicker(view, to) { to = it }
        }
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Button(onClick = { onRun(listOf(from to to)) }, enabled = left == 0 && from != to) { Text("Test") }
            OutlinedButton(onClick = { onRun(others.map { it.id to primary.id }) }, enabled = left == 0 && others.isNotEmpty()) {
                Text("Every node to ${primary.name}")
            }
        }
        if (left > 0) Text("Testing… $left left, about 20 s each", style = MaterialTheme.typography.bodySmall)
        if (results.isNullOrEmpty()) Text("No tests yet.", style = MaterialTheme.typography.bodySmall)
        results?.take(12)?.forEach { r ->
            Column(Modifier.padding(vertical = 4.dp)) {
                Row {
                    Text("${r.fromName} → ${r.toName}", style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f))
                    Text(ago(r.at), style = MaterialTheme.typography.labelSmall)
                }
                if (r.error.isNotBlank()) {
                    Text(r.error, color = Bad, style = MaterialTheme.typography.bodySmall)
                } else {
                    Text(
                        "${mbps(r.downMbps)} down / ${mbps(r.upMbps)} up Mbit/s · " +
                            "%.1f ms idle, %.1f / %.1f ms busy".format(r.idleMs, r.downMs, r.upMs),
                        style = MaterialTheme.typography.bodySmall,
                    )
                }
                if (r.path.isNotBlank()) Text(r.path, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
}

@Composable
private fun NodePicker(view: DashboardView, value: String, onPick: (String) -> Unit) {
    var open by rememberSaveable { mutableStateOf(false) }
    Column {
        OutlinedButton(onClick = { open = true }) { Text(view.nodes.firstOrNull { it.id == value }?.name ?: "Pick") }
        DropdownMenu(open, { open = false }) {
            view.nodes.forEach { n -> DropdownMenuItem(text = { Text(n.name) }, onClick = { onPick(n.id); open = false }) }
        }
    }
}

/** Where this phone can run its Wi-Fi test; opens the node's own page in the browser. */
@Composable
fun DeviceSpeedDialog(d: DeviceSpeed, onClose: () -> Unit) {
    val uri = LocalUriHandler.current
    fun link(id: String): String? {
        val n = d.nodes.firstOrNull { it.id == id } ?: return null
        val port = if (d.port != 0 && d.port != 80) ":${d.port}" else ""
        val enc = { s: String -> URLEncoder.encode(s, "UTF-8") }
        return "http://${n.ip}$port/speedtest?k=${enc(n.token)}&n=${enc(n.name)}"
    }
    val on = d.nodes.firstOrNull { it.id == d.node }
    AlertDialog(
        onDismissRequest = onClose,
        title = { Text("Test this phone's Wi-Fi") },
        text = {
            Column {
                Text(
                    when {
                        on != null && !d.wired -> "This phone is on ${on.name}" +
                            (if (d.band.isNotBlank()) " (${bandName(d.band)}" + (if (d.signal != 0) ", ${d.signal} dBm)" else ")") else "") + "."
                        else -> "Could not tell which node this phone is on. Pick the nearest one."
                    },
                )
                d.mesh?.let { m ->
                    Text(
                        "Last mesh test from there: ${mbps(m.downMbps)} / ${mbps(m.upMbps)} Mbit/s.",
                        style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 6.dp),
                    )
                }
                d.nodes.forEach { n ->
                    TextButton(onClick = { link(n.id)?.let { uri.openUri(it) } }) {
                        Text("Test with ${n.name}" + if (n.id == d.node) " (this phone's node)" else "")
                    }
                }
                Text(
                    "Opens in the browser, served over plain HTTP by the node itself, so only the Wi-Fi link is measured. " +
                        "The pass in the link lasts 15 minutes.",
                    style = MaterialTheme.typography.bodySmall,
                )
            }
        },
        confirmButton = { TextButton(onClick = onClose) { Text("Close") } },
    )
}
