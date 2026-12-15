package io.github.jad3675.trellis.net

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate

class PinningTest {
    private fun fixtureCert(): X509Certificate =
        javaClass.classLoader!!.getResourceAsStream("node.crt")!!.use {
            CertificateFactory.getInstance("X.509").generateCertificate(it) as X509Certificate
        }

    // The fixture is a real node certificate; its ID was reported by that
    // node's daemon (see info.json). App and daemon must agree byte for byte.
    @Test
    fun nodeIdMatchesDaemon() {
        assertEquals("f803b6da0499eb2aeb11f6e89a0cf376", nodeIdOf(fixtureCert()))
    }

    @Test
    fun trustManagerPinsById() {
        val cert = fixtureCert()
        NodeTrustManager { it == "f803b6da0499eb2aeb11f6e89a0cf376" }.checkServerTrusted(arrayOf(cert), "ECDHE_ECDSA")
        val e = assertThrows(UntrustedNodeException::class.java) {
            NodeTrustManager { false }.checkServerTrusted(arrayOf(cert), "ECDHE_ECDSA")
        }
        assertEquals("f803b6da0499eb2aeb11f6e89a0cf376", e.nodeId)
    }
}
