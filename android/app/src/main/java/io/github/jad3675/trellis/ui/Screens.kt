package io.github.jad3675.trellis.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ExposedDropdownMenuBox
import androidx.compose.material3.ExposedDropdownMenuDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.MenuAnchorType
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
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import io.github.jad3675.trellis.net.FoundNode
import io.github.jad3675.trellis.net.Info
import io.github.jad3675.trellis.net.LocalStatus
import io.github.jad3675.trellis.net.SetupRequest

@Composable
fun ConnectScreen(
    initial: String,
    busy: Boolean,
    onConnect: (String) -> Unit,
    found: List<FoundNode> = emptyList(),
) {
    var host by rememberSaveable { mutableStateOf(initial) }
    Column(
        Modifier.fillMaxSize().padding(24.dp).verticalScroll(rememberScrollState()),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Spacer(Modifier.height(40.dp))
        Text("Trellis", style = MaterialTheme.typography.headlineLarge)
        Text("On this network", style = MaterialTheme.typography.titleMedium)
        if (found.isEmpty()) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
                Text("Listening for Trellis nodes…", style = MaterialTheme.typography.bodyMedium)
            }
            Text(
                "Nodes announce themselves every few seconds. The phone has to be on the same Wi-Fi or LAN.",
                style = MaterialTheme.typography.bodySmall,
            )
        }
        found.forEach { n -> FoundRow(n, enabled = !busy) { onConnect(n.address) } }
        Spacer(Modifier.height(8.dp))
        Text("Or enter an address", style = MaterialTheme.typography.titleMedium)
        Field("Node address", host, { host = it }, supporting = "e.g. 192.168.88.20")
        Button(onClick = { onConnect(host) }, enabled = !busy && host.isNotBlank(), modifier = Modifier.fillMaxWidth()) {
            Text(if (busy) "Connecting…" else "Connect")
        }
    }
}

@Composable
private fun FoundRow(n: FoundNode, enabled: Boolean, onClick: () -> Unit) {
    Card(onClick = onClick, enabled = enabled, modifier = Modifier.fillMaxWidth()) {
        Column(Modifier.padding(14.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(n.name.ifBlank { n.nodeId.take(8) }, style = MaterialTheme.typography.titleMedium)
                when (n.kind) {
                    "primary" -> Pill("primary", MaterialTheme.colorScheme.primary)
                    "member" -> Pill("member", MaterialTheme.colorScheme.onSurfaceVariant)
                    else -> Pill("not set up", Warn)
                }
                if (n.adopting) Pill("adding nodes", Ok)
            }
            Text(
                listOf(n.network, n.address).filter { it.isNotBlank() }.joinToString(" · "),
                style = MaterialTheme.typography.bodySmall,
            )
        }
    }
}

@Composable
fun TrustDialog(nodeId: String, host: String, onAccept: () -> Unit, onCancel: () -> Unit) {
    AlertDialog(
        onDismissRequest = onCancel,
        title = { Text("New node identity") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text("$host presented this node ID:")
                Text(groupId(nodeId), fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.titleMedium)
                Text(
                    "Trust it if it matches the Node ID shown on the node card in the web UI, or by trellis status " +
                        "over SSH. The app then refuses any other identity at this address.",
                    style = MaterialTheme.typography.bodySmall,
                )
            }
        },
        confirmButton = { TextButton(onClick = onAccept) { Text("Trust") } },
        dismissButton = { TextButton(onClick = onCancel) { Text("Cancel") } },
    )
}

@Composable
fun LoginScreen(info: Info, busy: Boolean, onLogin: (String, Boolean) -> Unit, onDisconnect: () -> Unit) {
    var pw by remember { mutableStateOf("") }
    var remember by rememberSaveable { mutableStateOf(true) }
    Column(Modifier.fillMaxSize().padding(24.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Spacer(Modifier.height(40.dp))
        Text(info.network.ifBlank { "Trellis" }, style = MaterialTheme.typography.headlineMedium)
        Text("${info.name} · ${info.role}", style = MaterialTheme.typography.bodyMedium)
        if (info.role == "member") {
            Text("Members accept the network admin password.", style = MaterialTheme.typography.bodySmall)
        }
        Field("Admin password", pw, { pw = it }, secret = true)
        Row(verticalAlignment = Alignment.CenterVertically) {
            Checkbox(checked = remember, onCheckedChange = { remember = it })
            Text("Remember on this phone (encrypted)")
        }
        Button(onClick = { onLogin(pw, remember) }, enabled = !busy && pw.isNotEmpty(), modifier = Modifier.fillMaxWidth()) {
            Text(if (busy) "Signing in…" else "Sign in")
        }
        TextButton(onClick = onDisconnect) { Text("Use a different node") }
    }
}

private val securities = listOf("wpa2-wpa3" to "WPA2/WPA3 (compatible)", "wpa3" to "WPA3 only", "wpa2" to "WPA2 only")

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun Picker(label: String, value: String, options: List<Pair<String, String>>, onPick: (String) -> Unit, modifier: Modifier = Modifier.fillMaxWidth()) {
    var open by remember { mutableStateOf(false) }
    ExposedDropdownMenuBox(expanded = open, onExpandedChange = { open = it }, modifier = modifier) {
        OutlinedTextField(
            value = options.firstOrNull { it.first == value }?.second ?: value,
            onValueChange = {},
            readOnly = true,
            label = { Text(label) },
            trailingIcon = { ExposedDropdownMenuDefaults.TrailingIcon(open) },
            modifier = Modifier.menuAnchor(MenuAnchorType.PrimaryNotEditable).fillMaxWidth(),
        )
        ExposedDropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            options.forEach { (v, l) ->
                DropdownMenuItem(text = { Text(l) }, onClick = { onPick(v); open = false })
            }
        }
    }
}

