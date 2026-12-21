package io.github.jad3675.trellis.ui

import android.app.Application
import android.app.UiModeManager
import android.os.Build
import android.content.Context
import android.net.wifi.WifiManager
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import io.github.jad3675.trellis.data.Store
import io.github.jad3675.trellis.net.WifiView
import io.github.jad3675.trellis.net.WifiSettingsRequest
import io.github.jad3675.trellis.net.ClientDetail
import io.github.jad3675.trellis.net.ApiException
import io.github.jad3675.trellis.net.ClientList
import io.github.jad3675.trellis.net.Event
import io.github.jad3675.trellis.net.Metrics
import io.github.jad3675.trellis.net.Snmp
import io.github.jad3675.trellis.net.UpgradeStatus
import android.net.Uri
import android.provider.OpenableColumns
import kotlinx.coroutines.withContext
import kotlinx.coroutines.Dispatchers
import android.provider.DocumentsContract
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

/** Bottom bar: Overview, Clients, Nodes, Graphs, More. The rest open from More. */
enum class Tab(val label: String, val inMore: Boolean = false) {
    Overview("Overview"), Clients("Clients"), Nodes("Nodes"), Graphs("Graphs"), More("More"),
    Events("Events", true), Radios("Radios", true), Alerts("Alerts", true), Wifi("Wi-Fi", true), Settings("Settings", true), Snmp("SNMP", true),
    Firmware("Firmware", true), Tools("Tools", true), Diagnostics("Diagnostics", true), Account("Account", true),
}

data class Upload(val name: String, val sent: Long, val total: Long, val error: String? = null)

data class UiState(
    val screen: Screen = Screen.Connect,
    val host: String = "",
    val busy: Boolean = false,
    val message: String? = null,
    val tab: Tab = Tab.Overview,
    val theme: ThemeMode = ThemeMode.System,
    /** While a diagnostic bundle downloads: the node ID, [DIAG_ALL] or [DIAG_SELF]. */
    val diag: String? = null,
    val clients: ClientList? = null,
    val events: List<Event>? = null,
    val graphNode: String = "",
    val graphRange: String = "1h",
    val metrics: Metrics? = null,
    val metricsKey: String = "",
    val metricsError: String? = null,
    val firmware: UpgradeStatus? = null,
    val upload: Upload? = null,
    val trapTest: String? = null,
    /** The primary is installing firmware on itself and will be away. */
    val primaryAway: Boolean = false,
    /** History of the node a member screen shows. */
    val memberMetrics: Metrics? = null,
    /** Radio management (Radios tab and overview insights). */
    val wifi: WifiView? = null,
    /** Mesh routing algorithm and switch (Radios tab). */
    val routing: io.github.jad3675.trellis.net.RoutingView? = null,
    /** The client whose detail sheet is open, and its detail once loaded. */
    val clientMac: String? = null,
    val clientDetail: ClientDetail? = null,
    /** The open device's two-week history; [clientGone] when it is not connected now. */
    val deviceHist: io.github.jad3675.trellis.net.DeviceDetail? = null,
    val clientGone: Boolean = false,
    /** Devices the history knows (Clients tab, "Recently seen"). */
    val devices: io.github.jad3675.trellis.net.DevicesView? = null,
    /** Node-to-node speed tests, and how many are still to run. */
    val speed: List<io.github.jad3675.trellis.net.LinkResult>? = null,
    val speedLeft: Int = 0,
    /** Where this phone can run its Wi-Fi test (dialog open when set). */
    val deviceSpeed: io.github.jad3675.trellis.net.DeviceSpeed? = null,
    /** Configuration history (Settings) and alert targets. */
    val history: List<io.github.jad3675.trellis.net.HistEntry>? = null,
    val alerts: io.github.jad3675.trellis.net.AlertsView? = null,
    /** Troubleshooting tools: recent runs, and the run on screen. */
    val tools: io.github.jad3675.trellis.net.ToolsView? = null,
    val toolJob: io.github.jad3675.trellis.net.ToolJob? = null,
    /** A restore or import waiting for the admin to confirm its changes. */
    val pendingRestore: PendingRestore? = null,
)

