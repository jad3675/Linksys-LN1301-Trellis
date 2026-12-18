package io.github.jad3675.trellis.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TimePicker
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.material3.rememberTimePickerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.jad3675.trellis.net.ChanBusy
import io.github.jad3675.trellis.net.ClientDetail
import io.github.jad3675.trellis.net.Insight
import io.github.jad3675.trellis.net.NodeRadios
import io.github.jad3675.trellis.net.Quality
import io.github.jad3675.trellis.net.RadioView
import io.github.jad3675.trellis.net.SignalSample
import io.github.jad3675.trellis.net.SteerAttempt
import io.github.jad3675.trellis.net.Util
import io.github.jad3675.trellis.net.WifiSettingsRequest
import io.github.jad3675.trellis.net.WifiView
import io.github.jad3675.trellis.net.RoutingView
import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import kotlin.math.roundToInt

// ------------------------------------------------------------------ insights

/** Plain-language findings; [limit] shows only the first few. */
@Composable
fun InsightsCard(list: List<Insight>, vm: AppViewModel, limit: Int = 0) {
    if (list.isEmpty()) return
    val shown = if (limit > 0) list.take(limit) else list
    Section("Insights") {
        shown.forEach { i -> InsightRow(i, vm) }
        if (limit > 0 && list.size > limit) TextButton(onClick = { vm.selectTab(Tab.Radios) }) { Text("All ${list.size} insights") }
    }
}

@Composable
private fun InsightRow(i: Insight, vm: AppViewModel) {
    val color = if (i.level == "warn") Warn else Info
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(6.dp)).background(color.copy(alpha = 0.08f)).padding(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(Modifier.width(3.dp).height(36.dp).background(color))
        Column(Modifier.weight(1f).padding(start = 10.dp)) {
            Text(i.title, style = MaterialTheme.typography.titleSmall)
            if (i.detail.isNotBlank()) Text(i.detail, style = MaterialTheme.typography.bodySmall)
        }
        val a = i.action
        val go: (() -> Unit)? = when {
            a == "survey" || a == "plan" || a == "backhaul" || a == "settings" || a == "routing" -> { { vm.selectTab(Tab.Radios) } }
            a == "clients" -> { { vm.selectTab(Tab.Clients) } }
            a.startsWith("client:") -> { { vm.showClient(a.removePrefix("client:")) } }
            a.startsWith("node:") -> { { vm.selectTab(Tab.Nodes) } }
            else -> null
        }
        if (go != null) TextButton(onClick = go) { Text(if (a == "plan" || a == "backhaul") "Review" else "Open") }
    }
}

// ------------------------------------------------------------------ radios tab

@Composable
fun RadiosTab(w: WifiView?, vm: AppViewModel, routing: RoutingView? = null) {
    if (w == null) {
        Text("Loading…", Modifier.padding(16.dp)); return
    }
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp)) {
        HandsOffCard(w, vm)
        InsightsCard(w.insights, vm)
        PlanCard(w, vm)
        SurveyCard(w, vm)
        BackhaulCard(w, vm)
        routing?.let { RoutingCard(it, vm) }
        Text("Radios", style = MaterialTheme.typography.titleLarge, modifier = Modifier.padding(top = 10.dp, bottom = 2.dp))
        w.nodes.forEach { NodeRadiosCard(it) }
        Text(
            "Airtime busy is the share of time the channel was in use over the last 10 seconds: by this radio (blue) and by everything " +
                "else (amber): other networks and interference. On the backhaul every node hears the others talking on the shared " +
                "channel; that part is estimated from what each node it hears sends, and shown in grey.",
            style = MaterialTheme.typography.bodySmall,
        )
        SteeringCard(w, vm)
        RadioSettingsCard(w, vm)
    }
}

