package io.github.jad3675.trellis.net

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.KSerializer
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.Json
import okhttp3.Cookie
import okhttp3.CookieJar
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import okio.BufferedSink
import java.io.IOException
import java.io.InputStream
import java.io.OutputStream
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLContext

/** An error the daemon reported, with its HTTP status. */
class ApiException(val status: Int, message: String) : IOException(message)

/** Finds an [UntrustedNodeException] anywhere in a failure's cause chain. */
fun Throwable.untrustedNode(): UntrustedNodeException? {
    var t: Throwable? = this
    while (t != null) {
        if (t is UntrustedNodeException) return t
        t = t.cause
    }
    return null
}

val TrellisJson = Json {
    ignoreUnknownKeys = true
    // Go encodes nil slices as null; treat that as the field's default.
    coerceInputValues = true
    explicitNulls = false
    encodeDefaults = true
}

/**
 * Client for one node's admin API. Authentication is the same session
 * cookie the web UI uses; every state-changing request carries the
 * X-Trellis header the daemon requires against cross-site forgery.
 */
class TrellisApi(host: String, isTrusted: (String) -> Boolean) {
    val base: HttpUrl = normalize(host)

    private val cookies = object : CookieJar {
        private val store = mutableMapOf<String, Cookie>()
        @Synchronized
        override fun saveFromResponse(url: HttpUrl, cookies: List<Cookie>) {
            for (c in cookies) {
                if (c.expiresAt < System.currentTimeMillis()) store.remove(c.name) else store[c.name] = c
            }
        }
        @Synchronized
        override fun loadForRequest(url: HttpUrl): List<Cookie> =
            if (url.host == base.host) store.values.toList() else emptyList()
    }

    private val client: OkHttpClient = run {
        val tm = NodeTrustManager(isTrusted)
        val ctx = SSLContext.getInstance("TLS").apply { init(null, arrayOf(tm), null) }
        OkHttpClient.Builder()
            .sslSocketFactory(ctx.socketFactory, tm)
            // The certificate is pinned by key; host names on a home LAN
            // (bare IPs, DHCP names) never match a self-signed cert anyway.
            .hostnameVerifier { _, _ -> true }
            .cookieJar(cookies)
            .connectTimeout(8, TimeUnit.SECONDS)
            .readTimeout(20, TimeUnit.SECONDS)
            .callTimeout(30, TimeUnit.SECONDS)
            .build()
    }

    // Same client, with room for a 20 MB upload over Wi-Fi.
    private val uploadClient: OkHttpClient by lazy {
        client.newBuilder().writeTimeout(10, TimeUnit.MINUTES).readTimeout(2, TimeUnit.MINUTES).callTimeout(15, TimeUnit.MINUTES).build()
    }

    // Collecting diagnostics from every node can take a minute or two before
    // the first byte arrives.
    private val diagClient: OkHttpClient by lazy {
        client.newBuilder().readTimeout(4, TimeUnit.MINUTES).callTimeout(5, TimeUnit.MINUTES).build()
    }

    private suspend fun <T> call(method: String, path: String, body: String?, out: KSerializer<T>?): T? =
        withContext(Dispatchers.IO) {
            val rb = body?.toRequestBody(JSON)
                ?: if (method == "GET") null else "".toRequestBody(JSON)
            val (p, q) = path.split("?", limit = 2).let { it[0] to it.getOrNull(1) }
            val req = Request.Builder()
                .url(base.newBuilder().encodedPath(p).encodedQuery(q).build())
                .method(method, rb)
                .header("X-Trellis", "1")
                .header("Accept", "application/json")
                .build()
            client.newCall(req).execute().use { resp ->
                val text = resp.body?.string().orEmpty()
                if (!resp.isSuccessful) {
                    val msg = runCatching { TrellisJson.decodeFromString(ErrorBody.serializer(), text).error }
                        .getOrNull().takeUnless { it.isNullOrBlank() } ?: "HTTP ${resp.code}"
                    throw ApiException(resp.code, msg)
                }
                if (out == null || text.isBlank()) null else TrellisJson.decodeFromString(out, text)
            }
        }

