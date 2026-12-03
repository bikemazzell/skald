package dev.skald.keyboard

import android.net.ConnectivityManager
import java.io.ByteArrayInputStream
import java.io.File
import java.io.FileOutputStream
import java.io.FilterInputStream
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URI
import java.nio.file.Files
import java.nio.file.StandardCopyOption.ATOMIC_MOVE
import java.nio.file.StandardCopyOption.REPLACE_EXISTING
import java.security.MessageDigest
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.concurrent.thread

data class ModelFile(val name: String, val url: String, val sha256: String, val size: Long)

class Response(val code: Int, val rangeStart: Long?, val body: InputStream)

object Models {
    private const val fluid = "https://huggingface.co/FluidVoice-Labs/fluid-speech-pro-onnx/resolve/fa588e9f87f1b9ad0ca2e2d8f7eaf84dc3803581/"
    private const val sherpa = "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/"

    val stt = listOf(
        model("encoder-model.int8.onnx", "07ad77459bd3bb165c2c53e978ed1dfd64c6e129b18af2ec5ee38343be1d4451", 955592),
        model("encoder-model.int8.onnx.data", "d2f8bfbb1fa399f207cde85aa3fabee0d67f6730cb31cbf31832c10de69f9c3c", 745971712),
        model("decoder.int8.onnx", "0bd3e225124a8a90373e500f62516270fd85fdf42237aa569489b232d21cac08", 4797),
        model("decoder.int8.onnx.data", "632c3cbf59d3e52d2f7f4dda3bf8e28c045f7a3bb3dbef0f44529ba63926efaa", 47251456),
        model("joiner.int8.onnx", "c0e995b659ed5e15fc0c38408ee56cd9a03e6d3329f304c32b9d5017c8cdd381", 2754),
        model("joiner.int8.onnx.data", "7473427ab99417fae8cf7025ba11507cb5dcc223194bae2f79064dde0936d0af", 6564352),
        model("vocab.txt", "d58544679ea4bc6ac563d1f545eb7d474bd6cfa467f0a6e2c1dc1c7d37e3c35d", 93939),
        model("silero_vad.onnx", "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6", 643854, sherpa),
    )

    private fun model(name: String, sha256: String, size: Long, base: String = fluid) =
        ModelFile(name, base + name, sha256, size)

    fun missing(dir: File) = stt.filter { model ->
        val path = File(dir, model.name)
        !path.isFile || path.length() != model.size
    }
}

private const val chunkSize = 1024 * 1024
private const val full = HttpURLConnection.HTTP_OK
private const val partial = HttpURLConnection.HTTP_PARTIAL
private const val rangeUnsatisfiable = 416
private const val running = "running"
private const val waitingWifi = "waiting-wifi"
private const val done = "done"
private const val cancelledState = "failed:cancelled"

fun fetchOne(
    f: ModelFile,
    dir: File,
    open: (url: String, offset: Long) -> Response,
    allowed: () -> Boolean,
    cancelled: () -> Boolean,
    progress: (Long) -> Unit,
): String {
    if (cancelled()) return cancelledState
    if (!allowed()) return waitingWifi

    val target = File(dir, f.name)
    val part = File(dir, "${f.name}.part")
    Files.createDirectories(dir.toPath())
    val offset = part.length().takeIf { it <= f.size } ?: 0
    val buffer = ByteArray(chunkSize)
    val response = open(f.url, offset)
    response.body.use { input ->
        if (cancelled()) return cancelledState
        if (!allowed()) return waitingWifi
        if (response.code == partial && response.rangeStart != offset) {
            throw IOException("${f.name}: expected range start $offset, got ${response.rangeStart}")
        }
        when (response.code) {
            full, partial -> {
                var received = if (response.code == partial) offset else 0
                FileOutputStream(part, response.code == partial && offset > 0).use { output ->
                    progress(received)
                    while (true) {
                        if (cancelled()) return cancelledState
                        if (!allowed()) return waitingWifi
                        val count = input.read(buffer)
                        if (cancelled()) return cancelledState
                        if (count < 0) break
                        if (received + count > f.size) {
                            throw IOException("${f.name}: response exceeds ${f.size} bytes")
                        }
                        output.write(buffer, 0, count)
                        received += count
                        progress(received)
                    }
                }
            }
            rangeUnsatisfiable -> progress(offset)
            else -> throw IOException("${f.name}: HTTP ${response.code}")
        }
    }
    if (!part.isFile || part.length() != f.size) {
        throw IOException("${f.name}: expected ${f.size} bytes, got ${part.length()}")
    }

    val sha256 = hash(part, buffer, cancelled) ?: return cancelledState
    if (cancelled()) return cancelledState
    if (sha256 != f.sha256) {
        Files.delete(part.toPath())
        throw IOException("${f.name}: expected SHA-256 ${f.sha256}, got $sha256")
    }
    Files.move(part.toPath(), target.toPath(), REPLACE_EXISTING, ATOMIC_MOVE)
    return done
}