/** A radio's busy share, split into its own traffic and the rest. */
@Composable
fun AirBar(u: Util?, mesh: Double? = null) {
    if (u == null) {
        Text("measuring…", style = MaterialTheme.typography.bodySmall); return
    }
    val own = MaterialTheme.colorScheme.primary
    val other = Warn
    val meshCol = MaterialTheme.colorScheme.outline
    val track = MaterialTheme.colorScheme.surfaceVariant
    val oth = u.other.coerceIn(0.0, 100.0 - u.self.coerceIn(0.0, 100.0))
    val m = mesh?.coerceIn(0.0, oth)
    Row(verticalAlignment = Alignment.CenterVertically) {
        Canvas(Modifier.width(72.dp).height(8.dp)) {
            drawRoundRect(track, cornerRadius = CornerRadius(3f, 3f))
            val s = (u.self.coerceIn(0.0, 100.0) / 100 * size.width).toFloat()
            val mw = ((m ?: 0.0) / 100 * size.width).toFloat()
            val o = ((oth - (m ?: 0.0)) / 100 * size.width).toFloat()
            drawRect(own, size = Size(s, size.height))
            if (mw > 0) drawRect(meshCol, topLeft = Offset(s, 0f), size = Size(mw, size.height))
            drawRect(other, topLeft = Offset(s + mw, 0f), size = Size(o, size.height))
        }
        Text(" ${u.busy.roundToInt()}%", style = MaterialTheme.typography.bodySmall)
        Text(
            if (m == null) " (${u.other.roundToInt()}% other)" else " (${(oth - m).roundToInt()}% outside the mesh)",
            style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

/** One switch for every automatic radio and client action. */
@Composable
fun HandsOffCard(w: WifiView, vm: AppViewModel) {
    val on = w.settings.handsOff
    Section("Hands off") {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(
                if (on) "On: Trellis changes nothing on its own." else "Off: steering and the nightly survey run as set.",
                style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f),
                color = if (on) Warn else MaterialTheme.colorScheme.onSurface,
            )
            Switch(checked = on, onCheckedChange = { vm.setHandsOff(it) })
        }
        Text(
            "Stops steering requests, client measurements, the nightly survey and its plan. Steering still shows what it " +
                "would have done, and surveys or plans you start yourself still work. Turn it on to rule the automation in or out " +
                "when something misbehaves.",
            style = MaterialTheme.typography.bodySmall,
        )
    }
}

/** Busy share of each channel measured in the survey; the current one highlighted. */
@Composable
private fun BusyBars(busy: List<ChanBusy>, current: Int) {
    if (busy.isEmpty()) return
    val top = (kotlin.math.ceil((busy.maxOf { it.busy }) / 10) * 10).coerceIn(20.0, 100.0)
    val accent = MaterialTheme.colorScheme.primary
    val muted = MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = 0.6f)
    val warn = Warn
    Column {
        Text("Channel busy (scale ${top.roundToInt()}%)", style = MaterialTheme.typography.labelSmall)
        Canvas(Modifier.fillMaxWidth().height(56.dp).padding(vertical = 4.dp)) {
            val bw = size.width / busy.size
            busy.forEachIndexed { i, b ->
                val h = (b.busy.coerceIn(0.0, top) / top * size.height).toFloat().coerceAtLeast(2f)
                val c = when { b.channel == current -> accent; b.busy >= 40 -> warn; else -> muted }
                drawRoundRect(c, topLeft = Offset(i * bw + 3f, size.height - h), size = Size(bw - 6f, h), cornerRadius = CornerRadius(3f, 3f))
            }
        }
        Row(Modifier.fillMaxWidth()) {
            busy.forEach { b -> Text(b.channel.toString(), Modifier.weight(1f), style = MaterialTheme.typography.labelSmall, maxLines = 1, textAlign = androidx.compose.ui.text.style.TextAlign.Center) }
        }
    }
}

private fun radioLabel(r: RadioView) = if (r.role == "mesh") "Backhaul" else bandName(r.band)

