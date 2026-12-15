package io.github.jad3675.trellis.data

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Local app state: the node address, which node identities are trusted, and
 * (optionally) the admin password, encrypted with a non-exportable Android
 * Keystore key.
 *
 * Trust has two sources:
 *  - identities the user accepted on first contact, and
 *  - every node in the roster of a primary we already trust. A roster
 *    arrives over a pinned connection, so when the primary role moves to
 *    another node (promotion), the app follows without a new prompt.
 */
class Store(context: Context) {
    private val prefs = context.getSharedPreferences("trellis", Context.MODE_PRIVATE)

    var host: String
        get() = prefs.getString(KEY_HOST, "") ?: ""
        set(v) = prefs.edit().putString(KEY_HOST, v).apply()

    private fun accepted(): Set<String> = prefs.getStringSet(KEY_ACCEPTED, emptySet()) ?: emptySet()
    private fun roster(): Set<String> = prefs.getStringSet(KEY_ROSTER, emptySet()) ?: emptySet()

    fun isTrusted(nodeId: String): Boolean = nodeId in accepted() || nodeId in roster()

    fun accept(nodeId: String) {
        prefs.edit().putStringSet(KEY_ACCEPTED, accepted() + nodeId).apply()
    }

    fun rememberRoster(ids: Collection<String>) {
        if (ids.isNotEmpty() && ids.toSet() != roster()) {
            prefs.edit().putStringSet(KEY_ROSTER, ids.toSet()).apply()
        }
    }

    /** Forget everything: address, trust and saved password. */
    fun reset() {
        prefs.edit().clear().apply()
        runCatching { keystore().deleteEntry(KEY_ALIAS) }
    }

    var savedPassword: String?
        get() {
            val blob = prefs.getString(KEY_PASSWORD, null) ?: return null
            return runCatching {
                val raw = Base64.decode(blob, Base64.NO_WRAP)
                val iv = raw.copyOfRange(0, 12)
                val ct = raw.copyOfRange(12, raw.size)
                val c = Cipher.getInstance("AES/GCM/NoPadding")
                c.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, iv))
                String(c.doFinal(ct), Charsets.UTF_8)
            }.getOrNull()
        }
        set(v) {
            if (v == null) {
                prefs.edit().remove(KEY_PASSWORD).apply()
                return
            }
            val c = Cipher.getInstance("AES/GCM/NoPadding")
            c.init(Cipher.ENCRYPT_MODE, key())
            val blob = c.iv + c.doFinal(v.toByteArray(Charsets.UTF_8))
            prefs.edit().putString(KEY_PASSWORD, Base64.encodeToString(blob, Base64.NO_WRAP)).apply()
        }

    private fun keystore() = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }

    private fun key(): SecretKey {
        val ks = keystore()
        (ks.getKey(KEY_ALIAS, null) as? SecretKey)?.let { return it }
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        gen.init(
            KeyGenParameterSpec.Builder(KEY_ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build()
        )
        return gen.generateKey()
    }

    private companion object {
        const val KEY_HOST = "host"
        const val KEY_ACCEPTED = "accepted_ids"
        const val KEY_ROSTER = "roster_ids"
        const val KEY_PASSWORD = "password"
        const val KEY_ALIAS = "trellis-password"
    }
}
