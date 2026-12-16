package io.github.jad3675.trellis.ui

import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import io.github.jad3675.trellis.net.DashboardView
import java.time.LocalDateTime
import java.time.format.DateTimeFormatter

/** Suggested file name for a bundle, e.g. trellis-office-20261216-0630.tar.gz. */
fun diagFileName(label: String): String {
    val safe = label.map { if (it.isLetterOrDigit() || it == '-' || it == '_') it else '_' }.joinToString("")
    return "trellis-$safe-" + LocalDateTime.now().format(DateTimeFormatter.ofPattern("yyyyMMdd-HHmm")) + ".tar.gz"
}

/**
 * A button that asks where to save, then downloads the bundle for [target]
 * there. While any bundle is downloading every such button is disabled and
 * the one that is busy says so.
 */
@Composable
fun DiagButton(
    target: String,
    fileLabel: String,
    label: String,
    busy: String?,
    onSave: (String, Uri) -> Unit,
    filled: Boolean = false,
    modifier: Modifier = Modifier,
) {
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument("application/gzip")) { uri ->
        if (uri != null) onSave(target, uri)
    }
    val content: @Composable () -> Unit = {
        if (busy == target) {
            CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp)
            Spacer(Modifier.width(8.dp))
            Text("Collecting…")
        } else {
            Text(label)
        }
    }
    val click = { launcher.launch(diagFileName(fileLabel)) }
    if (filled) {
        Button(onClick = click, enabled = busy == null, modifier = modifier) { content() }
    } else {
        OutlinedButton(onClick = click, enabled = busy == null, modifier = modifier) { content() }
    }
}

@Composable
fun DiagnosticsTab(view: DashboardView, busy: String?, onSave: (String, Uri) -> Unit) {
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp)) {
        Section("Download logs") {
            Text(
                "A .tar.gz of each node's logs, system, network, Wi-Fi and mesh state and configuration, " +
                    "to read offline or send to someone. The all-nodes bundle also has the network's events and clients.",
                style = MaterialTheme.typography.bodySmall,
            )
            Text(
                "Wi-Fi and mesh keys, passwords, SNMP passphrases and communities and private keys are replaced " +
                    "with <redacted> on each node before anything is sent.",
                style = MaterialTheme.typography.bodySmall,
            )
            Text(
                "Logs live in memory, so a node's log starts over when it reboots. Collecting every node takes up to a minute.",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            DiagButton(DIAG_ALL, "all", "All nodes", busy, onSave, filled = true, modifier = Modifier.fillMaxWidth().padding(top = 4.dp))
        }
        Section("One node") {
            view.nodes.forEachIndexed { i, n ->
                if (i > 0) HorizontalDivider()
                Row(
                    Modifier.fillMaxWidth().padding(vertical = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Column(Modifier.weight(1f)) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(n.name, style = MaterialTheme.typography.bodyLarge)
                            if (n.primary) Pill("primary", MaterialTheme.colorScheme.primary)
                            if (!n.online) Pill("offline", Bad)
                        }
                        Text(n.report?.firmware?.ifBlank { null } ?: "version unknown", style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    DiagButton(n.id, n.name, "Download", busy, onSave)
                }
            }
        }
    }
}