@Composable
private fun NodeRadiosCard(n: NodeRadios) {
    var open by rememberSaveable(n.node) { mutableStateOf(false) }
    Section {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(n.name, style = MaterialTheme.typography.titleMedium)
            if (!n.online) Pill("offline", Bad)
            n.radar.forEach { Pill("radar ch $it", Warn) }
        }
        if (n.radios.isEmpty()) Text("No radio data.", style = MaterialTheme.typography.bodySmall)
        n.radios.forEach { r ->
            Row(Modifier.fillMaxWidth().padding(vertical = 2.dp), verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(radioLabel(r), style = MaterialTheme.typography.bodyMedium)
                        if (r.dfs) Pill("DFS", Idle)
                        if (r.powerIgnored) Pill("power not honoured", Warn)
                    }
                    Text(
                        listOf(if (r.channel > 0) "ch ${r.channel}" else "", if (r.width > 0) "${r.width} MHz" else "",
                            if (r.txPower > 0) "${r.txPower.roundToInt()} dBm" + (if (r.powerCap > 0) " (capped" + (if (r.powerMax > 0) ", full ${r.powerMax})" else ")") else "") else "",
                            if (r.role == "mesh") "" else "${r.clients} client${if (r.clients == 1) "" else "s"}",
                            when { r.error.isNotBlank() -> "scan failed"; r.busy.isNotEmpty() || r.netsAll > 0 -> "${r.netsAll} networks nearby"; else -> "" },
                        ).filter { it.isNotBlank() }.joinToString(" · "),
                        style = MaterialTheme.typography.labelSmall,
                    )
                }
                AirBar(r.util, r.meshOther)
            }
        }
        val surveyed = n.radios.filter { it.busy.isNotEmpty() || it.nets.isNotEmpty() }
        if (surveyed.isNotEmpty()) {
            TextButton(onClick = { open = !open }) { Text(if (open) "Hide survey" else "Show survey") }
            if (open) surveyed.forEach { r ->
                HorizontalDivider()
                Text("${radioLabel(r)} survey", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 6.dp))
                BusyBars(r.busy, r.channel)
                if (r.nets.isEmpty()) Text("No other networks heard.", style = MaterialTheme.typography.bodySmall)
                r.nets.forEach { x ->
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f)) {
                            Text(x.ssid.ifBlank { "hidden" }, style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text("ch ${x.channel} · ${x.width} MHz", style = MaterialTheme.typography.labelSmall)
                        }
                        SignalBar(x.signal)
                        Text(" ${x.signal} dBm", style = MaterialTheme.typography.bodySmall)
                    }
                }
                if (r.netsAll > r.nets.size) Text("Showing the ${r.nets.size} strongest of ${r.netsAll}.", style = MaterialTheme.typography.labelSmall)
            }
        }
    }
}

@Composable
private fun SurveyCard(w: WifiView, vm: AppViewModel) {
    val sv = w.survey
    Section("Channel survey") {
        Text(
            "Each node in turn scans its client radios for a few seconds to see the networks around it and how busy each channel is. " +
                "Clients may notice a short pause." + if (w.settings.scanBackhaul) " The backhaul radio is included, which interrupts that node's mesh links briefly." else "",
            style = MaterialTheme.typography.bodySmall,
        )
        if (sv.running) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Pill("surveying", Info)
                Text("  ${if (sv.current.isNotBlank()) "Scanning ${sv.current}" else "Starting"} · ${sv.done} of ${sv.total} done", style = MaterialTheme.typography.bodySmall)
            }
            if (sv.failed.isNotEmpty()) Text("Skipped: ${sv.failed.joinToString()}", style = MaterialTheme.typography.labelSmall)
        } else {
            Text(if (sv.last.isNotBlank() && !sv.last.startsWith("0001")) "Last survey ${ago(sv.last)}." else "No survey yet.", style = MaterialTheme.typography.bodySmall)
        }
        Button(onClick = vm::surveyNow, enabled = !sv.running) { Text("Survey now") }
    }
}

private fun powerText(p: Int) = if (p > 0) "$p dBm" else "max"

private fun qualText(q: Quality): String {
    val parts = mutableListOf("${q.networks} network${if (q.networks == 1) "" else "s"}" + if (q.strong > 0) " (${q.strong} strong)" else "")
    if (q.busy > 0) parts += "${q.busy}% busy"
    if (q.shared > 0) parts += "${q.shared} node${if (q.shared == 1) "" else "s"} sharing"
    return parts.joinToString(" · ")
}

