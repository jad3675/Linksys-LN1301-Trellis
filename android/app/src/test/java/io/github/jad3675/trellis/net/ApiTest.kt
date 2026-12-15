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
    fun normalizesAddresses() {
        assertEquals("https://10.0.0.5/", TrellisApi.normalize("10.0.0.5").toString())
        assertEquals("https://node.lan:8443/", TrellisApi.normalize(" http://node.lan:8443/x ").toString())
    }
}
