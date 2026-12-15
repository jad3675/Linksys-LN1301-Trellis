package io.github.jad3675.trellis.ui

import android.app.Application
import android.content.Context
import android.net.wifi.WifiManager
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import io.github.jad3675.trellis.data.Store
import io.github.jad3675.trellis.net.ApiException
import io.github.jad3675.trellis.net.BeaconListener
import io.github.jad3675.trellis.net.FoundNode
import io.github.jad3675.trellis.net.DashboardView
import io.github.jad3675.trellis.net.Info
import io.github.jad3675.trellis.net.LocalStatus
import io.github.jad3675.trellis.net.NodeUpdate
import io.github.jad3675.trellis.net.SettingsRequest
import io.github.jad3675.trellis.net.SetupRequest
import io.github.jad3675.trellis.net.Ssid
import io.github.jad3675.trellis.net.TrellisApi
import io.github.jad3675.trellis.net.untrustedNode
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

sealed interface Screen {
    data object Connect : Screen
    data class Trust(val host: String, val nodeId: String) : Screen
    data class Login(val info: Info) : Screen
    data class Setup(val info: Info) : Screen
    data class Member(val local: LocalStatus) : Screen
    data class Primary(val view: DashboardView) : Screen
}

enum class Tab { Nodes, Wifi, Settings, Account }

data class UiState(
    val screen: Screen = Screen.Connect,
    val host: String = "",
    val busy: Boolean = false,
    val message: String? = null,
    val tab: Tab = Tab.Nodes,
)

class AppViewModel(app: Application) : AndroidViewModel(app) {
    private val store = Store(app)
    private var api: TrellisApi? = null
    private var poller: Job? = null

    private val wifi = app.applicationContext.getSystemService(Context.WIFI_SERVICE) as WifiManager
    private val multicastLock = wifi.createMulticastLock("trellis-discovery").apply { setReferenceCounted(false) }
    private val listener = BeaconListener(
        beforeStart = { runCatching { multicastLock.acquire() } },
        afterStop = { runCatching { multicastLock.release() } },
    )

    /** Nodes heard on the local network while discovery runs. */
    val found: StateFlow<List<FoundNode>> = listener.found

    /** Listen for node beacons; call while a screen that shows them is visible. */
    fun startDiscovery() {
        runCatching { listener.start(viewModelScope) }.onFailure { say("Discovery unavailable: ${it.message}") }
    }

    fun stopDiscovery() = listener.stop()

    override fun onCleared() {
        listener.stop()
    }

    private val _state = MutableStateFlow(UiState(host = store.host))
    val state: StateFlow<UiState> = _state.asStateFlow()

    init {
        if (store.host.isNotBlank()) connect(store.host)
    }

    fun dismissMessage() = _state.update { it.copy(message = null) }
    fun selectTab(t: Tab) = _state.update { it.copy(tab = t) }
    private fun say(msg: String) = _state.update { it.copy(message = msg) }

    private fun errorText(e: Throwable): String = when (e) {
        is ApiException -> e.message ?: "HTTP ${e.status}"
        is IllegalArgumentException -> e.message ?: "Invalid input"
        else -> "Cannot reach the node: ${e.message ?: e.javaClass.simpleName}"
    }

    /** Runs [block] with the busy flag set; failures become a message. */
    private fun work(block: suspend () -> Unit) {
        viewModelScope.launch {
            _state.update { it.copy(busy = true) }
            try {
                block()
            } catch (e: Exception) {
                val un = e.untrustedNode()
                if (un != null) {
                    _state.update { it.copy(screen = Screen.Trust(api?.base?.toString() ?: store.host, un.nodeId)) }
                } else {
                    say(errorText(e))
                }
            } finally {
                _state.update { it.copy(busy = false) }
            }
        }
    }

    // ------------------------------------------------------------ connect

    fun connect(host: String) = work {
        val a = TrellisApi(host, store::isTrusted)
        api = a
        val h = a.base.toString()
        store.host = h
        _state.update { it.copy(host = h) }
        route(a.info())
    }

    fun acceptIdentity(host: String, nodeId: String) {
        store.accept(nodeId)
        connect(host)
    }

    fun disconnect() {
        stopPolling()
        viewModelScope.launch { api?.logout() }
        api = null
        _state.update { UiState(host = store.host) }
    }

    fun forgetEverything() {
        stopPolling()
        viewModelScope.launch { api?.logout() }
        api = null
        store.reset()
        _state.value = UiState()
    }

