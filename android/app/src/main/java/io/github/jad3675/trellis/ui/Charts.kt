package io.github.jad3675.trellis.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.jad3675.trellis.net.Metrics
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import kotlin.math.abs
import kotlin.math.ceil
import kotlin.math.floor
import kotlin.math.log10
import kotlin.math.pow
import kotlin.math.roundToInt


data class Series(val name: String, val pts: List<Double?>, val color: Color? = null)

// ------------------------------------------------------------------ formatting

fun fmtBps(v: Double?): String {
    if (v == null || v.isNaN()) return "-"
    val units = listOf("b/s", "kb/s", "Mb/s", "Gb/s")
    var x = v
    var i = 0
    while (abs(x) >= 1000 && i < units.size - 1) { x /= 1000; i++ }
    return if (abs(x) < 10 && i > 0) "%.1f %s".format(x, units[i]) else "${x.roundToInt()} ${units[i]}"
}

fun fmtBytes(b: Long): String {
    if (b <= 0) return "0 B"
    val units = listOf("B", "KB", "MB", "GB", "TB")
    var x = b.toDouble()
    var i = 0
    while (x >= 1024 && i < units.size - 1) { x /= 1024; i++ }
    return if (x < 10 && i > 0) "%.1f %s".format(x, units[i]) else "${x.roundToInt()} ${units[i]}"
}

fun fmtSpeed(mbit: Int) = when {
    mbit <= 0 -> ""
    mbit >= 1000 -> "${mbit / 1000} Gb/s"
    else -> "$mbit Mb/s"
}

fun fmtDur(s: Long): String = if (s < 60) "${s}s" else uptime(s)

fun fmtAgoMs(ms: Long): String {
    val s = ms / 1000
    return if (s < 5400) "${maxOf(1, s / 60)}m" else "${s / 3600}h"
}

fun bandName(b: String) = when (b) { "2g" -> "2.4 GHz"; "5g" -> "5 GHz"; else -> b }

fun tqColor(tq: Int, c: StatusColors) = when { tq >= 200 -> c.ok; tq >= 150 -> c.warn; tq > 0 -> c.bad; else -> c.idle }

// A mesh link's quality: delivery (TQ) under BATMAN_IV, estimated throughput
// under BATMAN_V, which has no TQ. linkScore is 0..1 for bars and ordering.
fun linkScore(tq: Int, throughput: Double): Double = when {
    tq > 0 -> tq / 255.0
    throughput > 0 -> minOf(1.0, throughput / 600)
    else -> 0.0
}
fun linkQual(tq: Int, throughput: Double): String = when {
    tq > 0 -> "${tq * 100 / 255}%"
    throughput > 0 -> "≈${fmtMbps(throughput)} Mb/s"
    else -> ""
}
fun linkColor(tq: Int, throughput: Double, c: StatusColors) = when {
    tq > 0 -> tqColor(tq, c)
    throughput >= 300 -> c.ok
    throughput >= 80 -> c.warn
    throughput > 0 -> c.bad
    else -> c.idle
}
fun fmtMbps(v: Double) = if (v >= 100) v.roundToInt().toString() else "%.1f".format(v)
fun sigColor(dbm: Int, c: StatusColors) = when { dbm == 0 -> c.idle; dbm >= -60 -> c.ok; dbm >= -72 -> c.warn; else -> c.bad }

@Composable
fun SignalBar(dbm: Int, modifier: Modifier = Modifier) {
    val pct = if (dbm == 0) 0f else ((dbm + 95) / 55f).coerceIn(0.05f, 1f)
    Box(modifier.size(46.dp, 6.dp).background(MaterialTheme.colorScheme.outlineVariant, RoundedCornerShape(3.dp))) {
        Box(Modifier.fillMaxWidth(pct).height(6.dp).background(sigColor(dbm, LocalStatus.current), RoundedCornerShape(3.dp)))
    }
}

