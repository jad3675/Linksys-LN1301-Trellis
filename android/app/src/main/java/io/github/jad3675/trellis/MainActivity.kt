package io.github.jad3675.trellis

import android.graphics.Color
import android.os.Bundle
import androidx.activity.SystemBarStyle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.viewModels
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.jad3675.trellis.ui.AppViewModel
import io.github.jad3675.trellis.ui.ConnectScreen
import io.github.jad3675.trellis.ui.LoginScreen
import io.github.jad3675.trellis.ui.MemberScreen
import io.github.jad3675.trellis.ui.PrimaryScreen
import io.github.jad3675.trellis.ui.Screen
import io.github.jad3675.trellis.ui.SetupScreen
import io.github.jad3675.trellis.ui.TrellisTheme
import io.github.jad3675.trellis.ui.isDark
import io.github.jad3675.trellis.ui.TrustDialog

class MainActivity : ComponentActivity() {
    private val vm: AppViewModel by viewModels()

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        setContent {
            val state by vm.state.collectAsStateWithLifecycle()
            val dark = state.theme.isDark()
            // Status and navigation bar icons follow the app's theme, which
            // can differ from the system's when the user forces one.
            DisposableEffect(dark) {
                val bars = SystemBarStyle.auto(Color.TRANSPARENT, Color.TRANSPARENT) { dark }
                enableEdgeToEdge(statusBarStyle = bars, navigationBarStyle = bars)
                onDispose {}
            }
            TrellisTheme(dark) {
                val snackbar = remember { SnackbarHostState() }
                val found by vm.found.collectAsStateWithLifecycle()
                val discovering = state.screen is Screen.Connect || state.screen is Screen.Trust
                DisposableEffect(discovering) {
                    if (discovering) vm.startDiscovery() else vm.stopDiscovery()
                    onDispose { vm.stopDiscovery() }
                }
                LaunchedEffect(state.message) {
                    state.message?.let {
                        snackbar.showSnackbar(it)
                        vm.dismissMessage()
                    }
                }
                when (val s = state.screen) {
                    is Screen.Primary -> PrimaryScreen(s.view, state, vm, snackbar)
                    else -> Scaffold(snackbarHost = { SnackbarHost(snackbar) }) { pad ->
                        Box(Modifier.padding(pad).fillMaxSize()) {
                            if (state.busy) LinearProgressIndicator(Modifier.fillMaxWidth())
                            when (s) {
                                Screen.Connect -> ConnectScreen(state.host, state.busy, vm::connect, found)
                                is Screen.Trust -> {
                                    ConnectScreen(state.host, state.busy, vm::connect, found)
                                    TrustDialog(s.nodeId, s.host, onAccept = { vm.acceptIdentity(s.host, s.nodeId) }, onCancel = vm::disconnect)
                                }
                                is Screen.Login -> LoginScreen(s.info, state.busy, vm::login, vm::disconnect)
                                is Screen.Setup -> SetupScreen(s.info, state.busy, vm::setup, vm::disconnect)
                                is Screen.Member -> MemberScreen(
                                    s.local, state.busy,
                                    onRefresh = vm::refresh,
                                    onOpenPrimary = vm::openPrimary,
                                    onPromote = vm::promote,
                                    onLeave = vm::leave,
                                    onLogout = vm::logout,
                                    metrics = state.memberMetrics,
                                    diagBusy = state.diag,
                                    onDiag = vm::saveDiag,
                                )
                                is Screen.Primary -> Unit
                            }
                        }
                    }
                }
            }
        }
    }
}
