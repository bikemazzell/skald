package dev.skald.keyboard

import android.os.ParcelFileDescriptor
import android.os.SystemClock
import android.util.Log
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.k2fsa.sherpa.onnx.WaveReader
import java.io.File
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class EngineLoadTest {
    @Test fun decodesEnglishWithFilePaths() {
        val instrument = InstrumentationRegistry.getInstrumentation()
        val root = File(instrument.targetContext.cacheDir, "engine-test").apply { mkdirs() }
        fun copy(from: String, to: File) {
            val descriptor = instrument.uiAutomation.executeShellCommand("cat /data/local/tmp/skald/$from")
            ParcelFileDescriptor.AutoCloseInputStream(descriptor).use { input ->
                to.outputStream().use { input.copyTo(it) }
            }
        }
        for (file in Models.stt) {
            val target = File(root, file.name)
            copy("stt/${file.name}", target)
            assertEquals(file.name, file.size, target.length())
        }
        val wave = File(root, "en.wav")
        copy("en.wav", wave)
        val audio = WaveReader.readWave(wave.absolutePath)
        assertEquals(16000, audio.sampleRate)
        val start = SystemClock.elapsedRealtime()
        val engine = Engine(root)
        Log.i("SkaldEngineTest", "Load time: ${SystemClock.elapsedRealtime() - start} ms")
        try {
            val text = engine.text(audio.samples)
            val expected = "The quick brown fox jumps over the lazy dog near the river bank."
            assertTrue(text, wordErrorRate(expected, text) <= 0.15)
        } finally {
            engine.release()
        }
    }

    private fun wordErrorRate(expected: String, actual: String): Double {
        fun words(s: String) = Regex("[\\p{L}\\p{N}]+").findAll(s.lowercase()).map { it.value }.toList()
        val ref = words(expected)
        val hyp = words(actual)
        var row = IntArray(hyp.size + 1) { it }
        for ((i, word) in ref.withIndex()) {
            val next = IntArray(row.size)
            next[0] = i + 1
            for ((j, got) in hyp.withIndex()) {
                next[j + 1] = minOf(row[j + 1] + 1, next[j] + 1, row[j] + if (word == got) 0 else 1)
            }
            row = next
        }
        return row.last().toDouble() / ref.size
    }
}