    private suspend fun send(method: String, path: String, body: String? = null) {
        call<Unit>(method, path, body, null)
    }

    private fun <B> enc(serializer: KSerializer<B>, v: B) = TrellisJson.encodeToString(serializer, v)

    suspend fun info(): Info = call("GET", "/api/info", null, Info.serializer())!!
    suspend fun login(password: String) { send("POST", "/api/login", enc(LoginRequest.serializer(), LoginRequest(password))) }
    suspend fun logout() { runCatching { send("POST", "/api/logout", null) } }
    suspend fun setup(r: SetupRequest): Info = call("POST", "/api/setup", enc(SetupRequest.serializer(), r), Info.serializer())!!
    suspend fun view(): DashboardView = call("GET", "/api/view", null, DashboardView.serializer())!!
    suspend fun local(): LocalStatus = call("GET", "/api/local", null, LocalStatus.serializer())!!
    suspend fun saveSettings(s: SettingsRequest) { send("PUT", "/api/settings", enc(SettingsRequest.serializer(), s)) }
    suspend fun saveSsids(list: List<Ssid>) { send("PUT", "/api/ssids", enc(ListSerializer(Ssid.serializer()), list)) }
    suspend fun adopt(seconds: Int) { send("POST", "/api/adopt", enc(AdoptRequest.serializer(), AdoptRequest(seconds))) }
    suspend fun approve(id: String) { send("POST", "/api/pending/$id/approve", null) }
    suspend fun dismiss(id: String) { send("DELETE", "/api/pending/$id", null) }
    suspend fun updateNode(id: String, u: NodeUpdate) { send("PUT", "/api/nodes/$id", enc(NodeUpdate.serializer(), u)) }
    suspend fun forget(id: String) { send("DELETE", "/api/nodes/$id", null) }
    suspend fun reboot(id: String) { send("POST", "/api/nodes/$id/reboot", null) }
    suspend fun switchSlot(id: String, slot: Int, force: Boolean) {
        send("POST", "/api/nodes/$id/slot", enc(SlotSwitch.serializer(), SlotSwitch(slot, force)))
    }
    suspend fun changePassword(current: String, new: String) {
        send("POST", "/api/password", enc(PasswordChange.serializer(), PasswordChange(current, new)))
    }
    suspend fun clients(): ClientList = call("GET", "/api/clients", null, ClientList.serializer())!!
    suspend fun client(mac: String): ClientDetail = call("GET", "/api/clients/$mac", null, ClientDetail.serializer())!!
    suspend fun devices(): DevicesView = call("GET", "/api/devices", null, DevicesView.serializer())!!
    suspend fun speedResults(): LinkResults = call("GET", "/api/speedtest", null, LinkResults.serializer())!!
    suspend fun testLink(from: String, to: String): LinkResult =
        call("POST", "/api/speedtest", enc(LinkTestRequest.serializer(), LinkTestRequest(from, to)), LinkResult.serializer())!!
    suspend fun deviceSpeed(): DeviceSpeed = call("POST", "/api/speedtest/device", null, DeviceSpeed.serializer())!!
    suspend fun tools(): ToolsView = call("GET", "/api/tools", null, ToolsView.serializer())!!
    suspend fun runTool(r: ToolRequest): ToolJob = call("POST", "/api/tools", enc(ToolRequest.serializer(), r), ToolJob.serializer())!!
    suspend fun tool(id: String): ToolJob = call("GET", "/api/tools/$id", null, ToolJob.serializer())!!
    suspend fun stopTool(id: String) { send("POST", "/api/tools/$id/stop", null) }
    suspend fun device(mac: String): DeviceDetail = call("GET", "/api/devices/$mac", null, DeviceDetail.serializer())!!
    suspend fun wifi(): WifiView = call("GET", "/api/wifi", null, WifiView.serializer())!!
    suspend fun saveWifi(s: WifiSettingsRequest): WifiView = call("PUT", "/api/wifi", enc(WifiSettingsRequest.serializer(), s), WifiView.serializer())!!
    suspend fun survey(): WifiView = call("POST", "/api/wifi/survey", null, WifiView.serializer())!!
    suspend fun applyPlan(): WifiView = call("POST", "/api/wifi/plan/apply", null, WifiView.serializer())!!
    suspend fun dismissPlan(): WifiView = call("DELETE", "/api/wifi/plan", null, WifiView.serializer())!!
    suspend fun applyBackhaul(): WifiView = call("POST", "/api/wifi/backhaul/apply", null, WifiView.serializer())!!
    suspend fun resetPower(): WifiView = call("POST", "/api/wifi/power/reset", null, WifiView.serializer())!!
    suspend fun handsOff(on: Boolean): WifiView =
        call("POST", "/api/wifi/handsoff", enc(HandsOff.serializer(), HandsOff(on)), WifiView.serializer())!!
    suspend fun routing(): RoutingView = call("GET", "/api/mesh/routing", null, RoutingView.serializer())!!
    suspend fun setRouting(r: String): RoutingView =
        call("PUT", "/api/mesh/routing", enc(RoutingRequest.serializer(), RoutingRequest(r)), RoutingView.serializer())!!

