package io.github.jad3675.trellis.net

import java.security.MessageDigest
import java.security.cert.CertificateException
import java.security.cert.X509Certificate
import javax.net.ssl.X509TrustManager

/**
 * Node identity, computed the same way as the daemon (internal/identity):
 * the first 16 bytes of SHA-256 over the certificate's SubjectPublicKeyInfo,
 * as lowercase hex. Nodes use self-signed certificates, so this ID is the
 * trust anchor, exactly as it is between nodes.
 */
fun nodeIdOf(cert: X509Certificate): String {
    val spki = cert.publicKey.encoded // X.509 SubjectPublicKeyInfo DER
    val digest = MessageDigest.getInstance("SHA-256").digest(spki)
    return digest.copyOfRange(0, 16).joinToString("") { "%02x".format(it) }
}

/** Thrown when a node presents an identity the user has not accepted yet. */
class UntrustedNodeException(val nodeId: String) :
    CertificateException("Untrusted node identity $nodeId")

/**
 * Trust on first use, pinned by node ID. [isTrusted] decides; it is
 * consulted on every handshake so newly accepted IDs apply immediately.
 */
class NodeTrustManager(private val isTrusted: (String) -> Boolean) : X509TrustManager {
    override fun checkServerTrusted(chain: Array<out X509Certificate>?, authType: String?) {
        val leaf = chain?.firstOrNull() ?: throw CertificateException("no server certificate")
        // Node certificates are self-signed; reject anything else outright.
        try {
            leaf.verify(leaf.publicKey)
        } catch (e: Exception) {
            throw CertificateException("certificate is not self-signed", e)
        }
        val id = nodeIdOf(leaf)
        if (!isTrusted(id)) throw UntrustedNodeException(id)
    }

    override fun checkClientTrusted(chain: Array<out X509Certificate>?, authType: String?) {
        throw CertificateException("client certificates are not accepted")
    }

    override fun getAcceptedIssuers(): Array<X509Certificate> = emptyArray()
}
