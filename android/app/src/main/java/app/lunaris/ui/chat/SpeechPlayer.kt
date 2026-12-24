package app.lunaris.ui.chat

import android.content.Context
import android.media.MediaPlayer
import java.io.File

/** 朗读：把服务端返回的 MP3 写进缓存再用 MediaPlayer 播放，新的一段会打断上一段。 */
class SpeechPlayer(private val context: Context) {
    private var player: MediaPlayer? = null

    fun play(bytes: ByteArray) {
        stop()
        val f = File(context.cacheDir, "exports/speech.mp3").apply { parentFile?.mkdirs(); writeBytes(bytes) }
        val p = MediaPlayer()
        try {
            p.setDataSource(f.path)
            p.setOnCompletionListener { it.release(); if (player === it) player = null }
            p.setOnErrorListener { mp, _, _ -> mp.release(); if (player === mp) player = null; true }
            p.prepare()
            p.start()
            player = p
        } catch (e: Exception) { // 音频格式播放器不认识时会抛出，由调用方提示
            p.release()
            throw e
        }
    }

    fun stop() {
        runCatching { player?.release() }
        player = null
    }
}