private val hhmm = DateTimeFormatter.ofPattern("HH:mm")
private val hhmmss = DateTimeFormatter.ofPattern("HH:mm:ss")
private fun clock(epoch: Long, f: DateTimeFormatter) = Instant.ofEpochSecond(epoch).atZone(ZoneId.systemDefault()).format(f)

private fun niceStep(range: Double): Double {
    val raw = range / 4
    val mag = 10.0.pow(floor(log10(if (raw > 0) raw else 1.0)))
    for (m in listOf(1.0, 2.0, 2.5, 5.0, 10.0)) if (m * mag >= raw) return m * mag
    return 10 * mag
}

// ------------------------------------------------------------------ chart

/**
 * Time series sharing one axis, drawn natively. Gaps (null) break lines.
 * Touch or drag across the chart to read the values at that time.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun LineChart(
    title: String,
    start: Long,
    step: Int,
    series: List<Series>,
    fmt: (Double) -> String,
    min: Double? = null,
    max: Double? = null,
    clamp: Boolean = false,
    marks: List<ChartMark> = emptyList(),
) {
    val n = series.maxOfOrNull { it.pts.size } ?: 0
    var lo = Double.POSITIVE_INFINITY
    var hi = Double.NEGATIVE_INFINITY
    for (s in series) for (v in s.pts) if (v != null) { lo = minOf(lo, v); hi = maxOf(hi, v) }
    if (lo == Double.POSITIVE_INFINITY) { lo = 0.0; hi = 1.0 }
    if (min != null) lo = minOf(lo, min)
    if (max != null) hi = maxOf(hi, max)
    if (hi == lo) hi = lo + 1
    val st = niceStep(hi - lo)
    lo = floor(lo / st) * st
    hi = ceil(hi / st) * st
    if (clamp) { if (min != null) lo = maxOf(lo, min); if (max != null) hi = minOf(hi, max) }

    val palette = LocalStatus.current.palette
    val colors = series.mapIndexed { i, s -> s.color ?: palette[i % palette.size] }
    val measurer = rememberTextMeasurer()
    val axisColor = MaterialTheme.colorScheme.onSurfaceVariant
    val gridColor = MaterialTheme.colorScheme.outlineVariant
    val markColor = Warn
    val axisStyle = TextStyle(fontSize = 9.sp, color = axisColor)
    var sel by remember(start, n) { mutableStateOf<Int?>(null) }

    Section(title) {
        Canvas(
            Modifier.fillMaxWidth().height(170.dp)
                .pointerInput(n) {
                    val left = 46.dp.toPx()
                    fun idx(x: Float) = (((x - left) / (size.width - left)) * (n - 1)).roundToInt().coerceIn(0, maxOf(0, n - 1))
                    detectTapGestures { sel = idx(it.x) }
                }
                .pointerInput(n) {
                    val left = 46.dp.toPx()
                    fun idx(x: Float) = (((x - left) / (size.width - left)) * (n - 1)).roundToInt().coerceIn(0, maxOf(0, n - 1))
                    detectHorizontalDragGestures(onDragEnd = {}) { change, _ -> sel = idx(change.position.x) }
                },
        ) {
            val l = 46.dp.toPx()
            val r = 4.dp.toPx()
            val t = 6.dp.toPx()
            val b = 16.dp.toPx()
            val w = size.width - l - r
            val h = size.height - t - b
            fun x(i: Int) = l + if (n > 1) w * i / (n - 1) else 0f
            fun y(v: Double) = t + (h * (1 - (v - lo) / (hi - lo))).toFloat()
            var v = lo
            while (v <= hi + st / 2) {
                drawLine(gridColor, Offset(l, y(v)), Offset(size.width - r, y(v)), 1f)
                val lab = measurer.measure(fmt(v), axisStyle)
                drawText(lab, topLeft = Offset(l - lab.size.width - 4.dp.toPx(), y(v) - lab.size.height / 2))
                v += st
            }
            val span = n.toLong() * step
            val every = if (span <= 3600) 900L else 4 * 3600L
            var tt = ceil(start / every.toDouble()).toLong() * every
            while (tt < start + span) {
                val i = ((tt - start) / step).toInt()
                val lab = measurer.measure(clock(tt, hhmm), axisStyle)
                drawText(lab, topLeft = Offset(x(i) - lab.size.width / 2, size.height - lab.size.height))
                tt += every
            }
            for (mk in marks) {
                val fi = (mk.t - start).toDouble() / step
                if (fi < 0 || fi > n - 1) continue
                val mx = l + if (n > 1) (w * fi / (n - 1)).toFloat() else 0f
                drawLine(markColor, Offset(mx, t), Offset(mx, t + h), 1.5f, pathEffect = PathEffect.dashPathEffect(floatArrayOf(10f, 6f)))
                val lab = measurer.measure(mk.short, TextStyle(fontSize = 9.sp, color = markColor))
                drawText(lab, topLeft = Offset(mx + 3.dp.toPx(), t))
            }
            series.forEachIndexed { k, s ->
                val path = Path()
                var pen = false
                s.pts.forEachIndexed { i, pv ->
                    if (pv == null) { pen = false; return@forEachIndexed }
                    if (pen) path.lineTo(x(i), y(pv)) else path.moveTo(x(i), y(pv))
                    pen = true
                }
                drawPath(path, colors[k], style = Stroke(width = 1.6.dp.toPx()))
            }
            sel?.let { i ->
                drawLine(axisColor, Offset(x(i), t), Offset(x(i), t + h), 1f, pathEffect = PathEffect.dashPathEffect(floatArrayOf(6f, 6f)))
            }
        }
        val i = sel
        if (i != null && n > 0) {
            Text(clock(start + i.toLong() * step, hhmmss), style = MaterialTheme.typography.labelSmall, color = axisColor)
        }
        FlowRow(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            series.forEachIndexed { k, s ->
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Box(Modifier.size(9.dp).background(colors[k], RoundedCornerShape(2.dp)))
                    val value = if (i != null) s.pts.getOrNull(i)?.let { ": " + fmt(it) } ?: ": n/a" else ""
                    Text(" ${s.name}$value", style = MaterialTheme.typography.labelSmall)
                }
            }
        }
    }
}

private fun sum(list: List<List<Double?>>): List<Double?> {
    if (list.isEmpty()) return emptyList()
    return List(list.maxOf { it.size }) { i ->
        var t: Double? = null
        for (l in list) l.getOrNull(i)?.let { t = (t ?: 0.0) + it }
        t
    }
}

/** The standard chart set for a node's history; mirrors the web UI. */
@Composable
fun MetricsCharts(m: Metrics, macNames: Map<String, String>, routingV: Boolean = false, marks: List<ChartMark> = emptyList()) {
    val s = m.series
    fun pick(re: Regex) = s.keys.filter { re.matches(it) }.sorted()
    var any = false
    if (s["clients"] != null) {
        any = true
        val bands = pick(Regex("clients\\.(2g|5g|6g)")).map { it.substringAfter('.') }
        LineChart("Clients", m.start, m.step,
            listOf(Series("Wi-Fi", s["clients"]!!)) + bands.map { Series(bandName(it), s["clients.$it"]!!) } +
                listOfNotNull(s["clients.wired"]?.let { Series("Wired", it) }),
            { it.roundToInt().toString() }, min = 0.0)
    }
    val down = pick(Regex("ap\\..*\\.tx")); val up = pick(Regex("ap\\..*\\.rx"))
    if (down.isNotEmpty()) {
        any = true
        LineChart("Client traffic", m.start, m.step,
            listOf(Series("Download", sum(down.map { s[it]!! })), Series("Upload", sum(up.map { s[it]!! }))), ::fmtBps, min = 0.0)
    }
    val bh = mutableListOf<Series>()
    s["mesh.tx"]?.let { bh += Series("Mesh out", it) }; s["mesh.rx"]?.let { bh += Series("Mesh in", it) }
    s["wired.tx"]?.let { bh += Series("Wired out", it) }; s["wired.rx"]?.let { bh += Series("Wired in", it) }
    if (bh.isNotEmpty()) { any = true; LineChart("Backhaul and wired", m.start, m.step, bh, ::fmtBps, min = 0.0, marks = marks) }
    if (s["cpu"] != null || s["mem"] != null) {
        any = true
        LineChart("CPU and memory", m.start, m.step,
            listOfNotNull(s["cpu"]?.let { Series("CPU", it) }, s["mem"]?.let { Series("Memory", it) }),
            { "${it.roundToInt()}%" }, min = 0.0, max = 100.0, clamp = true)
    }
    val links = pick(Regex("link\\..*")).map { it.removePrefix("link.").substringBeforeLast('.') }.distinct().sorted()
    if (links.isNotEmpty()) {
        any = true
        fun name(mac: String) = macNames[mac] ?: mac
        // Only charts with something to draw: BATMAN_V reports no TQ, so a
        // window entirely under V has no TQ chart rather than an empty one.
        fun has(list: List<Series>) = list.any { sr -> sr.pts.any { it != null } }
        // Link quality is what the routing algorithm measures; the current
        // algorithm's chart comes first, and a window spanning a switch
        // shows both, each where it has data.
        val tq = links.mapNotNull { l -> s["link.$l.tq"]?.let { pts -> Series(name(l), pts.map { v -> v?.let { it / 255 * 100 } }) } }
        val tput = links.mapNotNull { l -> s["link.$l.tput"]?.let { Series(name(l), it) } }
        @Composable fun tqChart() { if (has(tq)) LineChart("Mesh link quality: TQ (BATMAN_IV)", m.start, m.step, tq, { "${it.roundToInt()}%" }, min = 0.0, max = 100.0, clamp = true, marks = marks) }
        @Composable fun tputChart() { if (has(tput)) LineChart("Mesh link quality: estimated throughput (BATMAN_V)", m.start, m.step, tput, { "${it.roundToInt()} Mb/s" }, min = 0.0, marks = marks) }
        if (routingV) { tputChart(); tqChart() } else { tqChart(); tputChart() }
        val sig = links.mapNotNull { l -> s["link.$l.signal"]?.let { Series(name(l), it) } }
        if (has(sig)) LineChart("Mesh link signal", m.start, m.step, sig, { "${it.roundToInt()} dBm" }, marks = marks)
        val rate = links.mapNotNull { l -> s["link.$l.rate"]?.let { Series(name(l), it) } }
        if (has(rate)) LineChart("Mesh link PHY rate (while carrying traffic)", m.start, m.step, rate, { "${it.roundToInt()} Mb/s" }, min = 0.0, marks = marks)
    }
    if (!any) Text("No history yet. Samples are taken every 10 seconds.", modifier = Modifier.padding(8.dp))
}

