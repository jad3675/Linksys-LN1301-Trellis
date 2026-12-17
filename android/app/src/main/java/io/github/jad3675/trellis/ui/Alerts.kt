package io.github.jad3675.trellis.ui

import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import io.github.jad3675.trellis.net.AlertTarget
import io.github.jad3675.trellis.net.AlertTargetView
import io.github.jad3675.trellis.net.AlertsView
import io.github.jad3675.trellis.net.HistEntry
import java.time.LocalDate

private val kinds = listOf(
    Triple("ntfy", "ntfy (phone push)", "https://ntfy.sh/your-secret-topic"),
    Triple("discord", "Discord", "https://discord.com/api/webhooks/…"),
    Triple("slack", "Slack-style", "https://hooks.slack.com/services/…"),
    Triple("webhook", "JSON webhook", "https://example.com/trellis"),
)

private fun kindLabel(k: String) = kinds.find { it.first == k }?.second ?: k

private fun newId() = (1..8).map { "abcdefghijklmnopqrstuvwxyz0123456789".random() }.joinToString("")

// ------------------------------------------------------------------ alerts

@Composable
fun AlertsTab(av: AlertsView?, vm: AppViewModel) {
    if (av == null) {
        Text("Loading…", Modifier.padding(16.dp)); return
    }
    var editing by remember { mutableStateOf<AlertTarget?>(null) }
    var removing by remember { mutableStateOf<AlertTargetView?>(null) }
    val list = av.targets.map { it.target() }
    editing?.let { t ->
        AlertEditor(av, t, onSave = { nt -> vm.saveAlerts(list.filter { it.id != nt.id } + nt); editing = null }, onTest = vm::testAlert, onCancel = { editing = null })
        return
    }
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp)) {
        Section("Alerts") {
            Text(
                "Send events to your phone (ntfy), a Discord or Slack channel, or any web service. The primary sends them; after a failover the " +
                    "new primary takes over. Failed sends are retried for about 45 minutes, and each target gets at most 30 alerts an hour.",
                style = MaterialTheme.typography.bodySmall,
            )
            if (av.targets.size < 8) Button(onClick = { editing = AlertTarget(id = newId()) }) { Text("Add alert target") }
        }
        if (av.targets.isEmpty()) Text("No alert targets yet.", Modifier.padding(8.dp))
        av.targets.forEach { t ->
            val st = t.status
            Section {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(t.name.ifBlank { kindLabel(t.kind) }, style = MaterialTheme.typography.titleMedium)
                    when {
                        t.disabled -> Pill("paused", Idle)
                        st.lastError.isNotBlank() && (st.lastOk.isBlank() || st.lastFail > st.lastOk) -> Pill("failing", Bad)
                        st.lastOk.isNotBlank() -> Pill("ok ${ago(st.lastOk)}", Ok)
                        else -> Pill("nothing sent yet", Idle)
                    }
                }
                val evs = t.events.ifEmpty { av.defaults }
                Text("${kindLabel(t.kind)} · ${evs.joinToString { av.titles[it] ?: it }}", style = MaterialTheme.typography.bodySmall)
                if (st.lastError.isNotBlank()) Text("Last error: ${st.lastError}", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
                Text(
                    "Sent ${st.sent}" + (if (st.failed > 0) " · gave up on ${st.failed}" else "") + (if (st.queued > 0) " · ${st.queued} waiting" else ""),
                    style = MaterialTheme.typography.labelSmall,
                )
                Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    TextButton(onClick = { editing = t.target() }) { Text("Edit") }
                    TextButton(onClick = { vm.testAlert(AlertTarget(id = t.id)) }) { Text("Test") }
                    TextButton(onClick = { vm.saveAlerts(list.map { if (it.id == t.id) it.copy(disabled = !it.disabled) else it }) }) {
                        Text(if (t.disabled) "Resume" else "Pause")
                    }
                    TextButton(onClick = { removing = t }) { Text("Remove", color = MaterialTheme.colorScheme.error) }
                }
            }
        }
        Text("SNMP traps are separate and set up under SNMP.", style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(8.dp))
    }
    removing?.let { t ->
        Confirm("Remove alert target", "Remove ${t.name.ifBlank { kindLabel(t.kind) }}?", "Remove",
            { vm.saveAlerts(list.filter { it.id != t.id }, "Removed"); removing = null }, { removing = null })
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun AlertEditor(av: AlertsView, t: AlertTarget, onSave: (AlertTarget) -> Unit, onTest: (AlertTarget) -> Unit, onCancel: () -> Unit) {
    var name by rememberSaveable { mutableStateOf(t.name) }
    var kind by rememberSaveable { mutableStateOf(t.kind) }
    var url by rememberSaveable { mutableStateOf(t.url) }
    var token by rememberSaveable { mutableStateOf(t.token) }
    var events by rememberSaveable { mutableStateOf(t.events.ifEmpty { av.defaults }) }
    fun current() = t.copy(name = name.trim(), kind = kind, url = url.trim(), token = if (kind == "ntfy") token else "", events = events)
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp)) {
        Section(if (t.url.isBlank()) "New alert target" else "Edit ${t.name.ifBlank { kindLabel(t.kind) }}") {
            OutlinedTextField(name, { name = it.take(40) }, label = { Text("Name") }, singleLine = true, modifier = Modifier.fillMaxWidth())
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                kinds.forEach { (k, label, _) -> FilterChip(kind == k, { kind = k }, label = { Text(label) }) }
            }
            OutlinedTextField(url, { url = it }, label = { Text("URL") }, placeholder = { Text(kinds.find { it.first == kind }?.third ?: "") },
                singleLine = true, keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri), modifier = Modifier.fillMaxWidth())
            Text(
                "ntfy: install the ntfy app, subscribe to a hard-to-guess topic and paste its URL (ntfy.sh or your own server). " +
                    "Discord: channel settings → Integrations → Webhooks. The URL is a secret: anyone with it can post to you.",
                style = MaterialTheme.typography.bodySmall,
            )
            if (kind == "ntfy") OutlinedTextField(token, { token = it }, label = { Text("Access token (optional)") }, singleLine = true,
                visualTransformation = PasswordVisualTransformation(), modifier = Modifier.fillMaxWidth())
            Text("Send", style = MaterialTheme.typography.labelLarge)
            av.events.forEach { k ->
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Checkbox(k in events, { on -> events = if (on) events + k else events - k })
                    Text(av.titles[k] ?: k, style = MaterialTheme.typography.bodyMedium)
                }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Button(onClick = { onSave(current()) }, enabled = url.isNotBlank()) { Text("Save") }
                OutlinedButton(onClick = { onTest(current()) }, enabled = url.isNotBlank()) { Text("Send test") }
                TextButton(onClick = onCancel) { Text("Cancel") }
            }
        }
    }
}

