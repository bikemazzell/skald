package dev.skald.keyboard

import java.io.File
import java.util.concurrent.Executor
import org.junit.Assert.*
import org.junit.Test

class EngineHolderTest {
    private class Resource : Native {
        var released = 0
        override fun release() { released++ }
    }

    @Test fun failedLoadRetriesAndLoadingIsSingle() {
        val jobs = ArrayDeque<Runnable>()
        val model = Resource()
        var count = 0
        val holder = EngineHolder<Resource>({
            if (++count == 1) error("bad model")
            model
        }, Executor { jobs += it })
        holder.ensure(File("."))
        holder.ensure(File("."))
        assertEquals(1, jobs.size)
        jobs.removeFirst().run()
        assertEquals(EngineState.Failed("bad model"), holder.state)
        holder.ensure(File("."))
        jobs.removeFirst().run()
        assertEquals(EngineState.Ready(model), holder.state)
    }

    @Test fun destroyDuringLoadReleasesOnce() {
        val jobs = ArrayDeque<Runnable>()
        val model = Resource()
        val holder = EngineHolder({ model }, Executor { jobs += it })
        holder.ensure(File("."))
        holder.destroy { it() }
        assertEquals(0, model.released)
        jobs.removeFirst().run()
        assertEquals(1, model.released)
        assertEquals(EngineState.Missing, holder.state)
    }

    @Test fun destroyReadyWaitsForIdle() {
        val model = Resource()
        val holder = EngineHolder({ model }, Executor { it.run() })
        holder.ensure(File("."))
        var release: () -> Unit = {}
        holder.destroy { release = it }
        holder.destroy { it() }
        assertEquals(0, model.released)
        release()
        assertEquals(1, model.released)
    }
}
