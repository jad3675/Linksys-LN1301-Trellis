package io.github.jad3675.trellis.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.unit.dp
import io.github.jad3675.trellis.net.DevEvent
import io.github.jad3675.trellis.net.DeviceDetail
import io.github.jad3675.trellis.net.DevicesView
import io.github.jad3675.trellis.net.ClientList
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter

/** What happened to a device, in words. */
fun devEventText(e: DevEvent, nodes: Map<String, String>): String {
    fun nn(id: String) = nodes[id] ?: id.take(8)
    val ft = if (e.ft) " · fast roaming" else ""
    val sig = if (e.signal != 0) ", ${e.signal} dBm" else ""
    return when (e.kind) {
        "connect" -> "Connected to ${nn(e.node)} (${bandName(e.band)}$sig)$ft"
        "disconnect" -> "Left ${nn(e.node)}" + if (e.signal != 0) " (last at ${e.signal} dBm)" else ""
        "reconnect" -> if (e.gap > 0) "Dropped off ${nn(e.node)} and was back after ${e.gap} s" else "Reconnected to ${nn(e.node)} (${bandName(e.band)})"
        "roam" -> "Roamed ${nn(e.from)} → ${nn(e.node)} (${bandName(e.band)}$sig)$ft"
        "band" -> "Moved from ${bandName(e.fromBand)} to ${bandName(e.band)} on ${nn(e.node)}"
        "steer" -> "Steering: ${e.detail}"
        else -> e.kind
    }
}

private val whenFmt = DateTimeFormatter.ofPattern("MMM d, HH:mm")

private fun whenText(iso: String): String =
    runCatching { whenFmt.format(Instant.parse(iso).atZone(ZoneId.systemDefault())) }.getOrDefault(iso)

/**
 * Two weeks of hourly signal: the bar spans the hour's weakest and strongest
 * reading, the dot is the mean, the colour is the node it was on.
 */
@Composable
@OptIn(ExperimentalLayoutApi::class)
fun DeviceHistChart(hd: DeviceDetail) {
    if (hd.hours.isEmpty()) {
        Text("No hourly history yet: it builds up while the device is connected.", style = MaterialTheme.typography.bodySmall); return
    }
    val palette = LocalStatus.current.palette
    val order = hd.hours.map { it.node }.filter { it.isNotBlank() }.distinct()
    fun col(id: String) = palette[order.indexOf(id).coerceAtLeast(0) % palette.size]
    val grid = MaterialTheme.colorScheme.outlineVariant
    val now = System.currentTimeMillis() / 1000
    val t0 = minOf(hd.hours.first().t, now - 24 * 3600)
    val span = (now - t0).coerceAtLeast(3600).toFloat()
    Canvas(Modifier.fillMaxWidth().height(120.dp)) {
        fun y(v: Int) = ((-30 - v.coerceIn(-95, -30)) / 65f) * size.height
        fun x(t: Long) = (t - t0) / span * size.width
        listOf(-40, -60, -75, -90).forEach { v -> drawLine(grid, Offset(0f, y(v)), Offset(size.width, y(v)), 1f) }
        val bw = (size.width / (span / 3600f)).coerceIn(2f, 14f)
        hd.hours.filter { it.n > 0 }.forEach { h ->
            val cx = x(h.t + 1800)
            val c = col(h.node)
            drawLine(c.copy(alpha = 0.35f), Offset(cx, y(h.sigMax)), Offset(cx, y(h.sigMin)), bw)
            drawCircle(c, radius = (bw / 2).coerceAtMost(4f), center = Offset(cx, y(h.avg)))
        }
    }
    Row(Modifier.fillMaxWidth()) {
        Text("-40 … -90 dBm", style = MaterialTheme.typography.labelSmall, modifier = Modifier.weight(1f))
        Text("last ${((now - t0) / 86400).coerceAtLeast(1)} days", style = MaterialTheme.typography.labelSmall)
    }
    FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        order.forEach { id ->
            Row(verticalAlignment = Alignment.CenterVertically) {
                Box(Modifier.size(10.dp).background(col(id), RoundedCornerShape(2.dp)))
                Text(" " + (hd.nodes[id] ?: id.take(8)), style = MaterialTheme.typography.labelSmall)
            }
        }
    }
}

/** The history part of the client sheet. */
@Composable
fun DeviceHistSection(hd: DeviceDetail) {
    var all by remember(hd.mac) { mutableStateOf(false) }
    Text("Last two weeks", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 10.dp))
    val facts = buildList {
        if (hd.drops1h > 0) add("${hd.drops1h} drop${if (hd.drops1h > 1) "s" else ""} in the last hour")
        if (hd.drops24h > 0) add("${hd.drops24h} in the last day")
        if (hd.roams24h > 0) add("${hd.roams24h} roam${if (hd.roams24h > 1) "s" else ""} in the last day")
    }
    if (facts.isNotEmpty()) Text(facts.joinToString(" · "), style = MaterialTheme.typography.bodySmall, color = if (hd.drops1h >= 3) Warn else MaterialTheme.colorScheme.onSurface)
    DeviceHistChart(hd)
    val evs = if (all) hd.events else hd.events.take(30)
    evs.forEach { e ->
        Row(Modifier.padding(vertical = 2.dp)) {
            Text(whenText(e.at), style = MaterialTheme.typography.labelSmall, modifier = Modifier.width(92.dp))
            Text(devEventText(e, hd.nodes), style = MaterialTheme.typography.bodySmall)
        }
    }
    if (hd.events.size > 30) TextButton(onClick = { all = !all }) { Text(if (all) "Show fewer" else "Show all ${hd.events.size}") }
}

/** Devices seen recently that are not connected now. */
@Composable
fun RecentDevices(dv: DevicesView?, live: ClientList, onOpen: (String) -> Unit) {
    if (dv == null) return
    val now = live.clients.map { it.mac }.toSet()
    val away = dv.devices.filter { !it.connected && it.mac !in now }
    Section("Recently seen") {
        if (away.isEmpty()) Text("Every device seen recently is connected now.", style = MaterialTheme.typography.bodySmall)
        away.take(50).forEach { d ->
            Row(Modifier.fillMaxWidth().clickable { onOpen(d.mac) }.padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                Text(d.name.ifBlank { d.mac }, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f))
                if (d.drops24h > 0) Pill("${d.drops24h} drops", Warn)
                Text("  ${ago(d.last)}" + if (d.nodeName.isNotBlank()) " · ${d.nodeName}" else "", style = MaterialTheme.typography.labelSmall)
            }
        }
        val u = dv.usage
        Text(
            "History covers ${u.devices} device${if (u.devices == 1) "" else "s"} over the last ${u.days} days and takes " +
                "${fmtBytes(u.bytes)} of the primary's storage (limit ${fmtBytes(u.limit)}). It records events and hourly " +
                "summaries, not every reading, and the oldest days go first. It is kept on the primary: if another node " +
                "takes over, its history starts from there.",
            style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 6.dp),
        )
    }
}