/** A restore ([version] set) or import ([doc] set) with its preview. */
data class PendingRestore(val title: String, val changes: List<String>, val version: Long? = null, val doc: String? = null)

private const val KEY_THEME = "theme"

const val DIAG_ALL = "all"
const val DIAG_SELF = "self"

class AppViewModel(app: Application) : AndroidViewModel(app) {
    private val store = Store(app)
    private var api: TrellisApi? = null
    private var poller: Job? = null
    private var toolPoller: Job? = null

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

    // Appearance is a phone setting, kept apart from the network state that
    // "Forget this network" clears.
    private val uiPrefs = app.getSharedPreferences("ui", Context.MODE_PRIVATE)

    private val _state = MutableStateFlow(
        UiState(host = store.host, theme = ThemeMode.parse(uiPrefs.getString(KEY_THEME, null))),
    )
    val state: StateFlow<UiState> = _state.asStateFlow()

    init {
        if (store.host.isNotBlank()) connect(store.host)
    }

    fun dismissMessage() = _state.update { it.copy(message = null) }

    fun setTheme(m: ThemeMode) {
        uiPrefs.edit().putString(KEY_THEME, m.name).apply()
        _state.update { it.copy(theme = m) }
        // On Android 12+ also tell the system, so the launch screen and the
        // window behind the app match on the next cold start.
        if (Build.VERSION.SDK_INT >= 31) {
            val mode = when (m) {
                ThemeMode.System -> UiModeManager.MODE_NIGHT_AUTO
                ThemeMode.Light -> UiModeManager.MODE_NIGHT_NO
                ThemeMode.Dark -> UiModeManager.MODE_NIGHT_YES
            }
            runCatching { getApplication<Application>().getSystemService(UiModeManager::class.java)?.setApplicationNightMode(mode) }
        }
    }
    fun selectTab(t: Tab) {
        _state.update { it.copy(tab = t) }
        viewModelScope.launch { runCatching { loadTab(t) } }
        if (t == Tab.Nodes && _state.value.speed == null) loadSpeed()
    }

    /** Graphs of [node] (from a node card or the map). */
    fun showGraphs(node: String) {
        _state.update { it.copy(graphNode = node, tab = Tab.Graphs) }
        viewModelScope.launch { runCatching { loadTab(Tab.Graphs) } }
    }

    fun setGraph(node: String? = null, range: String? = null) {
        _state.update { it.copy(graphNode = node ?: it.graphNode, graphRange = range ?: it.graphRange) }
        viewModelScope.launch { runCatching { loadTab(Tab.Graphs) } }
    }