/**
 * A mesh link's rate is the one it last ran at while carrying data; idle
 * links say so, and how long ago that was.
 */
fun linkRateText(rate: Double, idle: Boolean, age: Long): String {
    val r = if (rate > 0) "${rate.roundToInt()} Mb/s" else ""
    return when {
        !idle -> r
        r.isBlank() -> "idle"
        age > 120 -> "idle · $r, ${fmtDur(age)} ago"
        else -> "idle · $r"
    }
}

/** A moment marked on a chart: a routing switch. [t] is Unix seconds. */
data class ChartMark(val t: Long, val short: String, val label: String = short)

/** Routing switches from the event list, for the mesh charts. */
fun routingMarks(events: List<io.github.jad3675.trellis.net.Event>?): List<ChartMark> =
    events.orEmpty().filter { it.kind == "routing_changed" || it.kind == "routing_rolled_back" }.mapNotNull { e ->
        val at = parseInstant(e.at) ?: return@mapNotNull null
        val d = e.detail.lowercase()
        val short = when {
            e.kind == "routing_rolled_back" -> "rolled back"
            "batman_v" in d -> "to BATMAN_V"
            "batman_iv" in d -> "to BATMAN_IV"
            else -> "routing"
        }
        ChartMark(at.epochSecond, short, e.detail)
    }