@Composable
private fun PlanCard(w: WifiView, vm: AppViewModel) {
    val p = w.plan ?: return
    var confirm by remember { mutableStateOf(false) }
    Section("Channel plan") {
        if (p.worth) Pill("improvement found", Warn)
        Text(p.summary, style = MaterialTheme.typography.bodyMedium)
        p.moves.forEach { m ->
            HorizontalDivider()
            if (m.kind == "power") {
                Text("${m.nodeName} ${bandName(m.band)} power: ${powerText(m.fromPower)} → ${powerText(m.toPower)}", style = MaterialTheme.typography.titleSmall)
                Text(m.reason, style = MaterialTheme.typography.bodySmall)
                return@forEach
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("${m.nodeName} ${bandName(m.band)}: ${if (m.from > 0) m.from.toString() else "auto"} → ${m.to}", style = MaterialTheme.typography.titleSmall)
                if (m.dfs) Pill("DFS", Idle)
            }
            Text("Now: ${qualText(m.before)}", style = MaterialTheme.typography.bodySmall)
            Text("After: ${qualText(m.after)}", style = MaterialTheme.typography.bodySmall)
        }
        if (p.moves.any { it.kind == "power" }) Text(
            "Lower power shrinks the overlap between close nodes, so clients let go of a far node sooner. It is never cut where a client with " +
                "no closer node would drop below a usable signal. Power changes are made live.",
            style = MaterialTheme.typography.labelSmall,
        )
        if (p.moves.any { it.dfs }) Text(
            "DFS channels are shared with radar. A radio moving onto one listens for about a minute before it transmits, and moves away by itself if " +
                "radar appears. Automatic nightly changes never pick them.",
            style = MaterialTheme.typography.labelSmall,
        )
        if (p.moves.isNotEmpty()) {
            Text("Moves to a non-DFS channel are announced to connected clients, which follow without dropping. Other moves restart that radio for a few seconds.",
                style = MaterialTheme.typography.labelSmall)
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Button(onClick = { confirm = true }) { Text("Apply plan") }
                OutlinedButton(onClick = vm::dismissPlan) { Text("Dismiss") }
            }
        }
    }
    if (confirm) Confirm("Apply radio plan", "Apply ${p.moves.size} radio change${if (p.moves.size == 1) "" else "s"} now?", "Apply",
        { confirm = false; vm.applyPlan() }, { confirm = false })
}

private fun algoName(r: String) = if (r == "batman_v") "BATMAN_V" else "BATMAN_IV"

