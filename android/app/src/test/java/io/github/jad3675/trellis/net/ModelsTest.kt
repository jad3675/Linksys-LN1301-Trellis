package io.github.jad3675.trellis.net

import kotlinx.serialization.json.jsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ModelsTest {
    private fun res(name: String) = javaClass.classLoader!!.getResource(name)!!.readText()

    // Fixtures are real responses captured from a daemon.
    @Test
    fun decodesDaemonResponses() {
        val info = TrellisJson.decodeFromString(Info.serializer(), res("info.json"))
        assertEquals("primary", info.role)
        assertEquals("office", info.name)

        val view = TrellisJson.decodeFromString(DashboardView.serializer(), res("view.json"))
        assertEquals(info.node, view.self)
        assertEquals(149, view.cluster.backhaul.channel)
        assertTrue(view.cluster.ssids.isNotEmpty())
        val me = view.nodes.single { it.self }
        assertTrue(me.primary)
        assertEquals("office", me.name)

        val local = TrellisJson.decodeFromString(LocalStatus.serializer(), res("local.json"))
        assertEquals(info.node, local.node)
    }

    @Test
    fun nodeUpdateOmitsUntouchedFields() {
        val json = TrellisJson.encodeToString(NodeUpdate.serializer(), NodeUpdate(name = "kitchen"))
        val obj = TrellisJson.parseToJsonElement(json).jsonObject
        assertEquals(setOf("name"), obj.keys)
    }

    @Test
    fun settingsUsesDaemonFieldNames() {
        val s = SettingsRequest("Home", "US", true, RadioDefaults(), BackhaulSettings(149, 80, false), emptyList())
        val obj = TrellisJson.parseToJsonElement(TrellisJson.encodeToString(SettingsRequest.serializer(), s)).jsonObject
        assertEquals(setOf("name", "country", "roaming", "radios", "backhaul", "ssh_keys"), obj.keys)
        assertEquals(setOf("channel", "width", "rotate_key"), obj["backhaul"]!!.jsonObject.keys)
        assertFalse(obj.containsKey("sshKeys"))
    }
}
