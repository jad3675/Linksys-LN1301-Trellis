package io.github.jad3675.trellis.ui

import android.os.Build
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Card
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.dynamicDarkColorScheme
import androidx.compose.material3.dynamicLightColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.material3.RadioButton
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.ReadOnlyComposable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp
import java.time.Duration
import java.time.Instant

/** How the app picks light or dark. Stored on the phone, not the network. */
enum class ThemeMode(val label: String) {
    System("Follow system"), Light("Light"), Dark("Dark");

    companion object {
        fun parse(s: String?) = entries.firstOrNull { it.name == s } ?: System
    }
}

@Composable
@ReadOnlyComposable
fun ThemeMode.isDark(): Boolean = when (this) {
    ThemeMode.System -> isSystemInDarkTheme()
    ThemeMode.Light -> false
    ThemeMode.Dark -> true
}

/**
 * Colours that carry meaning (good / warning / bad / informational / idle)
 * and the chart series palette. Each has a light and a dark set: the light
 * set is dark enough to read on light surfaces, the dark set is lifted so it
 * keeps its contrast on dark ones.
 */
@Immutable
class StatusColors(
    val ok: Color,
    val warn: Color,
    val bad: Color,
    val info: Color,
    val idle: Color,
    val palette: List<Color>,
)

val LightStatus = StatusColors(
    ok = Color(0xFF1F9D55), warn = Color(0xFFC27C0E), bad = Color(0xFFD1343E),
    info = Color(0xFF2F6FDE), idle = Color(0xFF6B7280),
    palette = listOf(
        Color(0xFF2F6FDE), Color(0xFF1F9D55), Color(0xFFC27C0E), Color(0xFFD1343E),
        Color(0xFF7B4FD6), Color(0xFF0E9AA7), Color(0xFFB84D8F), Color(0xFF6B7A35),
    ),
)

val DarkStatus = StatusColors(
    ok = Color(0xFF4CC38A), warn = Color(0xFFE5A83E), bad = Color(0xFFF26D75),
    info = Color(0xFF79A6F6), idle = Color(0xFF9CA3AF),
    palette = listOf(
        Color(0xFF79A6F6), Color(0xFF4CC38A), Color(0xFFE5A83E), Color(0xFFF26D75),
        Color(0xFFAB8DF2), Color(0xFF3FC1CB), Color(0xFFE07BB9), Color(0xFFB3C266),
    ),
)

val LocalStatus = staticCompositionLocalOf { LightStatus }

val Ok: Color @Composable @ReadOnlyComposable get() = LocalStatus.current.ok
val Warn: Color @Composable @ReadOnlyComposable get() = LocalStatus.current.warn
val Bad: Color @Composable @ReadOnlyComposable get() = LocalStatus.current.bad
val Info: Color @Composable @ReadOnlyComposable get() = LocalStatus.current.info
val Idle: Color @Composable @ReadOnlyComposable get() = LocalStatus.current.idle

@Composable
fun TrellisTheme(dark: Boolean = isSystemInDarkTheme(), content: @Composable () -> Unit) {
    val ctx = LocalContext.current
    val scheme = when {
        Build.VERSION.SDK_INT >= 31 -> if (dark) dynamicDarkColorScheme(ctx) else dynamicLightColorScheme(ctx)
        dark -> darkColorScheme(primary = Color(0xFF79A6F6))
        else -> lightColorScheme(primary = Color(0xFF2F6FDE))
    }
    CompositionLocalProvider(LocalStatus provides if (dark) DarkStatus else LightStatus) {
        MaterialTheme(colorScheme = scheme, content = content)
    }
}

