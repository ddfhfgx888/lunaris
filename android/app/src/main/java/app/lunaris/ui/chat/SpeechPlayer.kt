package app.lunaris.ui.chat

import android.content.Context
import android.media.MediaPlayer
import android.os.Handler
import android.os.Looper
import android.speech.tts.TextToSpeech
import android.speech.tts.UtteranceProgressListener
import java.io.File
import java.util.Locale
import java.util.concurrent.atomic.AtomicInteger

/** 朗读：优先播放服务端音频；上游不可用时自动无缝回退至 Android 系统 TextToSpeech，并支持播完回调以驱动多轮连续 Live 语音通话。 */
class SpeechPlayer(private val context: Context) {
    private val main = Handler(Looper.getMainLooper())
    private val seq = AtomicInteger(0)
    @Volatile private var player: MediaPlayer? = null
    @Volatile private var activeFile: File? = null
    @Volatile private var tts: TextToSpeech? = null
    @Volatile private var ttsReady = false
    private var pendingText: String? = null
    private var pendingCallback: (() -> Unit)? = null
    private var activeTtsCallback: (() -> Unit)? = null
    private var watchdogRunnable: Runnable? = null

    private fun clearWatchdog() {
        watchdogRunnable?.let { main.removeCallbacks(it) }
        watchdogRunnable = null
    }

    private fun finishTts(token: Int) {
        if (seq.get() != token) return
        clearWatchdog()
        val cb = activeTtsCallback
        activeTtsCallback = null
        main.post { cb?.invoke() }
    }

    fun play(bytes: ByteArray, onComplete: (() -> Unit)? = null, onError: (() -> Unit)? = null) {
        stop()
        val token = seq.incrementAndGet()
        val f = File(context.cacheDir, "exports/speech_$token.mp3")
        activeFile = f
        Thread {
            try {
                f.parentFile?.mkdirs()
                f.writeBytes(bytes)
                if (seq.get() != token) {
                    f.delete()
                    return@Thread
                }
                val p = MediaPlayer()
                p.setDataSource(f.path)
                p.setOnPreparedListener { mp ->
                    if (seq.get() != token) {
                        mp.release()
                        f.delete()
                        return@setOnPreparedListener
                    }
                    mp.start()
                }
                p.setOnCompletionListener {
                    it.release()
                    if (player === it) player = null
                    if (activeFile === f) activeFile = null
                    f.delete()
                    if (seq.get() == token) main.post { onComplete?.invoke() }
                }
                p.setOnErrorListener { mp, _, _ ->
                    mp.release()
                    if (player === mp) player = null
                    if (activeFile === f) activeFile = null
                    f.delete()
                    main.post { if (seq.get() == token) (onError ?: onComplete)?.invoke() }
                    true
                }
                player = p
                p.prepareAsync()
            } catch (_: Exception) {
                f.delete()
                main.post { if (seq.get() == token) (onError ?: onComplete)?.invoke() }
            }
        }.start()
    }

    fun speakLocal(rawText: String, onComplete: (() -> Unit)? = null) {
        stop()
        val clean = stripMarkup(rawText).take(3500)
        if (clean.isBlank()) {
            main.post { onComplete?.invoke() }
            return
        }
        val token = seq.incrementAndGet()
        val existing = tts
        if (existing != null && ttsReady) {
            speakWithEngine(existing, clean, token, onComplete)
            return
        }
        pendingText = clean
        pendingCallback = onComplete
        if (existing == null) {
            tts = TextToSpeech(context.applicationContext) { status ->
                if (status == TextToSpeech.SUCCESS) {
                    ttsReady = true
                    val queued = pendingText
                    val cb = pendingCallback
                    pendingText = null
                    pendingCallback = null
                    val engine = tts
                    if (!queued.isNullOrBlank() && engine != null) {
                        speakWithEngine(engine, queued, seq.get(), cb)
                    }
                } else {
                    tts = null
                    ttsReady = false
                    val cb = pendingCallback
                    pendingText = null
                    pendingCallback = null
                    main.post { cb?.invoke() }
                }
            }
        }
    }

    private fun speakWithEngine(engine: TextToSpeech, text: String, token: Int, onComplete: (() -> Unit)?) {
        val utteranceId = "lunaris-tts-$token"
        activeTtsCallback = onComplete
        engine.setOnUtteranceProgressListener(object : UtteranceProgressListener() {
            override fun onStart(id: String?) {}
            override fun onDone(id: String?) {
                if (id == utteranceId) finishTts(token)
            }
            @Deprecated("Deprecated in Java")
            override fun onError(id: String?) {
                if (id == utteranceId) finishTts(token)
            }
            override fun onError(id: String?, errorCode: Int) {
                if (id == utteranceId) finishTts(token)
            }
        })
        val hasZh = text.any { it in '\u4e00'..'\u9fff' }
        engine.language = if (hasZh) Locale.SIMPLIFIED_CHINESE else Locale.US
        engine.setSpeechRate(1.04f)
        val res = engine.speak(text, TextToSpeech.QUEUE_FLUSH, null, utteranceId)
        if (res != TextToSpeech.SUCCESS) {
            finishTts(token)
        } else {
            // 兜底看门狗：部分国产 ROM 的 TTS 引擎偶发不回调 onDone，按字数估算最长朗读时长防止 Live 永久卡在播报态
            val estMs = (text.length * 260L + 4500L).coerceIn(5000L, 65000L)
            val wd = Runnable { finishTts(token) }
            watchdogRunnable = wd
            main.postDelayed(wd, estMs)
        }
    }

    internal fun stripMarkup(s: String): String = s
        .replace(Regex("\\[avatar:[^\\]]+]", RegexOption.IGNORE_CASE), "")
        .replace(Regex("```[\\s\\S]*?```"), " ")
        .replace(Regex("`([^`]+)`"), "$1")
        .replace(Regex("!\\[[^\\]]*]\\([^)]*\\)"), "")
        .replace(Regex("\\[([^\\]]+)]\\([^)]*\\)"), "$1")
        .replace(Regex("(?m)^#{1,6}\\s+"), "")
        .replace(Regex("[*_~>]+"), "")
        .replace(Regex("\\s+"), " ")
        .trim()

    fun stop() {
        seq.incrementAndGet()
        clearWatchdog()
        pendingText = null
        pendingCallback = null
        activeTtsCallback = null
        runCatching { player?.release() }
        player = null
        activeFile?.delete()
        activeFile = null
        runCatching { tts?.stop() }
    }

    fun release() {
        stop()
        runCatching { tts?.shutdown() }
        tts = null
        ttsReady = false
    }
}