// ------------------------------------------------------------------ history

@Composable
fun HistoryCard(history: List<HistEntry>?, vm: AppViewModel) {
    val export = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument("application/json")) { uri -> uri?.let(vm::exportConfig) }
    val import = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri -> uri?.let(vm::previewImport) }
    var expanded by remember { mutableStateOf(setOf<Long>()) }
    Section("Configuration history") {
        Text(
            "Every change, who or what made it, and what it changed. Restoring makes a new version with the old settings; nodes added since " +
                "keep their place and the admin password is not touched. Secrets are never shown.",
            style = MaterialTheme.typography.bodySmall,
        )
        if (history == null) Text("Loading…")
        history?.forEachIndexed { i, e ->
            HorizontalDivider()
            Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text("v${e.version}", style = MaterialTheme.typography.titleSmall)
                        if (i == 0) Pill("current", Ok)
                    }
                    Text(
                        (if (e.at.isBlank() || e.at.startsWith("0001")) "before history" else ago(e.at)) + " · ${e.source}",
                        style = MaterialTheme.typography.labelSmall,
                    )
                }
                if (i > 0) TextButton(onClick = { vm.previewRestore(e.version) }) { Text("Restore…") }
            }
            val ch = e.changes
            val show = if (ch.size > 3 && e.version !in expanded) ch.take(3) else ch
            show.forEach { Text(it, style = MaterialTheme.typography.bodySmall) }
            if (ch.isEmpty()) Text(if (i == history.lastIndex) "starting point" else "no visible change", style = MaterialTheme.typography.labelSmall)
            if (show.size < ch.size) TextButton(onClick = { expanded = expanded + e.version }) { Text("${ch.size - show.size} more") }
        }
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.padding(top = 6.dp)) {
            OutlinedButton(onClick = { export.launch("trellis-config-${LocalDate.now()}.json") }) { Text("Export") }
            OutlinedButton(onClick = { import.launch(arrayOf("application/json", "text/plain", "*/*")) }) { Text("Import…") }
        }
        Text("An export is a full backup, including Wi-Fi and mesh keys. Import shows what would change first.", style = MaterialTheme.typography.labelSmall)
    }
}

@Composable
fun RestoreDialog(p: PendingRestore, vm: AppViewModel) {
    AlertDialog(
        onDismissRequest = vm::cancelRestore,
        title = { Text(p.title) },
        text = {
            Column(Modifier.heightIn(max = 420.dp).verticalScroll(rememberScrollState())) {
                Text("This changes:", style = MaterialTheme.typography.labelLarge)
                p.changes.forEach { Text("• $it", style = MaterialTheme.typography.bodySmall) }
                Text("\nNodes keep their names and roster, and the admin password stays as it is.", style = MaterialTheme.typography.bodySmall)
            }
        },
        confirmButton = { TextButton(onClick = vm::confirmRestore) { Text("Apply") } },
        dismissButton = { TextButton(onClick = vm::cancelRestore) { Text("Cancel") } },
    )
}