    /** Fetches what tab [t] shows besides the dashboard view. */
    private suspend fun loadTab(t: Tab) {
        val a = api ?: return
        if (_state.value.screen !is Screen.Primary) return
        when (t) {
            Tab.Clients -> {
                val c = a.clients()
                val dv = runCatching { a.devices() }.getOrNull()
                _state.update { it.copy(clients = c, devices = dv ?: it.devices) }
                _state.value.clientMac?.let { mac ->
                    runCatching { a.client(mac) }.onSuccess { d -> _state.update { it.copy(clientDetail = d, clientGone = false) } }
                    runCatching { a.device(mac) }.onSuccess { h -> _state.update { it.copy(deviceHist = h) } }
                }
            }
            Tab.Overview, Tab.Events -> {
                val e = a.events()
                _state.update { it.copy(events = e) }
                if (t == Tab.Overview) runCatching { a.wifi() }.onSuccess { w -> _state.update { it.copy(wifi = w) } }
            }
            Tab.Radios -> {
                val w = a.wifi()
                val r = runCatching { a.routing() }.getOrNull()
                _state.update { it.copy(wifi = w, routing = r ?: it.routing) }
            }
            Tab.Settings -> { val h = a.history(); _state.update { it.copy(history = h.versions) } }
            Tab.Tools -> {
                val v = a.tools()
                _state.update { it.copy(tools = v) }
                // Back on the page with a run still going: follow it.
                if (_state.value.toolJob == null) v.runs.firstOrNull { !it.done }?.let { j -> _state.update { it.copy(toolJob = j) }; followTool(j.id) }
            }
            Tab.Alerts -> { val al = a.alerts(); _state.update { it.copy(alerts = al) } }
            Tab.Firmware -> { val f = a.firmware(); _state.update { it.copy(firmware = f, primaryAway = selfInstalling(f)) } }
            Tab.Graphs -> {
                val st = _state.value
                val node = st.graphNode.ifBlank { (st.screen as? Screen.Primary)?.view?.self.orEmpty() }
                val key = "$node|${st.graphRange}"
                // Events too, for the routing switches marked on the mesh charts.
                runCatching { a.events() }.onSuccess { e -> _state.update { it.copy(events = e) } }
                try {
                    val m = a.metrics(node, st.graphRange)
                    _state.update { it.copy(metrics = m, metricsKey = key, metricsError = null, graphNode = node) }
                } catch (e: ApiException) {
                    _state.update { it.copy(metrics = null, metricsKey = key, metricsError = e.message, graphNode = node) }
                }
            }
            else -> Unit
        }
    }

