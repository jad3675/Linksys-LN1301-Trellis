package io.github.jad3675.trellis.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.jad3675.trellis.net.DashboardView
import io.github.jad3675.trellis.net.NodeView
import kotlin.math.hypot
import kotlin.math.roundToInt

/** One mesh link, judged by its worse direction. */
/** [rate] is the rate while carrying traffic; [idle] when no direction carries any now. */
/** [tq] is 0 under BATMAN_V, which reports [throughput] (Mbit/s) instead. */
data class LinkPair(
    val a: String, val b: String, val tq: Int, val signal: Int, val rate: Double?, val idle: Boolean = false,
    val throughput: Double = 0.0,
    /** No route goes over it in either direction. */
    val unused: Boolean = false,
) {
    val score get() = linkScore(tq, throughput)
    val quality get() = linkQual(tq, throughput).ifBlank { "?" }
}

fun linkPairs(v: DashboardView): List<LinkPair> {
    val dirs = mutableMapOf<Pair<String, String>, MutableList<io.github.jad3675.trellis.net.NeighborView>>()
    for (n in v.nodes) for (x in n.neighbors) {
        if (x.node.isBlank() || x.node == n.id) continue
        val key = if (n.id < x.node) n.id to x.node else x.node to n.id
        dirs.getOrPut(key) { mutableListOf() } += x
    }
    return dirs.map { (k, d) ->
        LinkPair(k.first, k.second, d.filter { it.tq > 0 }.minOfOrNull { it.tq } ?: 0, d.minOf { it.signal },
            d.filter { it.txRate > 0 }.minOfOrNull { it.txRate }, d.all { it.idle },
            d.filter { it.throughput > 0 }.minOfOrNull { it.throughput } ?: 0.0, d.all { it.unused })
    }
}

fun liveClientCount(n: NodeView) = n.report?.status?.clients?.count { !it.idle } ?: 0

private data class Placed(val node: NodeView, val x: Float, val y: Float)

/**
 * Nodes layered by mesh hops from the wired network (or the primary),
 * mesh links coloured by quality and thickened by PHY rate, dashed lines
 * to the upstream LAN. Tap a node to select it.
 */
