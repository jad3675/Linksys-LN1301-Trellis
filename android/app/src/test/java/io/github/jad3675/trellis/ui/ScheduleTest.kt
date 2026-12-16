package io.github.jad3675.trellis.ui

import java.time.ZoneId
import java.time.ZonedDateTime
import org.junit.Assert.assertEquals
import org.junit.Test

class ScheduleTest {
    private val ny = ZoneId.of("America/New_York")

    @Test
    fun nextAtIsTonightOrTomorrow() {
        val morning = ZonedDateTime.of(2026, 12, 16, 8, 0, 0, 0, ny)
        assertEquals(ZonedDateTime.of(2026, 12, 17, 3, 0, 0, 0, ny).toInstant(), nextAt(3, 0, morning))
        val evening = ZonedDateTime.of(2026, 12, 16, 22, 0, 0, 0, ny)
        assertEquals(ZonedDateTime.of(2026, 12, 16, 23, 30, 0, 0, ny).toInstant(), nextAt(23, 30, evening))
        // Exactly now counts as passed.
        assertEquals(ZonedDateTime.of(2026, 12, 17, 22, 0, 0, 0, ny).toInstant(), nextAt(22, 0, evening))
    }

    @Test
    fun nextAtAcrossDaylightSavingEnd() {
        // 2026-11-01 01:30 happens twice in New York; the answer must still be a real future instant.
        val before = ZonedDateTime.of(2026, 10, 31, 23, 0, 0, 0, ny)
        assertEquals(ZonedDateTime.of(2026, 11, 1, 3, 0, 0, 0, ny).toInstant(), nextAt(3, 0, before))
    }

    @Test
    fun linkRateWording() {
        assertEquals("865 Mb/s", linkRateText(864.6, false, 0))
        assertEquals("idle", linkRateText(0.0, true, 0))
        assertEquals("idle · 1201 Mb/s", linkRateText(1200.9, true, 60))
        assertEquals(true, linkRateText(1200.9, true, 7200).startsWith("idle · 1201 Mb/s, 2h"))
    }
}
