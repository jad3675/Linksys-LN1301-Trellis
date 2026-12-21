package io.github.jad3675.trellis.ui

import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import java.time.format.DateTimeFormatter
import java.time.ZonedDateTime
import java.time.ZoneId
import java.time.OffsetDateTime
import java.time.Instant
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.material3.rememberTimePickerState
import androidx.compose.material3.TimePicker
import androidx.compose.material3.RadioButton
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import io.github.jad3675.trellis.net.DashboardView
import io.github.jad3675.trellis.net.Snmp
import io.github.jad3675.trellis.net.TrapTarget
import io.github.jad3675.trellis.net.UpgradeStatus

@Composable
private fun Switched(label: String, value: Boolean, onChange: (Boolean) -> Unit) {
    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
        Text(label, Modifier.weight(1f))
        Switch(checked = value, onCheckedChange = onChange)
    }
}

// ------------------------------------------------------------------ snmp

@Composable
fun SnmpTab(view: DashboardView, trapTest: String?, vm: AppViewModel) {
    val c = view.cluster.snmp
    val v = view.cluster.version
    val configured = c.user.isNotBlank()
    var enabled by remember(v) { mutableStateOf(c.enabled) }
    var location by remember(v) { mutableStateOf(c.location) }
    var contact by remember(v) { mutableStateOf(c.contact) }
    var user by remember(v) { mutableStateOf(c.user.ifBlank { "trellis" }) }
    var auth by remember(v) { mutableStateOf("") }
    var priv by remember(v) { mutableStateOf("") }
    var v2c by remember(v) { mutableStateOf(c.v2c) }
    var community by remember(v) { mutableStateOf("") }
    var sources by remember(v) { mutableStateOf(c.sources.joinToString("\n")) }
    var minTq by remember(v) { mutableStateOf(if (c.minTq > 0) c.minTq.toString() else "") }
    var minSig by remember(v) { mutableStateOf(if (c.minSignal < 0) c.minSignal.toString() else "") }
    val traps = remember(v) { mutableStateListOf(*c.traps.toTypedArray()) }
    val keep = if (configured) "blank keeps the current one" else "8 to 64 characters"

    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp)) {
        Section("SNMP agent") {
            Text(
                "Every node runs an agent with the standard MIBs plus TRELLIS-MIB (radios, mesh links, clients and, on " +
                    "the primary, every node). Poll each node at its own address.",
                style = MaterialTheme.typography.bodySmall,
            )
            Switched("Enable SNMP on all nodes", enabled) { enabled = it }
            Field("Location", location, { location = it.take(64) })
            Field("Contact", contact, { contact = it.take(64) })
        }
        Section("SNMPv3 (authPriv, SHA-256 / AES-128)") {
            Field("User", user, { user = it.take(32) })
            Field("Authentication passphrase", auth, { auth = it }, secret = true, supporting = keep)
            Field("Privacy passphrase", priv, { priv = it }, secret = true, supporting = keep)
        }
        Section("v2c (optional, read-only)") {
            Switched("Allow v2c polling", v2c) { v2c = it }
            Text("Communities travel in clear text; only the sources below may use it. Also used for v2c traps.", style = MaterialTheme.typography.bodySmall)
            Field("Community", community, { community = it }, secret = true, supporting = if (configured) "blank keeps the current one" else "not \"public\"")
            Field("Allowed sources, one per line", sources, { sources = it }, singleLine = false, supporting = "Address or prefix, e.g. 192.168.1.10 or 10.0.0.0/24")
        }
        Section("Traps") {
            Text("Sent by the primary for node down/up, backhaul degraded/recovered, joins, removals and primary changes.", style = MaterialTheme.typography.bodySmall)
            traps.forEachIndexed { i, t ->
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                    Field("Receiver", t.host, { traps[i] = t.copy(host = it.trim()) }, modifier = Modifier.weight(1f))
                    Field("Port", t.port.toString(), { traps[i] = t.copy(port = it.filter(Char::isDigit).take(5).toIntOrNull() ?: 162) },
                        number = true, modifier = Modifier.weight(0.45f))
                }
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Picker("Version", t.version, listOf("v3" to "SNMPv3", "v2c" to "v2c"), { traps[i] = t.copy(version = it) }, modifier = Modifier.weight(1f))
                    TextButton(onClick = { traps.removeAt(i) }) { Text("Remove", color = Bad) }
                }
            }
            OutlinedButton(onClick = { traps.add(TrapTarget()) }, enabled = traps.size < 4) { Text("Add receiver") }
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Field("Degraded below TQ (0-255)", minTq, { minTq = it.filter(Char::isDigit).take(3) }, number = true, supporting = "default 150", modifier = Modifier.weight(1f))
                Field("or signal (dBm)", minSig, { minSig = it.filter { ch -> ch.isDigit() || ch == '-' }.take(4) }, supporting = "default -80", modifier = Modifier.weight(1f))
            }
            Text("A link must stay below a threshold for 90 seconds to count.", style = MaterialTheme.typography.bodySmall)
            if (c.engineId.isNotBlank()) {
                Text("v3 trap engine ID", style = MaterialTheme.typography.labelMedium)
                Text("0x${c.engineId}", fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall)
                Text("snmptrapd.conf:", style = MaterialTheme.typography.labelMedium)
                Text(
                    "createUser -e 0x${c.engineId} ${c.user.ifBlank { "<user>" }} SHA-256 <auth> AES <priv>\nauthUser log,execute ${c.user.ifBlank { "<user>" }} priv",
                    fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall,
                )
            }
        }
        trapTest?.let { Text(it, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(8.dp)) }
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.padding(vertical = 8.dp)) {
            Button(onClick = {
                vm.saveSnmp(
                    Snmp(
                        enabled = enabled, location = location.trim(), contact = contact.trim(), user = user.trim(),
                        authPass = auth, privPass = priv, v2c = v2c, community = community,
                        sources = sources.lines().map { it.trim() }.filter { it.isNotEmpty() },
                        traps = traps.filter { it.host.isNotBlank() },
                        minTq = minTq.toIntOrNull() ?: 0, minSignal = minSig.toIntOrNull() ?: 0,
                    ),
                )
            }) { Text("Save") }
            OutlinedButton(onClick = { vm.sendTestTrap() }, enabled = c.enabled && c.traps.isNotEmpty()) { Text("Send test trap") }
        }
    }
}