@Composable
fun TopologyMap(v: DashboardView, selected: String?, onSelect: (String?) -> Unit) {
    val pairs = linkPairs(v)
    val adj = mutableMapOf<String, MutableList<String>>()
    for (p in pairs) { adj.getOrPut(p.a) { mutableListOf() } += p.b; adj.getOrPut(p.b) { mutableListOf() } += p.a }
    val wired = v.nodes.filter { it.online && it.report?.status?.wired?.isNotEmpty() == true }
    val roots = wired.ifEmpty { v.nodes.filter { it.primary } }
    val depth = mutableMapOf<String, Int>()
    var queue = roots.map { it.id }
    queue.forEach { depth[it] = 0 }
    while (queue.isNotEmpty()) {
        val next = mutableListOf<String>()
        for (id in queue) for (o in adj[id].orEmpty()) if (o !in depth) { depth[o] = depth[id]!! + 1; next += o }
        queue = next
    }
    val maxD = depth.values.maxOrNull() ?: 0
    v.nodes.forEach { if (it.id !in depth) depth[it.id] = maxD + 1 }
    val layers = v.nodes.groupBy { depth[it.id]!! }.toSortedMap()
    val nLayers = (layers.keys.maxOrNull() ?: 0) + 1

    val measurer = rememberTextMeasurer()
    val text = MaterialTheme.colorScheme.onSurface
    val muted = MaterialTheme.colorScheme.onSurfaceVariant
    val panel = MaterialTheme.colorScheme.surface
    val accent = MaterialTheme.colorScheme.primary
    val status = LocalStatus.current
    // Heights in units of the map's width: room for the upstream box, one
    // band per layer, a margin for the bottom names.
    val topPad = if (wired.isNotEmpty()) 0.17f else 0.04f
    val units = topPad + 0.34f * nLayers
    val ratio = 1f / units

    fun layout(size: Size): List<Placed> {
        val gap = size.height * 0.34f / units
        val top = size.height * topPad / units
        return layers.flatMap { (d, list) ->
            list.sortedBy { it.name }.mapIndexed { i, n -> Placed(n, size.width * (i + 1) / (list.size + 1), top + gap * (d + 0.45f)) }
        }
    }

    Canvas(
        Modifier.fillMaxWidth().aspectRatio(ratio.coerceIn(0.9f, 2.6f))
            .pointerInput(v, selected) {
                detectTapGestures { tap ->
                    val hit = layout(Size(size.width.toFloat(), size.height.toFloat()))
                        .minByOrNull { hypot(it.x - tap.x, it.y - tap.y) }
                        ?.takeIf { hypot(it.x - tap.x, it.y - tap.y) < 36.dp.toPx() }
                    onSelect(hit?.node?.id?.takeIf { it != selected })
                }
            },
    ) {
        val placed = layout(size)
        val pos = placed.associateBy { it.node.id }
        val r = 20.dp.toPx()
        if (wired.isNotEmpty()) {
            val up = measurer.measure("Upstream LAN", TextStyle(fontSize = 11.sp, color = muted))
            val ux = size.width / 2
            val boxW = up.size.width + 24.dp.toPx()
            val boxH = up.size.height + 12.dp.toPx()
            drawRoundRect(muted.copy(alpha = 0.35f), Offset(ux - boxW / 2, 4.dp.toPx()), Size(boxW, boxH),
                androidx.compose.ui.geometry.CornerRadius(6.dp.toPx()), style = Stroke(1.dp.toPx()))
            drawText(up, topLeft = Offset(ux - up.size.width / 2, 4.dp.toPx() + 6.dp.toPx()))
            for (w in wired) pos[w.id]?.let {
                drawLine(muted.copy(alpha = 0.5f), Offset(ux, 4.dp.toPx() + boxH), Offset(it.x, it.y - r), 2.dp.toPx(),
                    pathEffect = PathEffect.dashPathEffect(floatArrayOf(14f, 10f)))
            }
        }
        for (p in pairs) {
            val a = pos[p.a] ?: continue
            val b = pos[p.b] ?: continue
            if (p.unused) { // the mesh routes around it: faint and dotted
                drawLine(linkColor(p.tq, p.throughput, status).copy(alpha = 0.5f), Offset(a.x, a.y), Offset(b.x, b.y), 1.5.dp.toPx(),
                    pathEffect = PathEffect.dashPathEffect(floatArrayOf(4f, 8f)))
                continue
            }
            val width = ((p.rate ?: 400.0) / 200).toFloat().coerceIn(2f, 7f).dp.toPx()
            drawLine(linkColor(p.tq, p.throughput, status).copy(alpha = if (p.idle) 0.55f else 1f), Offset(a.x, a.y), Offset(b.x, b.y), width)
        }
        // Labels after all lines so none is drawn over. Each slides along
        // its link until it clears the nodes and the labels already placed;
        // on a narrow phone, links into one node otherwise stack them.
        val taken = mutableListOf<androidx.compose.ui.geometry.Rect>()
        for (pl in placed) {
            taken += androidx.compose.ui.geometry.Rect(Offset(pl.x, pl.y), r + 4.dp.toPx())
            val nm = measurer.measure(pl.node.name, TextStyle(fontSize = 12.sp))
            taken += androidx.compose.ui.geometry.Rect(
                pl.x - nm.size.width / 2 - 2.dp.toPx(), pl.y + r + 2.dp.toPx(),
                pl.x + nm.size.width / 2 + 2.dp.toPx(), pl.y + r + 6.dp.toPx() + nm.size.height,
            )
        }
        for (p in pairs) {
            val a = pos[p.a] ?: continue
            val b = pos[p.b] ?: continue
            if (p.unused) continue // no label: it carries nothing
            val (u, d) = if (a.y <= b.y) a to b else b to a
            val style = TextStyle(fontSize = 9.sp, color = muted)
            val full = listOfNotNull(
                p.quality + if (p.signal != 0) " · ${p.signal} dBm" else "",
                p.rate?.let { (if (p.idle) "idle · " else "") + "${it.roundToInt()} Mb/s" } ?: if (p.idle) "idle" else null,
            ).map { measurer.measure(it, style) }
            val compact = listOf(measurer.measure(p.quality, style))
            fun rectAt(lines: List<androidx.compose.ui.text.TextLayoutResult>, t: Float): androidx.compose.ui.geometry.Rect {
                val bw = lines.maxOf { it.size.width } + 8.dp.toPx()
                val bh = lines.sumOf { it.size.height } + 4.dp.toPx()
                val mx = u.x + (d.x - u.x) * t
                val my = u.y + (d.y - u.y) * t
                return androidx.compose.ui.geometry.Rect(mx - bw / 2, my - bh / 2, mx + bw / 2, my + bh / 2)
            }
            val ts = listOf(0.5f, 0.38f, 0.62f, 0.28f, 0.72f)
            // Full figures where they fit; just the quality where they don't
            // (the Nodes tab has the rest).
            val (lines, box) = listOf(full, compact).firstNotNullOfOrNull { ls ->
                ts.map { rectAt(ls, it) }.firstOrNull { c -> taken.none { it.overlaps(c) } }?.let { ls to it }
            } ?: (compact to rectAt(compact, 0.5f))
            taken += box
            drawRoundRect(panel, box.topLeft, box.size, androidx.compose.ui.geometry.CornerRadius(4.dp.toPx()))
            var y = box.top + 2.dp.toPx()
            for (l in lines) {
                drawText(l, topLeft = Offset(box.center.x - l.size.width / 2, y))
                y += l.size.height
            }
        }
        for (pl in placed) {
            val n = pl.node
            val c = Offset(pl.x, pl.y)
            if (n.primary) drawCircle(accent, r + 6.dp.toPx(), c, style = Stroke(1.5.dp.toPx(), pathEffect = PathEffect.dashPathEffect(floatArrayOf(8f, 8f))))
            drawCircle(panel, r, c)
            drawCircle(if (n.online) status.ok else status.bad, r, c, style = Stroke((if (n.id == selected) 5 else 3).dp.toPx()))
            val cnt = measurer.measure(liveClientCount(n).toString(), TextStyle(fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = text))
            drawText(cnt, topLeft = Offset(c.x - cnt.size.width / 2, c.y - cnt.size.height / 2))
            val name = measurer.measure(n.name, TextStyle(fontSize = 12.sp, color = text))
            drawText(name, topLeft = Offset(c.x - name.size.width / 2, c.y + r + 4.dp.toPx()))
        }
    }
}