    private fun selfInstalling(f: UpgradeStatus) =
        f.nodes.any { it.node == f.self && (it.state == "installing" || it.state == "rebooting") }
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
                runCatching { loadTab(_state.value.tab) }
            } else {
                show(Screen.Member(a.local()))
                runCatching { a.metrics("", "1h") }.onSuccess { m -> _state.update { it.copy(memberMetrics = m) } }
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
            is Screen.Member -> {
                show(Screen.Member(a.local()))
                runCatching { a.metrics("", "1h") }.onSuccess { m -> _state.update { it.copy(memberMetrics = m) } }
            }
            is Screen.Setup -> {
                val info = a.info()
                if (info.role != "seeking") route(info) else show(Screen.Setup(info))
            }
            else -> Unit
        }
    }

    /**
     * Live refresh while a dashboard tab is on screen. Forms (Wi-Fi,
     * Settings, SNMP, Account) are never polled, so edits are not replaced.
     */
    fun startPolling() {
        if (poller?.isActive == true) return
        poller = viewModelScope.launch {
            var tick = 0
            while (isActive) {
                val t = _state.value.tab
                delay(if (t == Tab.Firmware) 3000 else 5000)
                tick++
                if (t !in setOf(Tab.Overview, Tab.Clients, Tab.Nodes, Tab.Radios, Tab.Graphs, Tab.Events, Tab.Firmware)) continue
                if (t == Tab.Graphs && tick % 6 != 0) continue // history moves slowly
                if (t == Tab.Firmware && _state.value.upload != null) continue
                val ok = runCatching { refreshQuiet(); loadTab(t) }.isSuccess
                // While the primary installs its own firmware it cannot answer;
                // keep trying quietly until it is back.
                if (!ok && _state.value.primaryAway) continue
                if (ok && _state.value.primaryAway && t == Tab.Firmware && _state.value.firmware?.let(::selfInstalling) == false) {
                    _state.update { it.copy(primaryAway = false) }
                }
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
        runCatching { loadTab(_state.value.tab) }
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
    fun switchSlot(id: String, slot: Int, force: Boolean) = act("Rebooting into slot $slot") { it.switchSlot(id, slot, force) }
    fun saveSsids(list: List<Ssid>) = act("Saved; nodes are applying it") { it.saveSsids(list) }
    fun saveSettings(s: SettingsRequest) = act("Saved") { it.saveSettings(s) }
    fun saveSnmp(s: Snmp) = act("Saved; nodes are applying it") { it.saveSnmp(s) }

    // ------------------------------------------------------------ radios

    private fun wifiAct(done: String? = null, block: suspend (TrellisApi) -> WifiView) = work {
        val a = api ?: return@work
        val w = block(a)
        _state.update { it.copy(wifi = w) }
        done?.let { say(it) }
        refreshQuiet()
    }

    fun surveyNow() = wifiAct("Survey started") { it.survey() }
    fun applyPlan() = wifiAct("Applied; nodes are moving") { it.applyPlan() }
    fun dismissPlan() = wifiAct { it.dismissPlan() }
    fun applyBackhaul() = wifiAct("Backhaul change started") { it.applyBackhaul() }
    fun saveWifi(s: WifiSettingsRequest) = wifiAct("Saved") { it.saveWifi(s) }

    fun openClient(mac: String) {
        _state.update { it.copy(clientMac = mac, clientDetail = null, deviceHist = null, clientGone = false) }
        viewModelScope.launch {
            val a = api ?: return@launch
            val live = runCatching { a.client(mac) }
            val hist = runCatching { a.device(mac) }.getOrNull()
            if (_state.value.clientMac != mac) return@launch
            live.onSuccess { d -> _state.update { it.copy(clientDetail = d, deviceHist = hist) } }
                .onFailure { e ->
                    // Not connected now: show its history if there is one.
                    if (hist != null) _state.update { it.copy(deviceHist = hist, clientGone = true) }
                    else { say(errorText(e)); _state.update { it.copy(clientMac = null) } }
                }
        }
    }

    fun closeClient() = _state.update { it.copy(clientMac = null, clientDetail = null, deviceHist = null, clientGone = false) }

    fun loadSpeed() {
        viewModelScope.launch { runCatching { api?.speedResults() }.onSuccess { r -> if (r != null) _state.update { it.copy(speed = r.results) } } }
    }

    /** Runs the tests one after another; each takes about 20 seconds. */
    fun testLinks(pairs: List<Pair<String, String>>) {
        if (_state.value.speedLeft > 0 || pairs.isEmpty()) return
        _state.update { it.copy(speedLeft = pairs.size) }
        viewModelScope.launch {
            val a = api
            for ((f, t) in pairs) {
                runCatching { a?.testLink(f, t) }.onFailure { say(errorText(it)) }
                val r = runCatching { a?.speedResults() }.getOrNull()
                _state.update { it.copy(speed = r?.results ?: it.speed, speedLeft = it.speedLeft - 1) }
            }
            _state.update { it.copy(speedLeft = 0) }
        }
    }

    // ------------------------------------------------------------ tools

    fun runTool(r: io.github.jad3675.trellis.net.ToolRequest) {
        viewModelScope.launch {
            val a = api ?: return@launch
            runCatching { a.runTool(r) }
                .onSuccess { j ->
                    _state.update { it.copy(toolJob = j) }
                    if (j.done) runCatching { a.tools() }.onSuccess { v -> _state.update { it.copy(tools = v) } } else followTool(j.id)
                }
                .onFailure { say(errorText(it)) }
        }
    }

    /** Shows an earlier run, following it if it is still going. */
    fun showTool(id: String) {
        viewModelScope.launch {
            val a = api ?: return@launch
            runCatching { a.tool(id) }
                .onSuccess { j -> _state.update { it.copy(toolJob = j) }; if (!j.done) followTool(j.id) }
                .onFailure { say(errorText(it)) }
        }
    }

    fun stopTool() {
        val id = _state.value.toolJob?.id ?: return
        viewModelScope.launch { runCatching { api?.stopTool(id) }.onFailure { say(errorText(it)) } }
    }

    /** Polls a run about twice a second while the Tools page is open and the run goes on. */
    private fun followTool(id: String) {
        toolPoller?.cancel()
        toolPoller = viewModelScope.launch {
            var fails = 0
            while (isActive) {
                delay(700)
                if (_state.value.tab != Tab.Tools || _state.value.toolJob?.id != id) return@launch
                val a = api ?: return@launch
                val j = runCatching { a.tool(id) }.getOrElse {
                    if (++fails >= 5) { say(errorText(it)); return@launch }
                    null
                } ?: continue
                fails = 0
                _state.update { if (it.toolJob?.id == id) it.copy(toolJob = j) else it }
                if (j.done) {
                    runCatching { a.tools() }.onSuccess { v -> _state.update { it.copy(tools = v) } }
                    return@launch
                }
            }
        }
    }

    fun deviceSpeed() {
        viewModelScope.launch {
            runCatching { api?.deviceSpeed() }.onSuccess { d -> _state.update { it.copy(deviceSpeed = d) } }.onFailure { say(errorText(it)) }
        }
    }

    fun closeDeviceSpeed() = _state.update { it.copy(deviceSpeed = null) }

    fun resetPower() = wifiAct("Power reset; nodes are applying it") { it.resetPower() }
    fun setHandsOff(on: Boolean) = wifiAct(if (on) "Hands off: Trellis changes nothing on its own" else "Automation back on") { it.handsOff(on) }

    /** Switch the mesh's routing algorithm; the primary undoes it if the mesh does not reform. */
    fun setRouting(r: String) = work {
        val a = api ?: return@work
        val rv = a.setRouting(r)
        _state.update { it.copy(routing = rv) }
        say("Routing switch started")
        refreshQuiet()
    }

    // ------------------------------------------------------------ history

    private suspend fun reloadHistory(a: TrellisApi) {
        val h = a.history()
        _state.update { it.copy(history = h.versions) }
    }

    /** Asks the server what restoring [v] would change, then waits for confirmation. */
    fun previewRestore(v: Long) = work {
        val a = api ?: return@work
        val p = a.restore(v, dry = true)
        if (p.changes.isEmpty()) say("That would change nothing") else _state.update { it.copy(pendingRestore = PendingRestore("Restore v$v", p.changes, version = v)) }
    }

    /** Reads an exported file and previews importing it. */
    fun previewImport(uri: Uri) = work {
        val a = api ?: return@work
        val app = getApplication<Application>()
        val text = withContext(Dispatchers.IO) {
            app.contentResolver.openInputStream(uri)?.use { it.readBytes().takeIf { b -> b.size <= 1 shl 20 }?.decodeToString() }
        } ?: error("that file is unreadable or too large")
        val p = a.importConfig(text, dry = true)
        if (p.changes.isEmpty()) say("That would change nothing") else _state.update { it.copy(pendingRestore = PendingRestore("Import", p.changes, doc = text)) }
    }

    fun confirmRestore() {
        val p = _state.value.pendingRestore ?: return
        _state.update { it.copy(pendingRestore = null) }
        work {
            val a = api ?: return@work
            val r = if (p.version != null) a.restore(p.version, dry = false) else a.importConfig(p.doc!!, dry = false)
            say("Applied as v${r.applied}")
            reloadHistory(a)
            refreshQuiet()
        }
    }

    fun cancelRestore() = _state.update { it.copy(pendingRestore = null) }

    /** Saves the full configuration (a backup, keys included) to [uri]. */
    fun exportConfig(uri: Uri) = work {
        val a = api ?: return@work
        val app = getApplication<Application>()
        val text = a.exportConfig()
        withContext(Dispatchers.IO) {
            app.contentResolver.openOutputStream(uri, "wt")?.use { it.write(text.toByteArray()) } ?: error("cannot write to that location")
        }
        say("Saved. It holds your Wi-Fi keys: keep it somewhere safe.")
    }

    // ------------------------------------------------------------ alerts

    fun saveAlerts(list: List<io.github.jad3675.trellis.net.AlertTarget>, done: String = "Saved") = work {
        val a = api ?: return@work
        val v = a.saveAlerts(list)
        _state.update { it.copy(alerts = v) }
        say(done)
    }

    fun testAlert(t: io.github.jad3675.trellis.net.AlertTarget) = work {
        val a = api ?: return@work
        try {
            a.testAlert(t)
            say("Test sent")
        } catch (e: ApiException) {
            say("Test failed: ${e.message}")
        }
        runCatching { a.alerts() }.onSuccess { v -> _state.update { it.copy(alerts = v) } }
    }

    /** Opens the Clients tab on one client (from an insight or a steering entry). */
    fun showClient(mac: String) {
        selectTab(Tab.Clients)
        openClient(mac)
    }

    fun sendTestTrap() = work {
        val a = api ?: return@work
        val r = a.snmpTest()
        val text = "Sent to ${r.sent} receiver(s)." + if (r.errors.isNotEmpty()) " Errors: " + r.errors.joinToString("; ") else ""
        _state.update { it.copy(trapTest = text) }
    }

    // ------------------------------------------------------------ firmware

    /** Uploads the image picked with the document picker. */
    fun uploadFirmware(uri: Uri) {
        val a = api ?: return
        val cr = getApplication<Application>().contentResolver
        var name = "firmware.bin"
        var size = -1L
        cr.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)?.use { c ->
            if (c.moveToFirst()) {
                name = c.getString(0) ?: name
                if (!c.isNull(1)) size = c.getLong(1)
            }
        }
        if (size <= 0) return say("Cannot read the size of that file")
        _state.update { it.copy(upload = Upload(name, 0, size)) }
        viewModelScope.launch {
            try {
                var last = 0L
                a.uploadFirmware(name, size, { cr.openInputStream(uri) ?: error("cannot open $name") }) { sent ->
                    // Throttle state updates to about every 256 KB.
                    if (sent - last >= 256 * 1024 || sent == size) {
                        last = sent
                        _state.update { it.copy(upload = it.upload?.copy(sent = sent)) }
                    }
                }
                _state.update { it.copy(upload = null) }
                loadTab(Tab.Firmware)
            } catch (e: Exception) {
                _state.update { it.copy(upload = it.upload?.copy(error = errorText(e))) }
            }
        }
    }

    fun clearUpload() = _state.update { it.copy(upload = null) }

    /**
     * Downloads a diagnostic bundle into [uri], a document the user just
     * created with the system's save dialog. If collecting fails the empty
     * document is deleted again rather than left behind.
     */
    fun saveDiag(target: String, uri: Uri) {
        val a = api ?: return
        if (_state.value.diag != null) return
        val app = getApplication<Application>()
        _state.update { it.copy(diag = target) }
        viewModelScope.launch {
            try {
                val n = withContext(Dispatchers.IO) {
                    app.contentResolver.openOutputStream(uri, "wt")?.use { out ->
                        a.downloadDiag(if (target == DIAG_SELF) null else target, out)
                    } ?: error("cannot write to that location")
                }
                say("Saved diagnostics (${fmtBytes(n)})")
            } catch (e: Exception) {
                withContext(Dispatchers.IO) { runCatching { DocumentsContract.deleteDocument(app.contentResolver, uri) } }
                say("Diagnostics: ${errorText(e)}")
            } finally {
                _state.update { it.copy(diag = null) }
            }
        }
    }

    /** Starts the rollout now, or schedules it for [at]. */
    fun startUpgrade(includeSelf: Boolean, at: java.time.Instant? = null) = work {
        val a = api ?: return@work
        val f = a.startUpgrade(includeSelf, at?.toString())
        _state.update { it.copy(firmware = f) }
        say(if (at == null) "Upgrade started" else "Upgrade scheduled")
    }

    fun cancelUpgrade() = work {
        val a = api ?: return@work
        _state.update { it.copy(firmware = a.cancelUpgrade()) }
    }

    fun discardFirmware() = work {
        val a = api ?: return@work
        a.discardFirmware()
        loadTab(Tab.Firmware)
    }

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
