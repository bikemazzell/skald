package dev.skald.keyboard

import android.annotation.SuppressLint
import android.content.Context
import android.view.MotionEvent
import android.widget.Button
import android.widget.LinearLayout

@SuppressLint("ClickableViewAccessibility")
class KeyboardView(context: Context, talk: () -> Unit, erase: () -> Unit, enter: () -> Unit, next: () -> Unit) :
    LinearLayout(context) {
    private val repeatErase = object : Runnable {
        override fun run() { erase(); postDelayed(this, 50) }
    }

    val mic = Button(context).apply { setOnClickListener { talk() } }

    init {
        val height = (56 * resources.displayMetrics.density).toInt()
        addView(mic, LayoutParams(0, height, 1f))
        addView(key("⌫", "Backspace", erase).apply {
            setOnLongClickListener { repeatErase.run(); true }
            setOnTouchListener { _, event ->
                if (event.action == MotionEvent.ACTION_UP || event.action == MotionEvent.ACTION_CANCEL) stopRepeat()
                false
            }
        }, LayoutParams(LayoutParams.WRAP_CONTENT, height))
        addView(key("↵", "Enter", enter), LayoutParams(LayoutParams.WRAP_CONTENT, height))
        addView(key("◎", "Switch keyboard", next), LayoutParams(LayoutParams.WRAP_CONTENT, height))
    }

    private fun key(label: String, description: String, action: () -> Unit) = Button(context).apply {
        text = label
        contentDescription = description
        setOnClickListener { action() }
        minimumWidth = 0
        minWidth = 0
    }

    fun stopRepeat() { removeCallbacks(repeatErase) }

    override fun onDetachedFromWindow() { stopRepeat(); super.onDetachedFromWindow() }
}