private fun hash(file: File, buffer: ByteArray, cancelled: () -> Boolean): String? {
    val digest = MessageDigest.getInstance("SHA-256")
    file.inputStream().use { input ->
        while (!cancelled()) {
            val count = input.read(buffer)
            if (count < 0) return digest.digest().joinToString("") { "%02x".format(it) }
            digest.update(buffer, 0, count)
        }
    }
    return null
}

internal fun pendingModels(dir: File, files: List<ModelFile>, cancelled: () -> Boolean): List<ModelFile> {
    val buffer = ByteArray(chunkSize)
    return files.filter { model ->
        val file = dir.resolve(model.name)
        !file.isFile || file.length() != model.size || hash(file, buffer, cancelled) != model.sha256
    }
}

private val contentRange = Regex("""bytes (\d+)-(\d+)/(\d+|\*)""", RegexOption.IGNORE_CASE)

private fun openModel(url: String, offset: Long): Response {
    val connection = URI(url).toURL().openConnection() as HttpURLConnection
    connection.connectTimeout = 30_000
    connection.readTimeout = 30_000
    connection.setRequestProperty("Accept-Encoding", "identity")
    connection.setRequestProperty("Range", "bytes=$offset-")
    try {
        val code = connection.responseCode
        val header = connection.getHeaderField("Content-Range")
        val range = header?.let { contentRange.matchEntire(it) }
        val start = range?.groupValues?.get(1)?.toLongOrNull()
        val end = range?.groupValues?.get(2)?.toLongOrNull()
        val validStart = start?.takeIf { end != null && end >= it }
        val body = if (code == full || code == partial) {
            connection.inputStream
        } else {
            connection.errorStream ?: ByteArrayInputStream(byteArrayOf())
        }
        return Response(code, validStart, object : FilterInputStream(body) {
            override fun close() {
                try {
                    super.close()
                } finally {
                    connection.disconnect()
                }
            }
        })
    } catch (error: Exception) {
        connection.disconnect()
        throw error
    }
}

object Downloader {
    private data class Update(val bytes: Long, val total: Long, val state: String)

    private var active: AtomicBoolean? = null
    private var latest: Update? = null

    @get:Synchronized
    @set:Synchronized
    var listener: ((done: Long, total: Long, state: String) -> Unit)? = null
        set(value) {
            field = value
            latest?.let { value?.invoke(it.bytes, it.total, it.state) }
        }

    @Synchronized
    fun start(dir: File, open: (url: String, offset: Long) -> Response, allowed: () -> Boolean) {
        if (active != null) return
        val stop = AtomicBoolean()
        active = stop
        thread(name = "skald-model-download") {
            val total = Models.stt.sumOf { it.size }
            var received = 0L
            var state = done
            try {
                report(0, total, running)
                val pending = pendingModels(dir, Models.stt, stop::get)
                if (stop.get()) {
                    state = cancelledState
                    return@thread
                }
                var completed = total - pending.sumOf { it.size }
                received = completed
                report(received, total, running)
                for (file in pending) {
                    state = fetchOne(file, dir, open, allowed, stop::get) { bytes ->
                        received = completed + bytes
                        report(received, total, running)
                    }
                    if (state != done) break
                    completed += file.size
                }
            } catch (error: Exception) {
                state = "failed:${error.message ?: error.javaClass.simpleName}"
            } finally {
                synchronized(this) {
                    active = null
                    report(received, total, state)
                }
            }
        }
    }

    fun start(dir: File, connectivity: ConnectivityManager, consent: () -> Boolean) {
        start(dir, ::openModel) {
            connectivity.activeNetwork != null && (!connectivity.isActiveNetworkMetered || consent())
        }
    }

    @Synchronized
    fun cancel() {
        active?.set(true)
    }

    @Synchronized
    private fun report(bytes: Long, total: Long, state: String) {
        latest = Update(bytes, total, state)
        listener?.invoke(bytes, total, state)
    }
}
