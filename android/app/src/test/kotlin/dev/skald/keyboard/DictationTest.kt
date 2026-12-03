package dev.skald.keyboard

import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executor
import java.util.concurrent.TimeUnit.SECONDS
import org.junit.Assert.*
import org.junit.Test

class DictationTest {
    private class Queue : Executor {
        val jobs = ArrayDeque<Runnable>()
        override fun execute(task: Runnable) { jobs += task }
        fun drain() { while (jobs.isNotEmpty()) jobs.removeFirst().run() }
    }

    private class Vad : Segments {
        val calls = mutableListOf<String>()
        var pending: FloatArray? = null
        var tail: FloatArray? = null
        var speech = true
        var split = true
        var duringAccept: () -> Unit = {}
        override fun reset() { calls += "reset"; pending = null; tail = null }
        override fun accept(frame: FloatArray): Boolean {
            calls += "accept"
            if (split) pending = frame else tail = frame
            duringAccept()
            return speech
        }
        override fun flush() { calls += "flush"; pending = tail; tail = null }
        override fun next(): FloatArray? = pending.also { pending = null }
    }

    private class Rig {
        val vad = Vad()
        val intake = Queue()
        val decode = Queue()
        val events = mutableListOf<String>()
        var clock = 0L
        var recognize: (FloatArray) -> String = { " ${it.size} " }
        val dictation = Dictation(vad, Recognize { recognize(it) }, intake, decode,
            { events += "capture stopped" }, { session, text -> events += "$session:$text" },
            { session, reason -> events += "$session:$reason" }, { clock })
        fun drain() { intake.drain(); decode.drain() }
    }

    @Test fun normalStopDrainsAndFlushesOnce() {
        val r = Rig()
        val id = r.dictation.start()
        r.dictation.frame(FloatArray(8))
        r.intake.drain()
        r.vad.split = false
        r.dictation.frame(FloatArray(9))
        r.dictation.stop()
        r.dictation.stop()
        r.dictation.frame(FloatArray(33))
        assertFalse(r.dictation.active)
        assertEquals(listOf("capture stopped"), r.events)
        r.drain()
        assertEquals(listOf("capture stopped", "$id:8", "$id:9", "$id:stopped"), r.events)
        assertEquals(listOf("reset", "accept", "accept", "flush"), r.vad.calls)
    }

    @Test fun idleStopsAndDoesNotCommitBlankText() {
        val r = Rig()
        r.recognize = { " " }
        val id = r.dictation.start()
        r.vad.speech = false
        r.clock = 8000
        r.dictation.frame(FloatArray(1))
        r.drain()
        r.dictation.stop()
        assertEquals(listOf("capture stopped", "$id:idle"), r.events)
    }

    @Test fun overflowDiscardsQueuedFramesAndDecodeThenResetsOnRestart() {
        val r = Rig()
        val first = r.dictation.start()
        r.dictation.frame(FloatArray(2))
        r.intake.drain()
        r.dictation.frame(FloatArray(160_000))
        r.dictation.frame(FloatArray(1))
        assertEquals(listOf("capture stopped"), r.events)
        r.drain()
        assertEquals(listOf("capture stopped", "$first:overflow"), r.events)
        assertEquals(listOf("reset", "accept"), r.vad.calls)
        val next = r.dictation.start()
        r.dictation.frame(FloatArray(3))
        r.drain()
        assertEquals(listOf("reset", "accept", "reset", "accept"), r.vad.calls)
        assertEquals("$next:3", r.events.last())
    }

    @Test fun decodeBacklogDiscardsWaitingWork() {
        val r = Rig()
        val id = r.dictation.start()
        repeat(61) {
            r.dictation.frame(FloatArray(16_000))
            r.intake.drain()
        }
        assertEquals(listOf("capture stopped"), r.events)
        r.drain()
        assertEquals(listOf("capture stopped", "$id:backlog"), r.events)
    }

    @Test fun guardCountsContinuousSpeechOnly() {
        val r = Rig()
        r.vad.split = false
        r.dictation.start()
        r.vad.speech = false
        repeat(27) { r.dictation.frame(FloatArray(16_000)); r.drain() }
        r.vad.speech = true
        repeat(28) { r.dictation.frame(FloatArray(16_000)); r.drain() }
        assertFalse("flush" in r.vad.calls)
        r.dictation.frame(FloatArray(1))
        r.drain()
        assertEquals(1, r.vad.calls.count { it == "flush" })
    }

    @Test fun destroyWhileVadMakesSegmentWaitsForBothLanes() {
        val r = Rig()
        val id = r.dictation.start()
        r.vad.duringAccept = { r.dictation.destroy { r.events += "release" } }
        r.dictation.frame(FloatArray(2))
        r.dictation.frame(FloatArray(3))
        r.intake.drain()
        assertEquals(listOf("capture stopped"), r.events)
        r.decode.drain()
        assertEquals(listOf("capture stopped", "$id:destroyed", "release"), r.events)
        assertEquals(listOf("reset", "accept"), r.vad.calls)
    }

    @Test fun destroyDuringDecodeDropsResultAndWaitsForCall() {
        val r = Rig()
        val id = r.dictation.start()
        r.recognize = {
            r.dictation.destroy { r.events += "release" }
            assertEquals(listOf("capture stopped"), r.events)
            "unwanted"
        }
        r.dictation.frame(FloatArray(2))
        r.drain()
        r.drain()
        assertEquals(listOf("capture stopped", "$id:destroyed", "release"), r.events)
    }

    @Test fun captureFailureDiscardsTail() {
        val r = Rig()
        val id = r.dictation.start()
        r.dictation.frame(FloatArray(2))
        r.dictation.fail()
        r.drain()
        assertEquals(listOf("capture stopped", "$id:error"), r.events)
        assertTrue(r.vad.calls.isEmpty())
    }

    @Test fun callbacksFromStoppedSessionCannotChangeNextSession() {
        val r = Rig()
        val old = r.dictation.start()
        r.dictation.stop()
        r.drain()
        val current = r.dictation.start()
        r.dictation.frame(FloatArray(7), old)
        r.dictation.fail(old)
        r.dictation.frame(FloatArray(3), current)
        r.drain()
        assertTrue(r.dictation.active)
        assertEquals(listOf("capture stopped", "$old:stopped", "$current:3"), r.events)
    }

    @Test fun realFactoryUsesSeparateThreads() {
        val committed = CountDownLatch(1)
        val released = CountDownLatch(1)
        var vadThread: Thread? = null
        var decodeThread: Thread? = null
        val vad = Vad().apply { duringAccept = { vadThread = Thread.currentThread() } }
        val d = Dictation.create(vad, Recognize { decodeThread = Thread.currentThread(); "one" },
            {}, { _, _ -> committed.countDown() }, { _, _ -> }, { 0L })
        try {
            d.start()
            d.frame(FloatArray(1))
            assertTrue(committed.await(5, SECONDS))
            assertNotSame(vadThread, decodeThread)
        } finally {
            d.destroy { released.countDown() }
            assertTrue(released.await(5, SECONDS))
        }
    }

    @Test fun spacingAndStaleSessions() {
        assertEquals("hi", spaced("", "hi"))
        assertEquals(" hi", spaced("a", "hi"))
        assertEquals("hi", spaced("a\t", "hi"))
        assertTrue(acceptCommit(2, 2))
        assertFalse(acceptCommit(1, 2))
        assertFalse(acceptCommit(0, 0))
    }
}