    /** Decide which screen fits the node's role, logging in if we can. */
    private suspend fun route(info: Info) {
        val a = api ?: return
        when (info.role) {
            "seeking" -> show(Screen.Setup(info))
            "primary", "member" -> {
                val ok = loadFor(info.role) || (autoLogin() && loadFor(info.role))
                if (!ok) show(Screen.Login(info))
            }
            else -> say("Unknown role '${info.role}' from ${a.base}")
        }
    }

    private suspend fun autoLogin(): Boolean {
        val pw = store.savedPassword ?: return false
        return try {
            api?.login(pw); true
        } catch (e: ApiException) {
            if (e.status == 403) store.savedPassword = null
            false
        }
    }

    /** Loads the role's main screen; false means "log in first". */
    private suspend fun loadFor(role: String): Boolean {
        val a = api ?: return false
        return try {
            if (role == "primary") {
                val v = a.view()
                store.rememberRoster(v.cluster.nodes.map { it.id })
                show(Screen.Primary(v))
            } else {
                show(Screen.Member(a.local()))
            }
            true
        } catch (e: ApiException) {
            if (e.status == 401) false else throw e
        }
    }

    private fun show(s: Screen) = _state.update { it.copy(screen = s) }

    fun login(password: String, remember: Boolean) = work {
        val a = api ?: return@work
        a.login(password)
        store.savedPassword = if (remember) password else null
        route(a.info())
    }

    fun logout() {
        stopPolling()
        store.savedPassword = null
        work {
            api?.logout()
            api?.let { route(it.info()) }
        }
    }

    // ------------------------------------------------------------ refresh

    fun refresh() = work { refreshQuiet() }

    private suspend fun refreshQuiet() {
        val a = api ?: return
        when (_state.value.screen) {
            is Screen.Primary -> try {
                val v = a.view()
                store.rememberRoster(v.cluster.nodes.map { it.id })
                show(Screen.Primary(v))
            } catch (e: ApiException) {
                // 409: no longer primary (promotion elsewhere); 401: session gone.
                if (e.status == 409 || e.status == 401) route(a.info()) else throw e
            }
            is Screen.Member -> show(Screen.Member(a.local()))
            is Screen.Setup -> {
                val info = a.info()
                if (info.role != "seeking") route(info) else show(Screen.Setup(info))
            }
            else -> Unit
        }
    }

    /** Live refresh while a dashboard is on screen. */
    fun startPolling() {
        if (poller?.isActive == true) return
        poller = viewModelScope.launch {
            while (isActive) {
                delay(5000)
                runCatching { refreshQuiet() }
            }
        }
    }

    fun stopPolling() {
        poller?.cancel()
        poller = null
    }

    // ------------------------------------------------------------ actions

    private fun act(done: String? = null, block: suspend (TrellisApi) -> Unit) = work {
        val a = api ?: return@work
        block(a)
        done?.let { say(it) }
        refreshQuiet()
    }

    fun setup(r: SetupRequest) = work {
        val a = api ?: return@work
        a.setup(r)
        store.savedPassword = null
        a.login(r.password)
        route(a.info())
        say("Network created. Wi-Fi is coming up.")
    }

    fun adopt(seconds: Int) = act(if (seconds > 0) "Power on new nodes now" else null) { it.adopt(seconds) }
    fun approve(id: String) = act("Approved") { it.approve(id) }
    fun dismiss(id: String) = act { it.dismiss(id) }
    fun updateNode(id: String, u: NodeUpdate) = act("Saved") { it.updateNode(id, u) }
    fun forget(id: String) = act("Removed") { it.forget(id) }
    fun reboot(id: String) = act("Reboot requested") { it.reboot(id) }
    fun saveSsids(list: List<Ssid>) = act("Saved; nodes are applying it") { it.saveSsids(list) }
    fun saveSettings(s: SettingsRequest) = act("Saved") { it.saveSettings(s) }

    fun changePassword(current: String, new: String) = act("Password changed") {
        it.changePassword(current, new)
        if (store.savedPassword != null) store.savedPassword = new
    }

    fun promote() = work {
        val a = api ?: return@work
        a.promote()
        say("This node is now the primary")
        route(a.info())
    }

    fun leave() = work {
        val a = api ?: return@work
        a.leave()
        route(a.info())
    }

    /** Switch to the primary a member points at. */
    fun openPrimary(url: String) {
        val u = url.toHttpUrlOrNull() ?: return say("No address for the primary yet")
        connect(u.host + if (u.port != 443) ":${u.port}" else "")
    }
}
