package dev.skald.keyboard

import com.k2fsa.sherpa.onnx.FeatureConfig
import com.k2fsa.sherpa.onnx.OfflineModelConfig
import com.k2fsa.sherpa.onnx.OfflineRecognizer
import com.k2fsa.sherpa.onnx.OfflineRecognizerConfig
import com.k2fsa.sherpa.onnx.OfflineTransducerModelConfig
import com.k2fsa.sherpa.onnx.SileroVadModelConfig
import com.k2fsa.sherpa.onnx.Vad
import com.k2fsa.sherpa.onnx.VadModelConfig
import java.io.File

class Engine(dir: File) : Recognize, Segments, Native {
    private fun File.path(name: String) = resolve(name).absolutePath

    private val rec = OfflineRecognizer(null, OfflineRecognizerConfig(
        featConfig = FeatureConfig(sampleRate = 16000, featureDim = 128),
        modelConfig = OfflineModelConfig(
            transducer = OfflineTransducerModelConfig(
                encoder = dir.path("encoder-model.int8.onnx"),
                decoder = dir.path("decoder.int8.onnx"),
                joiner = dir.path("joiner.int8.onnx"),
            ),
            tokens = dir.path("vocab.txt"), modelType = "nemo_transducer", numThreads = 4,
        ),
        decodingMethod = "greedy_search",
    ))
    private val vad = try {
        Vad(null, VadModelConfig(
            sileroVadModelConfig = SileroVadModelConfig(
                model = dir.path("silero_vad.onnx"), threshold = 0.5f,
                minSilenceDuration = 0.35f, minSpeechDuration = 0.25f,
                maxSpeechDuration = 15f, windowSize = 512,
            ),
            sampleRate = 16000, numThreads = 1,
        ))
    } catch (e: Throwable) {
        rec.release()
        throw e
    }

    override fun text(samples: FloatArray): String {
        val stream = rec.createStream()
        try {
            stream.acceptWaveform(samples, 16000)
            rec.decode(stream)
            return rec.getResult(stream).text
        } finally {
            stream.release()
        }
    }

    override fun accept(frame: FloatArray): Boolean {
        vad.acceptWaveform(frame)
        return vad.isSpeechDetected()
    }
    override fun flush() = vad.flush()
    override fun reset() = vad.reset()
    override fun next(): FloatArray? = if (vad.empty()) null else vad.front().samples.also { vad.pop() }
    override fun release() {
        try { vad.release() } finally { rec.release() }
    }
}
