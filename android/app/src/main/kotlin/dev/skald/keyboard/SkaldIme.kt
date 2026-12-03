package dev.skald.keyboard

import android.Manifest
import android.annotation.SuppressLint
import android.content.Intent
import android.content.pm.PackageManager
import android.inputmethodservice.InputMethodService
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.view.KeyEvent
import android.view.View
import android.view.inputmethod.EditorInfo
import java.io.File
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicReference

private const val RATE = 16000
internal fun modelDir(files: File) = files.resolve("models/stt")

class SkaldIme : InputMethodService() {
    private val main = Handler(Looper.getMainLooper())
    private val loader = Executors.newSingleThreadExecutor()
    private val engine = EngineHolder(::Engine, loader) { main.post { refresh() } }
    private val capture = AtomicReference<MicCapture?>()
    private var keyboard: KeyboardView? = null
    private var dictation: Dictation? = null
    private var session = 0
    private var recording = 0
    private var status: String? = null
    private var destroyed = false

    override fun onCreate() { super.onCreate(); ensureEngine() }

    override fun onCreateInputView(): View = KeyboardView(this, ::mic, ::backspace, ::enter) {
        switchToNextInputMethod(false)
    }.also { keyboard = it; refresh() }

    override fun onStartInput(attribute: EditorInfo?, restarting: Boolean) {
        super.onStartInput(attribute, restarting)
        session = 0
        dictation?.stop()
    }

    override fun onStartInputView(info: EditorInfo?, restarting: Boolean) {
        super.onStartInputView(info, restarting)
        status = null
        ensureEngine()
    }

    override fun onFinishInputView(finishingInput: Boolean) {
        keyboard?.stopRepeat()
        dictation?.stop()
        super.onFinishInputView(finishingInput)
    }

    override fun onFinishInput() {
        session = 0
        dictation?.stop()
        super.onFinishInput()
    }

    private fun ensureEngine() {
        val dir = modelDir(filesDir)
        if (Models.missing(dir).isEmpty()) engine.ensure(dir)
        refresh()
    }

    private fun permitted() = checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED

    private fun mic() {
        if (recording != 0) {
            dictation?.stop()
            refresh()
            return
        }
        val state = engine.state
        if (!permitted() || state == EngineState.Missing || state is EngineState.Failed) {
            startActivity(Intent(this, SetupActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                .putExtra(MODEL_ERROR, (state as? EngineState.Failed)?.message))
            return
        }
        val ready = state as? EngineState.Ready ?: return
        val d = dictation ?: newDictation(ready.engine).also { dictation = it }
        status = null
        val input = try {
            MicCapture.open()
        } catch (_: RuntimeException) {
            status = "Mic unavailable"
            refresh()
            return
        }
        capture.set(input)
        val id = d.start()
        recording = id
        session = id
        input.read({ d.frame(it, id) }) {
            main.post {
                if (recording == id) status = "Mic unavailable"
            }
            d.fail(id)
        }
        refresh()
    }

    private fun newDictation(model: Engine) = Dictation.create(model, model,
        stopCapture = { capture.getAndSet(null)?.stop() },
        commit = { id, phrase ->
            main.post {
                if (acceptCommit(id, session)) currentInputConnection?.let { connection ->
                    val before = connection.getTextBeforeCursor(1, 0)?.toString().orEmpty()
                    connection.commitText(spaced(before, phrase), 1)
                }
            }
        },
        ended = { id, reason ->
            main.post {
                if (id == recording) {
                    recording = 0
                    status = when (reason) {
                        "error" -> status ?: "Model error"
                        "overflow", "backlog" -> "Dictation fell behind"
                        else -> null
                    }
                    refresh()
                }
            }
        },
        now = SystemClock::elapsedRealtime,
    )

    private fun refresh() {
        if (destroyed) return
        val state = engine.state
        keyboard?.mic?.apply {
            isEnabled = state != EngineState.Loading &&
                (recording == 0 || dictation?.active == true)
            text = when {
                recording != 0 -> if (dictation?.active == true) "Listening" else "Stopping…"
                !permitted() -> "Set up Skald"
                state == EngineState.Loading -> "Loading…"
                state is EngineState.Failed -> "Model error"
                state == EngineState.Missing -> "Set up Skald"
                else -> status ?: "Tap to talk"
            }
        }
    }

    private fun backspace() {
        if (currentInputConnection?.getSelectedText(0).isNullOrEmpty()) {
            currentInputConnection?.deleteSurroundingTextInCodePoints(1, 0)
        } else currentInputConnection?.commitText("", 1)
    }

    private fun enter() {
        val flags = currentInputEditorInfo?.imeOptions ?: 0
        val action = flags and EditorInfo.IME_MASK_ACTION
        if (action > EditorInfo.IME_ACTION_NONE && flags and EditorInfo.IME_FLAG_NO_ENTER_ACTION == 0 &&
            currentInputConnection?.performEditorAction(action) == true) return
        sendDownUpKeyEvents(KeyEvent.KEYCODE_ENTER)
    }

    override fun onDestroy() {
        destroyed = true
        session = 0
        keyboard?.stopRepeat()
        engine.destroy { release -> dictation?.destroy(release) ?: release() }
        loader.shutdown()
        super.onDestroy()
    }
}

private class MicCapture private constructor(private val audio: AudioRecord) {
    @Volatile private var running = true
    private var reader: Thread? = null
    private var released = false

    @Synchronized fun read(frame: (FloatArray) -> Unit, fail: () -> Unit) {
        if (!running) return
        reader = Thread({
            val buffer = FloatArray(512)
            try {
                while (running) {
                    val count = audio.read(buffer, 0, buffer.size, AudioRecord.READ_BLOCKING)
                    if (count < 0) {
                        if (running) fail()
                        break
                    }
                    if (count > 0 && running) frame(buffer.copyOf(count))
                }
            } catch (_: RuntimeException) {
                if (running) fail()
            } finally {
                release()
            }
        }, "skald-microphone").also(Thread::start)
    }

    fun stop() {
        val thread = synchronized(this) {
            if (running) {
                running = false
                if (audio.recordingState == AudioRecord.RECORDSTATE_RECORDING) audio.stop()
            }
            reader
        }
        if (thread == null || thread == Thread.currentThread()) release() else thread.join()
    }

    @Synchronized private fun release() {
        running = false
        if (!released) {
            released = true
            audio.release()
        }
    }

    companion object {
        @SuppressLint("MissingPermission")
        fun open(): MicCapture {
            val min = AudioRecord.getMinBufferSize(RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_FLOAT)
            require(min > 0) { "Microphone format unavailable" }
            val audio = AudioRecord(MediaRecorder.AudioSource.VOICE_RECOGNITION, RATE,
                AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_FLOAT, maxOf(min, RATE * 4 / 5))
            try {
                check(audio.state == AudioRecord.STATE_INITIALIZED)
                audio.startRecording()
                check(audio.recordingState == AudioRecord.RECORDSTATE_RECORDING)
                return MicCapture(audio)
            } catch (e: RuntimeException) {
                audio.release()
                throw e
            }
        }
    }
}