/**
 * The mesh's routing algorithm: what each node runs, a switch in progress
 * (it undoes itself at its deadline), and each node's path to the uplink
 * now and under BATMAN_V.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun RoutingCard(rv: RoutingView, vm: AppViewModel) {
    var confirm by remember { mutableStateOf(false) }
    val other = if (rv.routing == "batman_v") "batman_iv" else "batman_v"
    val st = LocalStatus.current
    Section("Mesh routing") {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(algoName(rv.routing), style = MaterialTheme.typography.titleMedium)
            if (rv.trial != null) Pill("switching", st.warn)
        }
        Text(
            "BATMAN_IV picks paths by packet delivery, so a weak direct link that rarely loses packets can win over a much faster " +
                "two-hop path. BATMAN_V picks by estimated throughput. A switch is staged like a backhaul change, and the network " +
                "switches back on its own if any node that was online does not come back on the new algorithm within a few minutes.",
            style = MaterialTheme.typography.bodySmall,
        )
        FlowRow(Modifier.padding(vertical = 4.dp)) {
            rv.nodes.forEach { n ->
                val ok = n.running == algoName(rv.routing)
                Pill("${n.name}: ${n.running.ifBlank { if (n.online) "unknown" else "offline" }}",
                    if (!n.online) st.idle else if (ok) st.ok else st.warn)
            }
        }
        rv.trial?.let { t ->
            val left = runCatching { Duration.between(Instant.now(), Instant.parse(t.deadline)).seconds }.getOrDefault(0L).coerceAtLeast(0)
            Text(
                "Switching to ${algoName(t.to)}: waiting for ${t.expect.size} member(s). Automatic switch back to " +
                    "${algoName(t.from)} in ${fmtDur(left)} if they do not all report.",
                color = st.warn, style = MaterialTheme.typography.bodySmall,
            )
        }
        rv.last?.let { Text(it.detail, color = if (it.ok) st.ok else st.bad, style = MaterialTheme.typography.bodySmall) }
        rv.preview?.let { pv ->
            if (pv.note.isNotBlank()) {
                Text(pv.note, style = MaterialTheme.typography.bodySmall)
            } else if (pv.paths.isNotEmpty()) {
                Text(
                    if (rv.routing == "batman_v") "Paths to the uplink now, and what BATMAN_V picks."
                    else "Under BATMAN_V, ${pv.changes} of ${pv.paths.size} nodes would reach the uplink (${pv.uplinks.joinToString()}) another way.",
                    style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(top = 6.dp),
                )
                fun path(p: List<String>?, m: Double) =
                    if (p.isNullOrEmpty()) "-" else p.joinToString(" → ") + " (≈" + (if (m > 0) fmtMbps(m) else "?") + " Mb/s)"
                pv.paths.forEach { p ->
                    Column(Modifier.fillMaxWidth().padding(vertical = 4.dp)) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(p.node, style = MaterialTheme.typography.titleSmall)
                            if (p.changed) Pill("changes", st.info)
                        }
                        Text("now: " + path(p.now, p.nowMbps), style = MaterialTheme.typography.bodySmall)
                        Text("BATMAN_V: " + path(p.v, p.vMbps), style = MaterialTheme.typography.bodySmall)
                    }
                }
                Text(
                    "Estimates: the weakest link of each path, halved at every node that forwards. The real numbers come after the switch.",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }
        if (rv.trial == null) {
            Button(onClick = { confirm = true }, modifier = Modifier.padding(top = 6.dp)) {
                Text(if (other == "batman_v") "Switch to BATMAN_V (experimental)" else "Switch back to BATMAN_IV")
            }
        }
    }
    if (confirm) Confirm(
        "Switch mesh routing",
        if (other == "batman_v") "Switch the mesh to BATMAN_V (experimental)? Mesh-only nodes lose contact for a minute or two while the nodes " +
            "switch. If any node that is online now does not come back on BATMAN_V within a few minutes, the network switches back to BATMAN_IV by itself."
        else "Switch the mesh back to BATMAN_IV? Mesh-only nodes lose contact for a minute or two while the nodes switch.",
        "Switch", { confirm = false; vm.setRouting(other) }, { confirm = false },
    )
}

@Composable
private fun BackhaulCard(w: WifiView, vm: AppViewModel) {
    val b = w.backhaul ?: return
    var confirm by remember { mutableStateOf(false) }
    Section("Backhaul channel") {
        Text(b.summary, style = MaterialTheme.typography.bodyMedium)
        if (b.worth) Button(onClick = { confirm = true }) { Text("Move to channel ${b.best}") }
    }
    if (confirm) Confirm(
        "Move the backhaul",
        "Move the backhaul from channel ${b.current} to ${b.best}? This is a staged change: members move first, then the primary. The mesh is briefly interrupted.",
        "Move", { confirm = false; vm.applyBackhaul() }, { confirm = false },
    )
}

@Composable
fun OutcomePill(o: String) {
    val (label, color) = when (o) {
        "moved" -> "moved" to Ok
        "elsewhere" -> "moved elsewhere" to Ok
        "stayed" -> "ignored" to Warn
        "pending" -> "asked" to Info
        "observed" -> "would ask" to Idle
        "left" -> "disconnected" to Idle
        else -> o to Idle
    }
    Pill(label, color)
}

@Composable
private fun AttemptRow(a: SteerAttempt, fromName: String, toName: String, who: String?, onClick: (() -> Unit)? = null) {
    Row(Modifier.fillMaxWidth().padding(vertical = 3.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            if (who != null) {
                if (onClick != null) Text(who, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.primary,
                    modifier = Modifier.padding(vertical = 2.dp).then(Modifier.clip(RoundedCornerShape(4.dp))).clickableNoRipple(onClick))
                else Text(who, style = MaterialTheme.typography.bodySmall)
            }
            Text(
                if (a.kind == "band") "${bandName(a.fromBand)} → ${bandName(a.toBand)} on $fromName" else "$fromName → $toName",
                style = MaterialTheme.typography.bodySmall,
            )
            Text("${ago(a.at)} · ${a.signal} dBm → ≈ ${a.expected} dBm", style = MaterialTheme.typography.labelSmall)
        }
        OutcomePill(a.outcome)
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SteeringCard(w: WifiView, vm: AppViewModel) {
    val st = w.steering
    Section("Client steering") {
        Pill(when (w.mode) { "on" -> "On"; "off" -> "Off"; else -> "Observe only" }, if (w.mode == "on") Ok else Idle)
        Text(
            when (w.mode) {
                "observe" -> "Observe mode works out which clients it would ask to move, and records it, without asking them. It does ask sticky " +
                    "clients which nodes they can hear (an 802.11k measurement, which does not disturb them)."
                "on" -> "Sticky clients that support 802.11v are asked, politely, to move to a node they hear better. Nobody is disconnected; a " +
                    "client that ignores requests is left alone for a day."
                else -> "Steering is off." + if (w.roaming) "" else " Fast roaming (802.11k/v/r) is off too, and steering needs it."
            },
            style = MaterialTheme.typography.bodySmall,
        )
        FlowRow(horizontalArrangement = Arrangement.spacedBy(16.dp)) {
            Stat("Sticky now", st.sticky.toString())
            Stat(if (w.mode == "observe") "Would ask (24 h)" else "Asked (24 h)", (if (w.mode == "observe") st.observed else st.asked).toString())
            Stat("Moved", st.moved.toString())
            Stat("Ignored", st.stayed.toString())
        }
        if (w.recent.isEmpty()) Text("No decisions yet.", style = MaterialTheme.typography.bodySmall)
        w.recent.take(15).forEach { a ->
            AttemptRow(a, a.fromName, a.toName, a.name.ifBlank { a.mac }) { vm.showClient(a.mac) }
        }
    }
}

@Composable
private fun Stat(label: String, value: String) {
    Column {
        Text(label, style = MaterialTheme.typography.labelSmall)
        Text(value, style = MaterialTheme.typography.titleLarge)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun RadioSettingsCard(w: WifiView, vm: AppViewModel) {
    val s0 = w.settings
    var roaming by remember(w) { mutableStateOf(w.roaming) }
    var steer by remember(w) { mutableStateOf(s0.steer.ifBlank { "observe" }) }
    var band by remember(w) { mutableStateOf(s0.bandSteer) }
    var sticky by remember(w) { mutableStateOf((if (s0.stickyDbm == 0) -75 else s0.stickyDbm).toString()) }
    var nightly by remember(w) { mutableStateOf(s0.surveyAt.isNotBlank()) }
    var at by remember(w) { mutableStateOf(s0.surveyAt.ifBlank { "03:30" }) }
    var auto by remember(w) { mutableStateOf(s0.autoApply) }
    var scanBh by remember(w) { mutableStateOf(s0.scanBackhaul) }
    var power by remember(w) { mutableStateOf(s0.power != "off") }
    var resetConfirm by remember { mutableStateOf(false) }
    var picker by remember { mutableStateOf(false) }
    val tz = ZoneId.systemDefault().id
    Section("Settings") {
        SwitchRow("Fast roaming (802.11k/v/r)", "Clients learn the other nodes and move between them without re-authenticating. Steering and neighbour lists need it.", roaming) { roaming = it }
        Text("Client steering", style = MaterialTheme.typography.labelLarge)
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            listOf("off" to "Off", "observe" to "Observe", "on" to "On").forEach { (k, l) -> FilterChip(steer == k, { steer = k }, label = { Text(l) }) }
        }
        OutlinedTextField(sticky, { sticky = it.filter { c -> c.isDigit() || c == '-' }.take(4) }, label = { Text("Sticky below (dBm)") }, singleLine = true)
        SwitchRow("Band steering", "Also nudge strong 2.4 GHz clients that can use 5 GHz.", band) { band = it }
        SwitchRow("Nightly survey", if (nightly) "Every night at $at ($tz)" else "Off", nightly) { nightly = it }
        if (nightly) TextButton(onClick = { picker = true }) { Text("Change time ($at)") }
        SwitchRow("Apply clear improvements automatically", "Only after a nightly survey, and never onto a DFS channel.", auto) { auto = it }
        SwitchRow("Plan transmit power", "Surveys also propose lower power where nodes are close together.", power) { power = it }
        SwitchRow("Include the backhaul radio", "Needed for a backhaul channel suggestion. Interrupts each node's mesh links for a few seconds.", scanBh) { scanBh = it }
        Button(onClick = {
            val st = sticky.toIntOrNull() ?: -75
            vm.saveWifi(WifiSettingsRequest(steer = steer, bandSteer = band, stickyDbm = if (st == -75) 0 else st, surveyAt = if (nightly) at else "",
                tz = if (nightly) tz else "", autoApply = auto, scanBackhaul = scanBh, roaming = roaming, power = if (power) "" else "off"))
        }) { Text("Save") }
        OutlinedButton(onClick = { resetConfirm = true }) { Text("Reset power to maximum") }
    }
    if (resetConfirm) Confirm("Reset transmit power", "Return every client radio to full power?", "Reset", { resetConfirm = false; vm.resetPower() }, { resetConfirm = false })
    if (picker) {
        val parts = at.split(":")
        val tp = rememberTimePickerState(parts.getOrNull(0)?.toIntOrNull() ?: 3, parts.getOrNull(1)?.toIntOrNull() ?: 30)
        AlertDialog(
            onDismissRequest = { picker = false },
            title = { Text("Survey time") },
            text = { TimePicker(tp) },
            confirmButton = { TextButton(onClick = { at = "%02d:%02d".format(tp.hour, tp.minute); picker = false }) { Text("OK") } },
            dismissButton = { TextButton(onClick = { picker = false }) { Text("Cancel") } },
        )
    }
}

@Composable
private fun SwitchRow(label: String, help: String, value: Boolean, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text(label, style = MaterialTheme.typography.bodyMedium)
            Text(help, style = MaterialTheme.typography.labelSmall)
        }
        Switch(checked = value, onCheckedChange = onChange)
    }
}

// ------------------------------------------------------------------ client detail

@Composable
fun CapPills(c: io.github.jad3675.trellis.net.ClientCaps?) {
    if (c == null) return
    val gen = when { c.he -> "Wi-Fi 6"; c.vht -> "Wi-Fi 5"; c.ht -> "Wi-Fi 4"; else -> "" }
    if (gen.isNotBlank()) Pill(gen, Idle)
    if (c.streams > 0) Pill("${c.streams}×${c.streams}", Idle)
    if (c.nr || c.beacon) Pill("11k", Idle)
    if (c.btm) Pill("11v", Idle)
    if (c.ft) Pill("11r", Idle)
}

@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
fun ClientSheet(
    mac: String, d: ClientDetail?, hist: io.github.jad3675.trellis.net.DeviceDetail?, gone: Boolean,
    nodeName: (String) -> String, onClose: () -> Unit,
) {
    val sheet = rememberModalBottomSheetState(skipPartiallyExpanded = true)
    ModalBottomSheet(onDismissRequest = onClose, sheetState = sheet) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 4.dp)) {
            if (gone && hist != null) {
                // Not connected now: only its history.
                Text(hist.name.ifBlank { hist.mac }, style = MaterialTheme.typography.titleLarge)
                FlowRow {
                    Pill("not connected", Idle)
                    if (hist.ft) Pill("11r", Idle)
                }
                KeyValue("MAC", hist.mac, mono = true)
                KeyValue("Last seen", ago(hist.last) + if (hist.nodeName.isNotBlank()) " on ${hist.nodeName}" else "")
                DeviceHistSection(hist)
                TextButton(onClick = onClose) { Text("Close") }
                Spacer(Modifier.height(24.dp))
                return@Column
            }
            if (d == null) {
                Text("Loading $mac…", style = MaterialTheme.typography.bodyMedium); Spacer(Modifier.height(40.dp)); return@Column
            }
            val st = d.steer
            Text(d.hostname.ifBlank { d.mac }, style = MaterialTheme.typography.titleLarge)
            FlowRow {
                if (st.sticky) Pill("sticky", Warn)
                if (st.wontSteer) Pill("ignores steering", Idle)
                CapPills(d.caps)
            }
            Spacer(Modifier.height(6.dp))
            KeyValue("MAC", d.mac, mono = true)
            if (d.ip.isNotBlank()) KeyValue("IP", d.ip)
            if (d.nodeName.isNotBlank()) KeyValue("Connected to", if (d.wired) "${d.nodeName} · wired ${d.ifname}" else "${d.nodeName} · ${d.ssid} · ${bandName(d.band)}")
            if (!d.wired && d.signal != 0) KeyValue("Signal", "${d.signal} dBm")
            if (d.txRate > 0) KeyValue("PHY rate", "${d.txRate.roundToInt()} / ${d.rxRate.roundToInt()} Mb/s")
            if (d.airCost > 0) KeyValue("Airtime cost", "${d.airCost.roundToInt()} ms per MB")
            st.target?.let { t ->
                KeyValue("Better node", "${nodeName(t.node)} ${bandName(t.band)} at about ${t.signal} dBm" +
                    if (t.source == "report") " (as the client reports it)" else " (as that node hears it)")
            }
            if (!d.wired) KeyValue("Steering", if (st.steerable) "supports 802.11v · asked ${st.asked}, moved ${st.moved}" else "no 802.11v support")
            if (!d.wired) {
                Text("Signal", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 10.dp))
                SignalHistory(st.signals, nodeName)
            }
            if (st.attempts.isNotEmpty()) {
                Text("Steering", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 10.dp))
                st.attempts.take(20).forEach { a -> AttemptRow(a, nodeName(a.fromNode), nodeName(a.toNode), null) }
            }
            if (hist != null) {
                DeviceHistSection(hist)
            } else if (d.roamsLog.isNotEmpty()) {
                Text("Roams", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 10.dp))
                d.roamsLog.take(20).forEach { r ->
                    Text("${ago(r.at)}  ${r.fromName.ifBlank { r.from.take(8) }} → ${r.toName.ifBlank { r.to.take(8) }}", style = MaterialTheme.typography.bodySmall)
                }
            }
            TextButton(onClick = onClose) { Text("Close") }
            Spacer(Modifier.height(24.dp))
        }
    }
}

/** Signal over time; dashed lines mark a move to another node or band. */
@Composable
fun SignalHistory(samples: List<SignalSample>, nodeName: (String) -> String) {
    if (samples.size < 2) {
        Text("Signal history builds up while the client is connected (one point a minute).", style = MaterialTheme.typography.bodySmall); return
    }
    val times = samples.map { runCatching { Instant.parse(it.at).toEpochMilli() }.getOrDefault(0L) }
    val t0 = times.first(); val t1 = times.last().coerceAtLeast(t0 + 1)
    val line = Ok
    val grid = MaterialTheme.colorScheme.outlineVariant
    val mark = MaterialTheme.colorScheme.primary
    Canvas(Modifier.fillMaxWidth().height(110.dp)) {
        fun y(v: Int) = ((-30 - v.coerceIn(-95, -30)) / 65f) * size.height
        fun x(t: Long) = (t - t0).toFloat() / (t1 - t0) * size.width
        listOf(-40, -60, -75, -90).forEach { v -> drawLine(grid, Offset(0f, y(v)), Offset(size.width, y(v)), 1f) }
        samples.forEachIndexed { i, p ->
            if (i > 0 && (p.node != samples[i - 1].node || p.band != samples[i - 1].band)) {
                drawLine(mark, Offset(x(times[i]), 0f), Offset(x(times[i]), size.height), 2f, pathEffect = PathEffect.dashPathEffect(floatArrayOf(8f, 8f)))
            }
        }
        val path = Path()
        samples.forEachIndexed { i, p -> if (i == 0) path.moveTo(x(times[i]), y(p.signal)) else path.lineTo(x(times[i]), y(p.signal)) }
        drawPath(path, line, style = Stroke(width = 4f))
    }
    Row(Modifier.fillMaxWidth()) {
        Text("-40 … -90 dBm", style = MaterialTheme.typography.labelSmall, modifier = Modifier.weight(1f))
        Text("last ${java.time.Duration.ofMillis(t1 - t0).toMinutes()} min", style = MaterialTheme.typography.labelSmall)
    }
}

private fun Modifier.clickableNoRipple(onClick: () -> Unit): Modifier = this.clickable(onClick = onClick)
