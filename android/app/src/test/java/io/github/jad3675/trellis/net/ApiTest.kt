package io.github.jad3675.trellis.net

import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.tls.HandshakeCertificates
import okhttp3.tls.HeldCertificate
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test

class ApiTest {
    private lateinit var server: MockWebServer
    private lateinit var cert: HeldCertificate

    @Before
    fun setUp() {
        // A self-signed ECDSA certificate, like a node's.
        cert = HeldCertificate.Builder().ecdsa256().commonName("trellis-test").build()
        server = MockWebServer()
        server.useHttps(HandshakeCertificates.Builder().heldCertificate(cert).build().sslSocketFactory(), false)
        server.start()
    }

    @After
    fun tearDown() = server.shutdown()

    private fun host() = "${server.hostName}:${server.port}"

    @Test
    fun firstContactReportsTheNodeId() = runBlocking {
        val api = TrellisApi(host()) { false }
        try {
            api.info()
            fail("expected an untrusted-node failure")
        } catch (e: Exception) {
            val un = e.untrustedNode()
            assertNotNull(un)
            assertEquals(nodeIdOf(cert.certificate), un!!.nodeId)
        }
    }

    @Test
    fun trustedSessionCarriesCookieAndCsrfHeader() = runBlocking {
        val id = nodeIdOf(cert.certificate)
        val api = TrellisApi(host()) { it == id }
        server.enqueue(MockResponse().setBody("""{"node":"$id","name":"office","role":"primary"}"""))
        server.enqueue(MockResponse().addHeader("Set-Cookie", "trellis_session=abc; Path=/; Secure; HttpOnly").setBody("{}"))
        server.enqueue(MockResponse().setResponseCode(400).setBody("""{"error":"ssid \"x\": passphrase must be 8 to 63 characters"}"""))

        assertEquals("primary", api.info().role)
        api.login("correct horse battery")
        try {
            api.saveSsids(listOf(Ssid(name = "x", key = "short")))
            fail("expected ApiException")
        } catch (e: ApiException) {
            assertEquals(400, e.status)
            assertEquals("ssid \"x\": passphrase must be 8 to 63 characters", e.message)
        }

        server.takeRequest() // info
        val login = server.takeRequest()
        assertEquals("1", login.getHeader("X-Trellis"))
        assertEquals("""{"password":"correct horse battery"}""", login.body.readUtf8())
        val put = server.takeRequest()
        assertEquals("PUT", put.method)
        assertEquals("/api/ssids", put.path)
        assertEquals("trellis_session=abc", put.getHeader("Cookie"))
    }

    @Test
    fun metricsQueryAndFirmwareUpload() = runBlocking {
        val id = nodeIdOf(cert.certificate)
        val api = TrellisApi(host()) { it == id }
        server.enqueue(MockResponse().setBody("""{"range":"24h","step":60,"start":1,"series":{"cpu":[1.5,null]}}"""))
        server.enqueue(MockResponse().setBody("""{"name":"trellis.bin","size":300000,"sha256":"ab","info":{"valid":true}}"""))
        server.enqueue(MockResponse().setResponseCode(409).setBody("""{"error":"an upgrade is in progress"}"""))

        val m = api.metrics("f803b6da", "24h")
        assertEquals(listOf(1.5, null), m.series["cpu"])

        val data = ByteArray(300_000) { (it % 251).toByte() }
        var last = 0L
        val img = api.uploadFirmware("trellis x.bin", data.size.toLong(), { data.inputStream() }) { last = it }
        assertEquals(true, img.info?.valid)
        assertEquals(data.size.toLong(), last)
        try {
            api.uploadFirmware("again.bin", 3, { byteArrayOf(1, 2, 3).inputStream() }) {}
            fail("expected ApiException")
        } catch (e: ApiException) {
            assertEquals(409, e.status)
            assertEquals("an upgrade is in progress", e.message)
        }

        val get = server.takeRequest()
        assertEquals("/api/metrics?node=f803b6da&range=24h", get.path)
        val put = server.takeRequest()
        assertEquals("PUT", put.method)
        assertEquals("/api/firmware?name=trellis%20x.bin", put.path)
        assertEquals("1", put.getHeader("X-Trellis"))
        assertEquals("application/octet-stream", put.getHeader("Content-Type"))
        assertEquals(data.size.toLong(), put.bodySize)
        assert(put.body.readByteArray().contentEquals(data))
    }

    @Test
    fun diagDownload() = runBlocking {
        val id = nodeIdOf(cert.certificate)
        val api = TrellisApi(host()) { it == id }
        val gz = ByteArray(200_000) { (it % 253).toByte() }
        server.enqueue(MockResponse().setHeader("Content-Type", "application/gzip").setBody(okio.Buffer().write(gz)))
        server.enqueue(MockResponse().setBody("tiny"))
        server.enqueue(MockResponse().setResponseCode(429).setBody("""{"error":"a diagnostic bundle is already being collected"}"""))

        val out = java.io.ByteArrayOutputStream()
        assertEquals(gz.size.toLong(), api.downloadDiag("all", out))
        assert(out.toByteArray().contentEquals(gz))
        api.downloadDiag(null, java.io.ByteArrayOutputStream())
        try {
            api.downloadDiag("f803b6da", java.io.ByteArrayOutputStream())
            fail("expected ApiException")
        } catch (e: ApiException) {
            assertEquals(429, e.status)
            assertEquals("a diagnostic bundle is already being collected", e.message)
        }
        assertEquals("/api/diag?node=all", server.takeRequest().path)
        assertEquals("/api/diag", server.takeRequest().path)
        assertEquals("/api/diag?node=f803b6da", server.takeRequest().path)
    }

    @Test
    fun normalizesAddresses() {
        assertEquals("https://10.0.0.5/", TrellisApi.normalize("10.0.0.5").toString())
        assertEquals("https://node.lan:8443/", TrellisApi.normalize(" http://node.lan:8443/x ").toString())
    }
}