// ------------------------------------------------------------------ firmware

@Composable
private fun stateColor(s: String) = when (s) {
    "done" -> Ok
    "failed" -> Bad
    "skipped" -> Warn
    "queued", "cancelled" -> Idle
    else -> Info
}

@Composable
fun FirmwareTab(view: DashboardView, state: UiState, vm: AppViewModel) {
    val f: UpgradeStatus? = state.firmware
    val pick = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri -> uri?.let(vm::uploadFirmware) }
    var confirm by remember { mutableStateOf(false) }

    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp)) {
        if (state.primaryAway) {
            Section("The primary is installing the new firmware") {
                Text("It reboots on its own and is back in a few minutes. This screen reconnects by itself.")
                LinearProgressIndicator(Modifier.fillMaxWidth().padding(top = 8.dp))
            }
        }
        Section("Installed") {
            view.nodes.forEach { n ->
                val rep = n.report
                Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(vertical = 3.dp)) {
                    Column(Modifier.weight(1f)) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(n.name)
                            if (n.primary) Pill("primary", MaterialTheme.colorScheme.primary)
                            if (!n.online) Pill("offline", Bad)
                        }
                        Text(rep?.status?.release.orEmpty(), style = MaterialTheme.typography.labelSmall)
                    }
                    Text(rep?.firmware?.ifBlank { "unknown" } ?: "unknown", fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall)
                }
            }
            Text("Nodes on 0.2.0 or older show \"unknown\" and must be upgraded once by hand.", style = MaterialTheme.typography.bodySmall)
        }
        val sched = f?.scheduledAt?.let(::parseInstant)
        if (f != null && sched != null) {
            Section("Scheduled") {
                Text(fmtWhen(sched), style = MaterialTheme.typography.titleMedium)
                val left = java.time.Duration.between(parseInstant(f.now) ?: java.time.Instant.now(), sched).seconds.coerceAtLeast(0)
                Text(
                    "Starts in ${fmtDur(left)}" + if (f.scheduledSelf) ", with this node (the primary) last." else ". This node (the primary) is not included.",
                    style = MaterialTheme.typography.bodyMedium,
                )
                ClockNote(f)
                Text(
                    "The schedule is kept in memory with the image: if the primary reboots before then, nothing happens. " +
                        "If the clock is off by more than an hour at that time, the rollout is skipped rather than run at the wrong time of day.",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                OutlinedButton(onClick = { vm.cancelUpgrade() }) { Text("Cancel schedule") }
            }
        }
        if (f != null && f.nodes.isNotEmpty()) {
            Section(if (f.running) "Rollout (running)" else "Last rollout") {
                f.nodes.forEach { n ->
                    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(vertical = 3.dp)) {
                        Text(n.name, Modifier.weight(1f))
                        Pill(n.state, stateColor(n.state))
                    }
                    val ver = if (n.to.isNotBlank()) "${n.from.ifBlank { "?" }} → ${n.to}" else n.from
                    if (ver.isNotBlank()) Text(ver, fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.labelSmall)
                    if (n.detail.isNotBlank()) Text(n.detail, style = MaterialTheme.typography.bodySmall, color = if (n.state == "failed") Bad else Color.Unspecified)
                }
                if (f.running) {
                    OutlinedButton(onClick = { vm.cancelUpgrade() }, enabled = !f.cancelled) {
                        Text(if (f.cancelled) "Stopping after the current node" else "Stop after the current node")
                    }
                }
            }
        }
        val img = f?.image
        if (img != null) {
            val i = img.info
            Section("Image") {
                Text(img.name, style = MaterialTheme.typography.titleSmall)
                Row { if (i?.valid == true) Pill("accepted for this board", Ok) else Pill("refused", Bad) }
                KeyValue("Size", fmtBytes(img.size))
                KeyValue("Trellis", i?.trellis?.ifBlank { null } ?: "none: not a Trellis build")
                KeyValue("Build", listOfNotNull(i?.dist, i?.version, i?.revision).filter { it.isNotBlank() }.joinToString(" ").ifBlank { "-" })
                KeyValue("Boards", i?.devices?.joinToString(", ").orEmpty().ifBlank { "-" })
                Text("SHA-256 ${img.sha256}", fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.labelSmall)
                if (i?.problem?.isNotBlank() == true) Text(i.problem, color = Bad, style = MaterialTheme.typography.bodySmall)
                if (img.warning.isNotBlank()) Text(img.warning, color = Warn, style = MaterialTheme.typography.bodySmall)
                if (f.running != true && sched == null) {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Button(onClick = { confirm = true }, enabled = i?.valid == true) { Text("Start upgrade") }
                        OutlinedButton(onClick = { vm.discardFirmware() }) { Text("Discard") }
                    }
                }
            }
        }
        Section("Upload firmware") {
            Text(
                "Pick the *-squashfs-sysupgrade.bin from a Trellis release. The primary checks for the Trellis build mark and " +
                    "runs its own sysupgrade check before anything is installed.",
                style = MaterialTheme.typography.bodySmall,
            )
            val up = state.upload
            when {
                up != null -> {
                    Text("Uploading ${up.name}", style = MaterialTheme.typography.bodySmall)
                    LinearProgressIndicator(progress = { if (up.total > 0) up.sent.toFloat() / up.total else 0f }, modifier = Modifier.fillMaxWidth().padding(vertical = 6.dp))
                    Text("${fmtBytes(up.sent)} of ${fmtBytes(up.total)}", style = MaterialTheme.typography.labelSmall)
                    up.error?.let {
                        Text(it, color = Bad)
                        TextButton(onClick = { vm.clearUpload() }) { Text("OK") }
                    }
                }
                f?.running == true -> Text("An upgrade is running.")
                sched != null -> Text("An upgrade is scheduled. Cancel it to upload a different image.")
                else -> OutlinedButton(onClick = { pick.launch(arrayOf("application/octet-stream", "*/*")) }) { Text("Choose file") }
            }
        }
    }
    if (confirm && f != null) {
        StartDialog(f, onDismiss = { confirm = false }) { self, at -> confirm = false; vm.startUpgrade(self, at) }
    }
}


