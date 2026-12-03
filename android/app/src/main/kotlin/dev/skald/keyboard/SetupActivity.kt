package dev.skald.keyboard

import android.Manifest
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.net.ConnectivityManager
import android.os.Bundle
import android.provider.Settings
import android.view.WindowManager
import android.view.inputmethod.InputMethodManager
import android.widget.Button
import android.widget.CheckBox
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.ScrollView
import android.widget.TextView

internal const val MODEL_ERROR = "dev.skald.keyboard.MODEL_ERROR"

class SetupActivity : Activity() {
    private lateinit var enable: Button
    private lateinit var permission: Button
    private lateinit var download: Button
    private lateinit var progress: ProgressBar
    private lateinit var status: TextView
    private var watching = false
    private var downloadState = ""
    private val preferences get() = getSharedPreferences("skald", MODE_PRIVATE)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        val content = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            val padding = (16 * resources.displayMetrics.density).toInt()
            setPadding(padding, padding, padding, padding)
        }
        fun button(label: String, action: () -> Unit) = Button(this).apply {
            text = label
            setOnClickListener { action() }
            content.addView(this)
        }
        enable = button("Enable Skald Keyboard") { startActivity(Intent(Settings.ACTION_INPUT_METHOD_SETTINGS)) }
        permission = button("Allow microphone") { requestPermissions(arrayOf(Manifest.permission.RECORD_AUDIO), 1) }
        download = button("Download or repair (800 MB)", ::startDownload)
        content.addView(CheckBox(this).apply {
            text = "Allow mobile data"
            isChecked = preferences.getBoolean("mobile", false)
            setOnCheckedChangeListener { _, allowed ->
                preferences.edit().putBoolean("mobile", allowed).apply()
                if (allowed && downloadState == "waiting-wifi") startDownload()
            }
        })
        progress = ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal).apply {
            max = 1000
            content.addView(this)
        }
        status = TextView(this).also { content.addView(it) }
        intent.getStringExtra(MODEL_ERROR)?.let { message ->
            content.addView(TextView(this).apply { text = message })
        }
        content.addView(TextView(this).apply { text = "Speech model: Fluid Speech Pro by FluidVoice (CC BY 4.0)." })
        setContentView(ScrollView(this).apply { addView(content) })
    }

    override fun onStart() {
        super.onStart()
        watching = true
        Downloader.listener = { done, total, state -> runOnUiThread {
            if (watching) showProgress(done, total, state)
        } }
    }

    override fun onResume() { super.onResume(); refresh() }

    override fun onStop() {
        watching = false
        Downloader.listener = null
        super.onStop()
    }

    override fun onRequestPermissionsResult(requestCode: Int, permissions: Array<out String>, grantResults: IntArray) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        refresh()
    }

    private fun refresh() {
        val keyboard = getSystemService(InputMethodManager::class.java).enabledInputMethodList
        val enabled = keyboard.any { it.packageName == packageName }
        enable.text = if (enabled) "Skald Keyboard enabled" else "Enable Skald Keyboard"
        enable.isEnabled = !enabled
        val allowed = checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED
        permission.text = if (allowed) "Microphone allowed" else "Allow microphone"
        permission.isEnabled = !allowed
    }

    private fun startDownload() {
        val prefs = preferences
        Downloader.start(modelDir(filesDir), getSystemService(ConnectivityManager::class.java)) {
            prefs.getBoolean("mobile", false)
        }
    }

    private fun showProgress(done: Long, total: Long, state: String) {
        downloadState = state
        if (total > 0) progress.progress = (done * 1000 / total).toInt()
        download.isEnabled = state != "running"
        status.text = when {
            state == "waiting-wifi" -> "Waiting for Wi-Fi. Tap Download to resume."
            state == "running" -> "Checking or downloading the speech model…"
            state == "done" -> "Speech model ready"
            state.startsWith("failed:") -> state.substringAfter(':')
            else -> ""
        }
    }
}
