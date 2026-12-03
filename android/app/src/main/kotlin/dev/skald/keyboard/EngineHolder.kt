package dev.skald.keyboard

import java.io.File
import java.util.concurrent.Executor

interface Native { fun release() }

sealed interface EngineState<out T> {
    data object Missing : EngineState<Nothing>
    data object Loading : EngineState<Nothing>
    data class Ready<T>(val engine: T) : EngineState<T>
    data class Failed(val message: String) : EngineState<Nothing>
}

class EngineHolder<T : Native>(
    private val load: (File) -> T,
    private val exec: Executor,
    private val changed: () -> Unit = {},
) {
    private val lock = Any()
    @Volatile var state: EngineState<T> = EngineState.Missing
        private set
    private var destroyed = false

    fun ensure(dir: File) {
        synchronized(lock) {
            if (destroyed || state is EngineState.Ready || state == EngineState.Loading) return
            state = EngineState.Loading
        }
        exec.execute {
            val result = try {
                EngineState.Ready(load(dir))
            } catch (e: Exception) {
                EngineState.Failed(e.message ?: e.javaClass.simpleName)
            } catch (e: LinkageError) {
                EngineState.Failed(e.message ?: e.javaClass.simpleName)
            }
            synchronized(lock) {
                if (!destroyed) state = result
                else if (result is EngineState.Ready) result.engine.release()
            }
            changed()
        }
        changed()
    }

    fun destroy(whenIdle: (() -> Unit) -> Unit) {
        val engine = synchronized(lock) {
            if (destroyed) return
            destroyed = true
            (state as? EngineState.Ready)?.engine.also { state = EngineState.Missing }
        }
        if (engine != null) whenIdle { engine.release() }
    }
}