fun parseInstant(s: String): Instant? = runCatching { OffsetDateTime.parse(s).toInstant() }.getOrNull()

fun fmtWhen(i: Instant): String =
    i.atZone(ZoneId.systemDefault()).format(DateTimeFormatter.ofPattern("EEE, MMM d, HH:mm"))

/** The next time the wall clock here reads [hour]:[minute]. */
fun nextAt(hour: Int, minute: Int, now: ZonedDateTime = ZonedDateTime.now()): Instant {
    var t = now.withHour(hour).withMinute(minute).withSecond(0).withNano(0)
    if (!t.isAfter(now)) t = t.plusDays(1)
    return t.toInstant()
}

/** The primary's clock next to anything scheduled against it. */
@Composable
private fun ClockNote(f: UpgradeStatus) {
    val node = parseInstant(f.now) ?: return
    val skew = kotlin.math.abs(java.time.Duration.between(node, Instant.now()).seconds)
    val text = buildString {
        append("This node's clock: ").append(node.atZone(ZoneId.systemDefault()).format(DateTimeFormatter.ofPattern("HH:mm")))
        if (skew > 120) append(", ${fmtDur(skew)} off from this phone")
        val checked = parseInstant(f.clockCheckedAt)
        when {
            f.clockSynced && checked != null ->
                append(", confirmed by NTP ${fmtDur(maxOf(0L, java.time.Duration.between(checked, node).seconds))} ago")
            checked != null ->
                append("; NTP has not confirmed it since ${checked.atZone(ZoneId.systemDefault()).format(DateTimeFormatter.ofPattern("HH:mm"))}, so scheduled surveys wait")
            !f.clockSynced -> append("; not yet confirmed by NTP, so scheduled surveys wait")
        }
        append('.')
    }
    Text(text, style = MaterialTheme.typography.bodySmall, color = if (skew > 120 || !f.clockSynced) Warn else MaterialTheme.colorScheme.onSurfaceVariant)
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun StartDialog(f: UpgradeStatus, onDismiss: () -> Unit, onStart: (Boolean, Instant?) -> Unit) {
    var self by remember { mutableStateOf(true) }
    var later by remember { mutableStateOf(false) }
    var hour by remember { mutableStateOf(3) }
    var minute by remember { mutableStateOf(0) }
    var picking by remember { mutableStateOf(false) }
    val at = nextAt(hour, minute)
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Upgrade the network?") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text(
                    "Members go one at a time, furthest from the wired network first, keeping their settings. Each is offline " +
                        "for a few minutes; a failure stops the rollout.",
                )
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Checkbox(self, { self = it })
                    Text("Upgrade this node (the primary) last")
                }
                Row(Modifier.selectableGroup(), verticalAlignment = Alignment.CenterVertically) {
                    RadioButton(!later, { later = false })
                    Text("Now", Modifier.padding(end = 16.dp))
                    RadioButton(later, { later = true })
                    Text("Later")
                }
                if (later) {
                    OutlinedButton(onClick = { picking = true }) { Text(fmtWhen(at)) }
                    ClockNote(f)
                }
            }
        },
        confirmButton = { TextButton(onClick = { onStart(self, if (later) at else null) }) { Text(if (later) "Schedule" else "Start") } },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
    if (picking) {
        val tp = rememberTimePickerState(initialHour = hour, initialMinute = minute)
        AlertDialog(
            onDismissRequest = { picking = false },
            title = { Text("Start at") },
            text = { TimePicker(tp) },
            confirmButton = { TextButton(onClick = { hour = tp.hour; minute = tp.minute; picking = false }) { Text("OK") } },
            dismissButton = { TextButton(onClick = { picking = false }) { Text("Cancel") } },
        )
    }
}