    suspend fun history(): HistoryList = call("GET", "/api/history", null, HistoryList.serializer())!!
    suspend fun restore(v: Long, dry: Boolean): RestorePreview =
        call("POST", "/api/history/$v/restore" + if (dry) "?dry=1" else "", null, RestorePreview.serializer())!!
    /** The exported configuration, as the server wrote it (a full backup). */
    suspend fun exportConfig(): String = withContext(Dispatchers.IO) {
        val req = Request.Builder().url(base.newBuilder().encodedPath("/api/config/export").build()).get().header("X-Trellis", "1").build()
        client.newCall(req).execute().use { resp ->
            val text = resp.body?.string().orEmpty()
            if (!resp.isSuccessful) {
                val msg = runCatching { TrellisJson.decodeFromString(ErrorBody.serializer(), text).error }
                    .getOrNull().takeUnless { it.isNullOrBlank() } ?: "HTTP ${resp.code}"
                throw ApiException(resp.code, msg)
            }
            text
        }
    }
    suspend fun importConfig(doc: String, dry: Boolean): RestorePreview =
        call("POST", "/api/config/import" + if (dry) "?dry=1" else "", doc, RestorePreview.serializer())!!

    suspend fun alerts(): AlertsView = call("GET", "/api/alerts", null, AlertsView.serializer())!!
    suspend fun saveAlerts(list: List<AlertTarget>): AlertsView =
        call("PUT", "/api/alerts", enc(AlertsSave.serializer(), AlertsSave(list)), AlertsView.serializer())!!
    suspend fun testAlert(t: AlertTarget) { send("POST", "/api/alerts/test", enc(AlertTarget.serializer(), t)) }
    suspend fun events(): List<Event> = call("GET", "/api/events", null, EventList.serializer())!!.events

    /** History of [node] ("" = the node answering) for range "1h" or "24h". */
    suspend fun metrics(node: String, range: String): Metrics =
        call("GET", "/api/metrics?node=$node&range=$range", null, Metrics.serializer())!!

    suspend fun saveSnmp(s: Snmp) { send("PUT", "/api/snmp", enc(Snmp.serializer(), s)) }
    suspend fun snmpTest(): TrapTestResult = call("POST", "/api/snmp/test", null, TrapTestResult.serializer())!!

