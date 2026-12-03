package dev.skald.keyboard

import java.io.ByteArrayInputStream
import java.io.File
import java.io.IOException
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

class ModelsTest {
    @get:Rule val temporary = TemporaryFolder()
    private val dir get() = temporary.root
    private val content = "abcdefgh".toByteArray()
    private val model = ModelFile(
        "model.onnx", "https://example.invalid/model.onnx",
        "9c56cc51b374c3ba189210d5b6d4bf57790d351c96c47c02190ecf1e430635ab", 8,
    )
    private val part get() = File(dir, "${model.name}.part")
    private val final get() = File(dir, model.name)

    @Test fun missingListsWrongSize() {
        val model = Models.stt.first()
        val path = File(dir, model.name)
        path.writeText("short")
        assertTrue(model in Models.missing(dir))

        java.io.RandomAccessFile(path, "rw").use { it.setLength(model.size) }
        assertEquals(Models.stt.drop(1), Models.missing(dir))
    }

    @Test fun fetchVerifiesAndRenames() {
        val status = fetch { url, offset ->
            assertEquals(model.url, url)
            assertEquals(0L, offset)
            response(200)
        }
        assertEquals("done", status)
        assertArrayEquals(content, final.readBytes())
        assertFalse(part.exists())
    }

    @Test fun fetchResumesOn206() {
        part.writeBytes(content.copyOfRange(0, 4))
        fetch { _, offset ->
            assertEquals(4L, offset)
            response(206, 4, content.copyOfRange(4, 8))
        }
        assertArrayEquals(content, final.readBytes())
    }

    @Test fun fetchRestartsOn200() {
        part.writeBytes("junk".toByteArray())
        fetch { _, offset ->
            assertEquals(4L, offset)
            response(200)
        }
        assertArrayEquals(content, final.readBytes())
    }

    @Test fun fetch416VerifiesPart() {
        part.writeBytes(content)
        fetch { _, offset ->
            assertEquals(8L, offset)
            response(416, bytes = byteArrayOf())
        }
        assertArrayEquals(content, final.readBytes())
        assertFalse(part.exists())
    }

    @Test fun fetchKeepsPartOnTruncatedBody() {
        val prefix = content.copyOfRange(0, 4)
        assertThrows(IOException::class.java) {
            fetch { _, _ -> response(200, bytes = prefix) }
        }
        assertArrayEquals(prefix, part.readBytes())
        assertFalse(final.exists())
    }

    @Test fun fetchRejectsBadHash() {
        val wrong = "xbcdxfgh".toByteArray()
        part.writeBytes(wrong)
        val error = assertThrows(IOException::class.java) {
            fetch { _, _ -> response(416, bytes = byteArrayOf()) }
        }
        assertTrue(error.message.orEmpty().contains(model.sha256))
        assertTrue(error.message.orEmpty().contains(
            "e4f4634733f3d8941772d17b663e90d3fcb649a957b6725774ff570573a5ade2",
        ))
        assertFalse(part.exists())
        assertFalse(final.exists())
    }

    @Test fun fetchRejectsUnexpectedRangeStart() {
        val prefix = content.copyOfRange(0, 4)
        part.writeBytes(prefix)
        assertThrows(IOException::class.java) {
            fetch { _, _ -> response(206, 3, content.copyOfRange(3, 8)) }
        }
        assertArrayEquals(prefix, part.readBytes())
        assertFalse(final.exists())
    }

    @Test fun fetchStopsOnCancel() {
        val firstChunk = ByteArray(1024 * 1024)
        val large = model.copy(size = firstChunk.size + 1L)
        var cancelled = false
        var closed = false
        val body = object : ByteArrayInputStream(firstChunk + 1.toByte()) {
            override fun close() { closed = true }
        }

        fetchOne(large, dir, { _, _ -> Response(200, null, body) }, { true }, { cancelled }) {
            if (it > 0) cancelled = true
        }

        assertTrue(closed)
        assertArrayEquals(firstChunk, part.readBytes())
        assertFalse(final.exists())
    }

    @Test fun fetchWaitsWhenNotAllowed() {
        val status = fetch(allowed = { false }) { _, _ -> throw AssertionError("opened disallowed download") }
        assertEquals("waiting-wifi", status)
        assertFalse(part.exists())
        assertFalse(final.exists())
    }

    @Test fun fetchWaitsWhenConsentChangesBetweenChunks() {
        val firstChunk = ByteArray(1024 * 1024)
        val large = model.copy(size = firstChunk.size + 1L)
        var allowed = true
        val status = fetchOne(
            large, dir, { _, _ -> response(200, bytes = firstChunk + 1.toByte()) }, { allowed }, { false },
        ) {
            if (it > 0) allowed = false
        }
        assertEquals("waiting-wifi", status)
        assertArrayEquals(firstChunk, part.readBytes())
        assertFalse(final.exists())
    }

    @Test fun sameLengthCorruptionNeedsRepair() {
        final.writeBytes(content)
        assertTrue(pendingModels(dir, listOf(model)) { false }.isEmpty())
        final.writeBytes("xbcdxfgh".toByteArray())
        assertEquals(listOf(model), pendingModels(dir, listOf(model)) { false })
        assertEquals("done", fetch { _, _ -> response(200) })
        assertArrayEquals(content, final.readBytes())
    }

    @Test fun startTwiceRunsOnce() {
        val opened = CountDownLatch(1)
        val release = CountDownLatch(1)
        val finished = CountDownLatch(1)
        val calls = AtomicInteger()
        val open = { _: String, _: Long ->
            calls.incrementAndGet()
            opened.countDown()
            check(release.await(5, TimeUnit.SECONDS))
            throw IOException("test stop")
        }
        Downloader.listener = { _, _, state ->
            if (state == "failed:test stop") finished.countDown()
        }
        try {
            Downloader.start(dir, open) { true }
            assertTrue(opened.await(5, TimeUnit.SECONDS))
            Downloader.start(dir, open) { true }
            release.countDown()
            assertTrue(finished.await(5, TimeUnit.SECONDS))
            assertEquals(1, calls.get())
        } finally {
            release.countDown()
            Downloader.listener = null
            Downloader.cancel()
        }
    }

    private fun fetch(
        allowed: () -> Boolean = { true },
        open: (String, Long) -> Response,
    ) = fetchOne(model, dir, open, allowed, { false }) {}

    private fun response(code: Int, rangeStart: Long? = null, bytes: ByteArray = content) =
        Response(code, rangeStart, ByteArrayInputStream(bytes))
}