/** Follow system / Light / Dark as a radio list. */
@Composable
fun ThemeChoices(mode: ThemeMode, onPick: (ThemeMode) -> Unit) {
    Column(Modifier.selectableGroup()) {
        ThemeMode.entries.forEach { m ->
            Row(
                Modifier.fillMaxWidth()
                    .selectable(selected = m == mode, onClick = { onPick(m) }, role = Role.RadioButton)
                    .padding(vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                RadioButton(selected = m == mode, onClick = null)
                Text(m.label, Modifier.padding(start = 12.dp))
            }
        }
    }
}

@Composable
fun ThemeDialog(mode: ThemeMode, onPick: (ThemeMode) -> Unit, onDismiss: () -> Unit) {
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Theme") },
        text = { ThemeChoices(mode) { onPick(it); onDismiss() } },
        confirmButton = { TextButton(onClick = onDismiss) { Text("Close") } },
    )
}

@Composable
fun Pill(text: String, color: Color) {
    Surface(
        shape = RoundedCornerShape(50),
        color = color.copy(alpha = 0.14f),
        contentColor = color,
        modifier = Modifier.padding(start = 6.dp),
    ) {
        Text(text, style = MaterialTheme.typography.labelSmall, modifier = Modifier.padding(horizontal = 8.dp, vertical = 2.dp))
    }
}

@Composable
fun KeyValue(key: String, value: String, mono: Boolean = false) {
    Row(Modifier.fillMaxWidth().padding(vertical = 2.dp)) {
        Text(key, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.width(110.dp))
        Text(
            value.ifBlank { "-" },
            style = MaterialTheme.typography.bodySmall,
            fontFamily = if (mono) FontFamily.Monospace else null,
        )
    }
}

@Composable
fun Section(title: String? = null, content: @Composable () -> Unit) {
    Card(Modifier.fillMaxWidth().padding(vertical = 6.dp)) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            if (title != null) Text(title, style = MaterialTheme.typography.titleMedium)
            content()
        }
    }
}

@Composable
fun Field(
    label: String,
    value: String,
    onChange: (String) -> Unit,
    modifier: Modifier = Modifier.fillMaxWidth(),
    secret: Boolean = false,
    number: Boolean = false,
    enabled: Boolean = true,
    singleLine: Boolean = true,
    supporting: String? = null,
) {
    OutlinedTextField(
        value = value,
        onValueChange = onChange,
        label = { Text(label) },
        modifier = modifier,
        enabled = enabled,
        singleLine = singleLine,
        visualTransformation = if (secret) PasswordVisualTransformation() else VisualTransformation.None,
        keyboardOptions = KeyboardOptions(
            keyboardType = when {
                secret -> KeyboardType.Password
                number -> KeyboardType.Number
                else -> KeyboardType.Text
            },
        ),
        supportingText = supporting?.let { { Text(it) } },
    )
}

@Composable
fun Confirm(title: String, text: String, confirm: String, onConfirm: () -> Unit, onDismiss: () -> Unit) {
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(title) },
        text = { Text(text) },
        confirmButton = { TextButton(onClick = { onDismiss(); onConfirm() }) { Text(confirm) } },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

@Composable
fun Centered(content: @Composable () -> Unit) {
    Column(
        Modifier.fillMaxWidth().padding(24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) { content() }
}

/** "ab12 cd34 ef56 ..." for reading a node ID aloud or comparing it. */
fun groupId(id: String) = id.chunked(4).joinToString(" ")

fun uptime(s: Long): String {
    if (s <= 0) return ""
    val d = s / 86400
    val h = (s % 86400) / 3600
    val m = (s % 3600) / 60
    return when {
        d > 0 -> "${d}d ${h}h"
        h > 0 -> "${h}h ${m}m"
        else -> "${m}m"
    }
}

fun ago(iso: String): String {
    val t = runCatching { Instant.parse(iso) }.getOrNull() ?: return "never"
    if (t.isBefore(Instant.parse("2001-01-01T00:00:00Z"))) return "never"
    val s = Duration.between(t, Instant.now()).seconds
    return when {
        s < 5 -> "just now"
        s < 90 -> "${s}s ago"
        s < 5400 -> "${s / 60}m ago"
        else -> "${s / 3600}h ago"
    }
}
