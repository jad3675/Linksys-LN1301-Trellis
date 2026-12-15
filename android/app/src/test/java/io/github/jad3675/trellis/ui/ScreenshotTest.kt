package io.github.jad3675.trellis.ui

import android.app.Application
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Surface
import androidx.compose.runtime.remember
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onRoot
import androidx.test.core.app.ApplicationProvider
import com.github.takahirom.roborazzi.captureRoboImage
import io.github.jad3675.trellis.net.DashboardView
import io.github.jad3675.trellis.net.FoundNode
import io.github.jad3675.trellis.net.Info
import io.github.jad3675.trellis.net.LocalStatus
import io.github.jad3675.trellis.net.Pending
import io.github.jad3675.trellis.net.TrellisJson
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/**
 * Renders the real screens with data captured from a daemon. Images land in
 * app/build/outputs/roborazzi when run with `recordRoborazziDebug`.
 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = "w411dp-h891dp-xxhdpi")
class ScreenshotTest {
    @get:Rule val rule = createComposeRule()

    private fun res(name: String) = javaClass.classLoader!!.getResource(name)!!.readText()

    private fun dashboard(): DashboardView {
        val v = TrellisJson.decodeFromString(DashboardView.serializer(), res("view.json"))
        // Add a pending node so the approval card is visible too.
        return v.copy(pending = listOf(Pending(id = "4a6e86f51b830b024207446ddbe24cab", name = "trellis-4a6e86f5", addr = "10.9.0.2:42530")))
    }

    private fun primary(tab: Tab, file: String) {
        val vm = AppViewModel(ApplicationProvider.getApplicationContext<Application>())
        rule.setContent {
            TrellisTheme {
                PrimaryScreen(dashboard(), UiState(tab = tab), vm, remember { SnackbarHostState() })
            }
        }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/$file.png")
    }

    @Test fun nodes() = primary(Tab.Nodes, "1-nodes")
    @Test fun wifi() = primary(Tab.Wifi, "2-wifi")
    @Test fun settings() = primary(Tab.Settings, "3-settings")

    @Test
    fun member() {
        val local = TrellisJson.decodeFromString(LocalStatus.serializer(), res("local.json"))
            .copy(role = "member", primaryName = "office", primaryUrl = "https://192.168.88.20:443/")
        rule.setContent { TrellisTheme { Surface { MemberScreen(local, false, {}, {}, {}, {}, {}) } } }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/4-member.png")
    }

    @Test
    fun trust() {
        rule.setContent {
            TrellisTheme {
                Surface { ConnectScreen("192.168.88.20", false, {}) }
                TrustDialog("f803b6da0499eb2aeb11f6e89a0cf376", "https://192.168.88.20/", {}, {})
            }
        }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/5-trust.png")
    }

    @Test
    fun discovery() {
        val found = listOf(
            FoundNode("f803b6da0499eb2aeb11f6e89a0cf376", "office", "primary", "Home", true, "192.168.88.20", 0),
            FoundNode("4a6e86f51b830b024207446ddbe24cab", "kitchen", "member", "Home", false, "192.168.88.31", 0),
            FoundNode("0d1ed3d20000000000000000000000aa", "trellis-0d1ed3d2", "seeking", "", false, "192.168.88.44", 0),
        )
        rule.setContent { TrellisTheme { Surface { ConnectScreen("", false, {}, found) } } }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/0-discovery.png")
    }

    @Test
    fun setup() {
        rule.setContent { TrellisTheme { Surface { SetupScreen(Info(name = "trellis-0d1ed3d2", role = "seeking"), false, {}, {}) } } }
        rule.onRoot().captureRoboImage("build/outputs/roborazzi/6-setup.png")
    }
}
