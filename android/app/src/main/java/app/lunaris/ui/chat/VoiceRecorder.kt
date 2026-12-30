package app.lunaris.ui.chat

import android.content.Context
import android.media.MediaRecorder
import android.os.Build
import java.io.File

/** 语音听写用的录音：AAC 编码的 m4a，16kHz 单声道，足够识别且文件很小。 */
class VoiceRecorder(private val context: Context) {
    private var recorder: MediaRecorder? = null
    private var file: File? = null

    val isRecording: Boolean get() = recorder != null

    /** 当前麦克风音量峰值（0..32767），用于 Live 语音光球律动与静音自动断句。 */
    fun maxAmplitude(): Int = runCatching { recorder?.maxAmplitude ?: 0 }.getOrDefault(0)

    fun start() {
        if (recorder != null) cancel()
        val f = File(context.cacheDir, "voice_${System.currentTimeMillis()}.m4a")
        fun tryStart(audioSource: Int): MediaRecorder {
            @Suppress("DEPRECATION")
            val r = if (Build.VERSION.SDK_INT >= 31) MediaRecorder(context) else MediaRecorder()
            try {
                r.setAudioSource(audioSource)
                r.setOutputFormat(MediaRecorder.OutputFormat.MPEG_4)
                r.setAudioEncoder(MediaRecorder.AudioEncoder.AAC)
                r.setAudioChannels(1)
                r.setAudioSamplingRate(16000)
                r.setAudioEncodingBitRate(64000)
                r.setOutputFile(f.absolutePath)
                r.prepare()
                r.start()
                return r
            } catch (e: Exception) {
                runCatching { r.release() }
                throw e
            }
        }
        val r = try {
            tryStart(MediaRecorder.AudioSource.VOICE_RECOGNITION)
        } catch (_: Exception) {
            try {
                tryStart(MediaRecorder.AudioSource.MIC)
            } catch (e: Exception) {
                f.delete()
                throw e
            }
        }
        recorder = r
        file = f
    }

    /** 停止并返回录音文件；录音太短或失败时返回 null。 */
    fun stop(): File? {
        val r = recorder ?: return null
        val f = file
        recorder = null
        file = null
        return try {
            r.stop()
            r.release()
            f
        } catch (e: RuntimeException) {
            r.release()
            f?.delete()
            null
        }
    }

    fun cancel() {
        stop()?.delete()
    }
}