@Composable
fun SetupScreen(info: Info, busy: Boolean, onSetup: (SetupRequest) -> Unit, onDisconnect: () -> Unit) {
    var network by rememberSaveable { mutableStateOf("Home") }
    var node by rememberSaveable { mutableStateOf(info.name) }
    var country by rememberSaveable { mutableStateOf("US") }
    var ssid by rememberSaveable { mutableStateOf("") }
    var security by rememberSaveable { mutableStateOf("wpa2-wpa3") }
    var key by remember { mutableStateOf("") }
    var pw by remember { mutableStateOf("") }
    var pw2 by remember { mutableStateOf("") }
    val mismatch = pw2.isNotEmpty() && pw != pw2
    Column(
        Modifier.fillMaxSize().padding(24.dp).verticalScroll(rememberScrollState()),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Text("${info.name} is not part of a network", style = MaterialTheme.typography.headlineSmall)
        Text(
            "To add it to an existing network, press the WPS button on the primary or tap \"Add node\" there; " +
                "this node joins on its own. Or make it the primary of a new network:",
            style = MaterialTheme.typography.bodyMedium,
        )
        Field("Network name", network, { network = it })
        Field("This node's name", node, { node = it })
        Field("Country code", country, { country = it.uppercase().take(2) }, supporting = "Sets the legal channels and power")
        Field("Wi-Fi name (SSID)", ssid, { ssid = it })
        Picker("Security", security, securities, { security = it })
        Field("Wi-Fi password", key, { key = it }, secret = true)
        Field("Admin password (10+ characters)", pw, { pw = it }, secret = true)
        Field("Repeat admin password", pw2, { pw2 = it }, secret = true, supporting = if (mismatch) "Passwords do not match" else null)
        Button(
            onClick = { onSetup(SetupRequest(pw, network.trim(), node.trim(), country.trim(), ssid, security, key)) },
            enabled = !busy && !mismatch && pw.isNotEmpty() && ssid.isNotBlank(),
            modifier = Modifier.fillMaxWidth(),
        ) { Text("Create network") }
        TextButton(onClick = onDisconnect) { Text("Use a different node") }
    }
}

@Composable
fun MemberScreen(
    local: LocalStatus,
    busy: Boolean,
    onRefresh: () -> Unit,
    onOpenPrimary: (String) -> Unit,
    onPromote: () -> Unit,
    onLeave: () -> Unit,
    onLogout: () -> Unit,
    metrics: io.github.jad3675.trellis.net.Metrics? = null,
    diagBusy: String? = null,
    onDiag: (String, android.net.Uri) -> Unit = { _, _ -> },
) {
    var confirmPromote by remember { mutableStateOf(false) }
    var confirmLeave by remember { mutableStateOf(false) }
    val r = local.report
    val st = r.status
    Column(
        Modifier.fillMaxSize().padding(16.dp).verticalScroll(rememberScrollState()),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Spacer(Modifier.height(24.dp))
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(local.name, style = MaterialTheme.typography.headlineSmall)
            Pill("member", MaterialTheme.colorScheme.primary)
        }
        Text("The network is managed on the primary, ${local.primaryName.ifBlank { local.primary.take(8) }}.")
        if (local.primaryUrl.isNotBlank()) {
            Button(onClick = { onOpenPrimary(local.primaryUrl) }, modifier = Modifier.fillMaxWidth()) { Text("Open the primary") }
        }
        Section("This node") {
            KeyValue("Network", local.network)
            KeyValue("Applied", "v${r.appliedVersion}" + if (r.failedVersion > 0) " (v${r.failedVersion} failed)" else "")
            KeyValue("Last contact", ago(local.lastContact))
            KeyValue("Uptime", uptime(st?.uptime ?: 0))
            KeyValue("Wired", st?.wired?.joinToString(", ").orEmpty().ifBlank { "no" })
            KeyValue("Mesh links", (st?.neighbors?.size ?: 0).toString())
            val cl = st?.clients.orEmpty()
            KeyValue("Clients", "${cl.count { !it.idle }}" + bandSplit(cl).let { if (it.isNotBlank()) " · $it" else "" })
            KeyValue("Firmware", r.firmware.ifBlank { "unknown" })
            KeyValue("Node ID", groupId(local.node), mono = true)
            if (r.applyError.isNotBlank()) Text("Apply error: ${r.applyError}", color = Bad)
            r.warnings.forEach { Text(it, color = Warn, style = MaterialTheme.typography.bodySmall) }
        }
        if (metrics != null) {
            Text("Last hour", style = MaterialTheme.typography.titleSmall)
            MetricsCharts(metrics, local.meshPeers.associate { it.mac.lowercase() to it.name })
        }
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedButton(onClick = onRefresh, enabled = !busy) { Text("Refresh") }
            OutlinedButton(onClick = { confirmPromote = true }, enabled = !busy) { Text("Promote") }
            OutlinedButton(onClick = { confirmLeave = true }, enabled = !busy) { Text("Leave", color = Bad) }
        }
        DiagButton(DIAG_SELF, local.name, "Download logs", diagBusy, onDiag, modifier = Modifier.fillMaxWidth())
        TextButton(onClick = onLogout) { Text("Sign out") }
    }
    if (confirmPromote) Confirm(
        "Make this node the primary?",
        "Use this if the current primary is gone for good. The old primary steps down if it returns.",
        "Promote", onPromote,
    ) { confirmPromote = false }
    if (confirmLeave) Confirm(
        "Leave the network?",
        "This node forgets the network and waits to be adopted again. Remove it from the roster on the primary as well.",
        "Leave", onLeave,
    ) { confirmLeave = false }
}
