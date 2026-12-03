package dev.skald.keyboard

import java.util.concurrent.Executor
import java.util.concurrent.Executors

fun spaced(before: String, phrase: String): String =
    if (before.lastOrNull()?.isWhitespace() == false) " $phrase" else phrase

fun acceptCommit(session: Int, current: Int) = session != 0 && session == current

fun interface Recognize { fun text(samples: FloatArray): String }

interface Segments {
    fun accept(frame: FloatArray): Boolean
    fun flush()
    fun reset()
    fun next(): FloatArray?
}

class Dictation(
    private val seg: Segments,
    private val rec: Recognize,
    private val vadExec: Executor,
    private val decodeExec: Executor,
    private val stopCapture: () -> Unit,
    private val commit: (Int, String) -> Unit,
    private val ended: (Int, String) -> Unit,
    private val now: () -> Long,
    private val idleMs: Long = 8000,
    private val shutdown: () -> Unit = {},
) {
    private enum class End(val reason: String, val discard: Boolean = false) {
        STOPPED("stopped"), IDLE("idle"), OVERFLOW("overflow", true),
        BACKLOG("backlog", true), ERROR("error", true), DESTROYED("destroyed", true)
    }

    private class Session(val id: Int, var lastSpeech: Long) {
        var end: End? = null
        var waitingFrames = 0L
        var waitingSegments = 0L
        var speech = 0
    }

    private val lock = Any()
    private var current: Session? = null
    private var sequence = 0
    private var onDestroy: (() -> Unit)? = null
    val active: Boolean get() = synchronized(lock) { current?.let { it.end == null } == true }

    fun start(): Int = synchronized(lock) {
        check(current == null && onDestroy == null) { "Dictation is busy or closed" }
        val session = Session(++sequence, now())
        current = session
        vadExec.execute { native(session) { seg.reset() } }
        session.id
    }

    fun frame(frame: FloatArray, sessionId: Int? = null) {
        val overflow = synchronized(lock) {
            val session = current ?: return
            if (session.end != null || (sessionId != null && session.id != sessionId)) return
            if (session.waitingFrames + frame.size > 160_000) session else {
                session.waitingFrames += frame.size
                vadExec.execute {
                    synchronized(lock) { session.waitingFrames -= frame.size }
                    native(session) { feed(session, frame) }
                }
                null
            }
        }
        overflow?.let { end(it, End.OVERFLOW) }
    }

    fun stop() = finish(End.STOPPED)
    fun fail(sessionId: Int? = null) = finish(End.ERROR, sessionId)

    fun destroy(release: () -> Unit = {}) {
        val session = synchronized(lock) {
            if (onDestroy != null) return
            onDestroy = release
            current
        }
        if (session == null) {
            shutdown()
            release()
        } else end(session, End.DESTROYED)
    }

    private fun finish(reason: End, sessionId: Int? = null) {
        synchronized(lock) { current }?.takeIf { sessionId == null || it.id == sessionId }?.let { end(it, reason) }
    }

    private fun end(session: Session, reason: End) {
        synchronized(lock) {
            if (current !== session) return
            val previous = session.end
            if (previous != null) {
                if (reason.discard && (!previous.discard || reason == End.DESTROYED)) session.end = reason
                return
            }
            session.end = reason
        }
        try {
            stopCapture()
        } finally {
            vadExec.execute {
                native(session) { seg.flush(); pull(session) }
                decodeExec.execute {
                    val (end, release) = synchronized(lock) {
                        current = null
                        (session.end ?: reason) to onDestroy
                    }
                    try {
                        ended(session.id, end.reason)
                    } finally {
                        if (release != null) {
                            shutdown()
                            release()
                        }
                    }
                }
            }
        }
    }

    private fun feed(session: Session, frame: FloatArray) {
        val speech = seg.accept(frame)
        if (discard(session)) return
        if (speech) {
            session.lastSpeech = now()
            session.speech += frame.size
        } else {
            session.speech = 0
        }
        pull(session)
        if (discard(session)) return
        if (session.speech > 448_000) {
            seg.flush()
            session.speech = 0
            pull(session)
        }
        if (!speech && now() - session.lastSpeech >= idleMs) end(session, End.IDLE)
    }

    private fun pull(session: Session) {
        while (!discard(session)) {
            val samples = seg.next() ?: return
            session.speech = 0
            if (samples.isEmpty()) continue
            val queued = synchronized(lock) {
                if (session.end?.discard == true) return
                if (session.waitingSegments + samples.size > 960_000) false else {
                    session.waitingSegments += samples.size
                    decodeExec.execute {
                        synchronized(lock) { session.waitingSegments -= samples.size }
                        native(session) {
                            val text = rec.text(samples).trim()
                            synchronized(lock) {
                                if (session.end?.discard != true && text.isNotEmpty()) commit(session.id, text)
                            }
                        }
                    }
                    true
                }
            }
            if (!queued) {
                end(session, End.BACKLOG)
                return
            }
        }
    }

    private fun discard(session: Session) = synchronized(lock) { session.end?.discard == true }

    private fun native(session: Session, action: () -> Unit) {
        if (discard(session)) return
        try {
            action()
        } catch (_: Exception) {
            end(session, End.ERROR)
        }
    }

    companion object {
        fun create(seg: Segments, rec: Recognize, stopCapture: () -> Unit,
                   commit: (Int, String) -> Unit, ended: (Int, String) -> Unit, now: () -> Long): Dictation {
            val vad = Executors.newSingleThreadExecutor()
            val decode = Executors.newSingleThreadExecutor()
            return Dictation(seg, rec, vad, decode, stopCapture, commit, ended, now,
                shutdown = { vad.shutdown(); decode.shutdown() })
        }
    }
}