    suspend fun firmware(): UpgradeStatus = call("GET", "/api/firmware", null, UpgradeStatus.serializer())!!
    suspend fun discardFirmware() { send("DELETE", "/api/firmware", null) }
    /** Starts the rollout now, or at [at] (RFC 3339) when given. */
    suspend fun startUpgrade(includeSelf: Boolean, at: String? = null): UpgradeStatus =
        call("POST", "/api/firmware/upgrade", enc(UpgradeStart.serializer(), UpgradeStart(includeSelf, at)), UpgradeStatus.serializer())!!
    suspend fun cancelUpgrade(): UpgradeStatus = call("POST", "/api/firmware/cancel", null, UpgradeStatus.serializer())!!

    /**
     * Streams a firmware image to the primary as the raw request body.
     * [open] is called once; [progress] gets bytes sent so far.
     */
    suspend fun uploadFirmware(name: String, size: Long, open: () -> InputStream, progress: (Long) -> Unit): FirmwareImage =
        withContext(Dispatchers.IO) {
            val body = object : RequestBody() {
                override fun contentType() = OCTETS
                override fun contentLength() = size
                override fun writeTo(sink: BufferedSink) {
                    open().use { input ->
                        val buf = ByteArray(64 * 1024)
                        var sent = 0L
                        while (true) {
                            val n = input.read(buf)
                            if (n < 0) break
                            sink.write(buf, 0, n)
                            sent += n
                            progress(sent)
                        }
                    }
                }
            }
            val url = base.newBuilder().encodedPath("/api/firmware").addQueryParameter("name", name).build()
            val req = Request.Builder().url(url).put(body).header("X-Trellis", "1").header("Accept", "application/json").build()
            uploadClient.newCall(req).execute().use { resp ->
                val text = resp.body?.string().orEmpty()
                if (!resp.isSuccessful) {
                    val msg = runCatching { TrellisJson.decodeFromString(ErrorBody.serializer(), text).error }
                        .getOrNull().takeUnless { it.isNullOrBlank() } ?: "HTTP ${resp.code}"
                    throw ApiException(resp.code, msg)
                }
                TrellisJson.decodeFromString(FirmwareImage.serializer(), text)
            }
        }

    /**
     * Writes a diagnostic bundle (.tar.gz) to [out]: [node] is a node ID,
     * "all" for every node (primary only), or null for the node answering.
     * Returns the bytes written.
     */
    suspend fun downloadDiag(node: String?, out: OutputStream): Long = withContext(Dispatchers.IO) {
        val url = base.newBuilder().encodedPath("/api/diag").apply { if (node != null) addQueryParameter("node", node) }.build()
        val req = Request.Builder().url(url).get().header("X-Trellis", "1").build()
        diagClient.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) {
                val text = resp.body?.string().orEmpty()
                val msg = runCatching { TrellisJson.decodeFromString(ErrorBody.serializer(), text).error }
                    .getOrNull().takeUnless { it.isNullOrBlank() } ?: "HTTP ${resp.code}"
                throw ApiException(resp.code, msg)
            }
            resp.body!!.byteStream().use { it.copyTo(out) }
        }
    }

    suspend fun promote(): Info = call("POST", "/api/promote", null, Info.serializer())!!
    suspend fun leave(): Info = call("POST", "/api/leave", null, Info.serializer())!!

    companion object {
        private val JSON = "application/json".toMediaType()
        private val OCTETS = "application/octet-stream".toMediaType()

        /** Accepts "10.0.0.5", "node.lan:8443", "https://x/" and similar. */
        fun normalize(host: String): HttpUrl {
            var h = host.trim().removeSuffix("/")
            require(h.isNotEmpty()) { "Enter the node's address" }
            h = when {
                h.startsWith("https://") -> h
                h.startsWith("http://") -> "https://" + h.removePrefix("http://")
                else -> "https://$h"
            }
            return h.toHttpUrl().newBuilder().encodedPath("/").query(null).fragment(null).build()
        }
    }
}
