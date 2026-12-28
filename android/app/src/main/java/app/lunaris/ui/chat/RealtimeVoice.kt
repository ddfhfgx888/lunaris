package app.lunaris.ui.chat

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Bundle
import android.speech.RecognitionListener
import android.speech.RecognizerIntent
import android.speech.SpeechRecognizer
import android.webkit.JavascriptInterface
import android.webkit.PermissionRequest
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.CallEnd
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.GraphicEq
import androidx.compose.material.icons.outlined.Mic
import androidx.compose.material.icons.outlined.MicOff
import androidx.compose.material.icons.outlined.Subtitles
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.core.content.ContextCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import app.lunaris.i18n.tr
import app.lunaris.ui.components.pressable
import app.lunaris.ui.theme.LunarisTheme
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.util.Locale

private enum class LivePhase { Listening, Transcribing, Thinking, Speaking, Paused }

// Optional WebRTC fallback when user explicitly toggles native OpenAI Realtime mode
private const val ORIGIN = "https://voice.lunaris.invalid/"
private const val WEBRTC_PAGE = """
<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; media-src blob:">
<audio autoplay></audio><script>
const peer=new RTCPeerConnection();
peer.onconnectionstatechange=()=>Native.status(peer.connectionState);
peer.ontrack=e=>{document.querySelector('audio').srcObject=e.streams[0]||new MediaStream([e.track])};
navigator.mediaDevices.getUserMedia({audio:true}).then(async mic=>{
  peer.addTrack(mic.getAudioTracks()[0],mic);
  peer.createDataChannel('oai-events');
  const offer=await peer.createOffer();
  await peer.setLocalDescription(offer);
  Native.offer(offer.sdp);
}).catch(()=>Native.status('failed'));
function answer(sdp){peer.setRemoteDescription({type:'answer',sdp}).catch(()=>Native.status('failed'))}
</script>
"""

/**
 * 全屏连续 Live 语音对话（仿 ChatGPT Advanced Voice）：
 * - 优先使用 Android 原生 SpeechRecognizer（实时流式转写 + 自动停顿断句），
 *   若设备无系统语音识别服务或报错，自动无缝切换至本地录音 + 静音检测（VAD）+ /api/v1/transcribe；
 * - 回复流式落入当前对话并以字幕展示，优先服务端 TTS 朗读，失败自动回退至本机 Android TextToSpeech；
 * - 播报完毕后自动重新开始聆听，实现真正的多轮连续免提对话，并支持随时点击光球打断（Barge-in）。
 */
@Composable
fun LiveVoiceDialog(
    state: ChatUiState,
    vm: ChatViewModel,
    speech: SpeechPlayer,
    transcribeAvailable: Boolean,
    realtimeModel: String,
    onClose: () -> Unit,
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val c = LunarisTheme.colors

    var hasMicPerm by remember {
        mutableStateOf(
            ContextCompat.checkSelfPermission(context, Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED,
        )
    }
    var permDenied by remember { mutableStateOf(false) }
    val permLauncher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        hasMicPerm = granted
        permDenied = !granted
    }

    LaunchedEffect(Unit) {
        if (!hasMicPerm) permLauncher.launch(Manifest.permission.RECORD_AUDIO)
    }

    var useWebRtc by remember { mutableStateOf(false) }
    var phase by remember { mutableStateOf(LivePhase.Listening) }
    var muted by remember { mutableStateOf(false) }
    var showCaptions by remember { mutableStateOf(true) }
    var statusError by remember { mutableStateOf<String?>(null) }
    var userCaption by remember { mutableStateOf("") }
    var aiCaption by remember { mutableStateOf("") }
    var audioLevel by remember { mutableFloatStateOf(0f) }
    var turnCounter by remember { mutableIntStateOf(0) }
    var pendingReplyForPrompt by remember { mutableStateOf<String?>(null) }
    var forceRecorderMode by remember { mutableStateOf(!SpeechRecognizer.isRecognitionAvailable(context)) }
    var listenNonce by remember { mutableIntStateOf(0) }

    val liveRecorder = remember { VoiceRecorder(context) }
    var recognizer by remember { mutableStateOf<SpeechRecognizer?>(null) }

    fun stopListeningResources() {
        runCatching { recognizer?.cancel() }
        runCatching { recognizer?.destroy() }
        recognizer = null
        liveRecorder.cancel()
        audioLevel = 0f
    }

    fun shutdownAll() {
        stopListeningResources()
        speech.stop()
        pendingReplyForPrompt = null
    }

    DisposableEffect(lifecycle) {
        val obs = LifecycleEventObserver { _, e ->
            if (e == Lifecycle.Event.ON_STOP) {
                shutdownAll()
                onClose()
            }
        }
        lifecycle.addObserver(obs)
        onDispose {
            lifecycle.removeObserver(obs)
            shutdownAll()
        }
    }

    fun submitSpokenTurn(text: String) {
        val clean = text.trim()
        if (clean.isEmpty()) {
            if (!muted) {
                phase = LivePhase.Listening
                listenNonce++
            }
            return
        }
        stopListeningResources()
        speech.stop()
        statusError = null
        userCaption = clean
        aiCaption = ""
        pendingReplyForPrompt = clean
        turnCounter++
        phase = LivePhase.Thinking
        vm.send(clean)
    }

    fun finishRecorderAndSend() {
        val f = liveRecorder.stop()
        audioLevel = 0f
        if (f == null) {
            if (!muted) {
                phase = LivePhase.Listening
                listenNonce++
            }
            return
        }
        phase = LivePhase.Transcribing
        scope.launch {
            val bytes = withContext(Dispatchers.IO) { f.readBytes().also { f.delete() } }
            if (bytes.size < 1600) {
                if (!muted) {
                    phase = LivePhase.Listening
                    listenNonce++
                }
                return@launch
            }
            var delivered = false
            vm.dictate("live.m4a", "audio/mp4", bytes) { text ->
                delivered = true
                if (text.isNotBlank()) {
                    submitSpokenTurn(text)
                } else if (!muted) {
                    phase = LivePhase.Listening
                    listenNonce++
                }
            }
            delay(15000)
            if (!delivered && phase == LivePhase.Transcribing && !muted) {
                statusError = tr("语音识别超时，请再说一次")
                phase = LivePhase.Listening
                listenNonce++
            }
        }
    }

    // 监听当前轮次流式回复，实时刷新字幕并在结束后语音播报 + 自动进入下一轮聆听
    val lastMsg = state.path.lastOrNull()
    LaunchedEffect(state.busy, lastMsg?.id, lastMsg?.content?.text, pendingReplyForPrompt) {
        val prompt = pendingReplyForPrompt ?: return@LaunchedEffect
        val assistant = state.path.lastOrNull()?.takeIf { it.role == "assistant" }
        val prevUser = state.path.dropLast(1).lastOrNull()
        val matchesTurn = assistant != null && (prevUser == null || prevUser.content.text.trim() == prompt)
        if (matchesTurn && assistant != null && assistant.content.text.isNotBlank()) {
            aiCaption = assistant.content.text
        }
        if (!state.busy) {
            pendingReplyForPrompt = null
            val replyText = if (matchesTurn) assistant?.content?.text.orEmpty().trim() else ""
            if (replyText.isNotEmpty()) {
                phase = LivePhase.Speaking
                val afterSpeak: () -> Unit = {
                    if (phase == LivePhase.Speaking) {
                        if (muted) {
                            phase = LivePhase.Paused
                        } else {
                            scope.launch {
                                delay(350)
                                if (phase == LivePhase.Speaking && !muted) {
                                    phase = LivePhase.Listening
                                    listenNonce++
                                }
                            }
                        }
                    }
                }
                vm.speak(
                    text = replyText,
                    onAudio = { bytes ->
                        runCatching { speech.play(bytes, onComplete = afterSpeak) }
                            .onFailure { speech.speakLocal(replyText, onComplete = afterSpeak) }
                    },
                    onFallback = { raw -> speech.speakLocal(raw, onComplete = afterSpeak) },
                )
            } else {
                // 出错或空回复时自动回到聆听，不中断通话
                if (!muted) {
                    delay(400)
                    phase = LivePhase.Listening
                    listenNonce++
                } else {
                    phase = LivePhase.Paused
                }
            }
        }
    }

    // 驱动聆听引擎（优先系统 SpeechRecognizer，不可用或失败时自动回退至录音 + VAD + /transcribe）
    LaunchedEffect(hasMicPerm, useWebRtc, phase, muted, forceRecorderMode, listenNonce) {
        if (!hasMicPerm || useWebRtc || muted || phase != LivePhase.Listening) {
            stopListeningResources()
            return@LaunchedEffect
        }
        statusError = null
        if (!forceRecorderMode) {
            stopListeningResources()
            val sr = runCatching { SpeechRecognizer.createSpeechRecognizer(context) }.getOrNull()
            if (sr == null) {
                if (transcribeAvailable) {
                    forceRecorderMode = true
                } else {
                    statusError = tr("当前设备未安装系统语音识别服务")
                    phase = LivePhase.Paused
                }
                return@LaunchedEffect
            }
            recognizer = sr
            var gotResult = false
            sr.setRecognitionListener(object : RecognitionListener {
                override fun onReadyForSpeech(params: Bundle?) { statusError = null }
                override fun onBeginningOfSpeech() { audioLevel = 0.45f }
                override fun onRmsChanged(rmsdB: Float) {
                    audioLevel = ((rmsdB + 2f) / 12f).coerceIn(0.05f, 1f)
                }
                override fun onBufferReceived(buffer: ByteArray?) {}
                override fun onEndOfSpeech() { audioLevel = 0.1f }
                override fun onPartialResults(partialResults: Bundle?) {
                    val partial = partialResults?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)?.firstOrNull()
                    if (!partial.isNullOrBlank()) userCaption = partial
                }
                override fun onResults(results: Bundle?) {
                    gotResult = true
                    val text = results?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)?.firstOrNull().orEmpty().trim()
                    if (text.isNotBlank()) {
                        submitSpokenTurn(text)
                    } else if (!muted && phase == LivePhase.Listening) {
                        listenNonce++
                    }
                }
                override fun onError(error: Int) {
                    if (gotResult || phase != LivePhase.Listening) return
                    when (error) {
                        SpeechRecognizer.ERROR_NO_MATCH, SpeechRecognizer.ERROR_SPEECH_TIMEOUT -> {
                            // 安静无人说话，静默续听，不退出 Live
                            if (!muted) {
                                scope.launch {
                                    delay(250)
                                    if (phase == LivePhase.Listening && !muted) listenNonce++
                                }
                            }
                        }
                        else -> {
                            // 国产 ROM / 无 Google 语音服务时自动无缝降级到服务器听写模式
                            if (transcribeAvailable) {
                                forceRecorderMode = true
                            } else {
                                statusError = tr("语音识别服务暂时不可用（错误码 {0}），可点下方重试", error)
                                phase = LivePhase.Paused
                            }
                        }
                    }
                }
                override fun onEvent(eventType: Int, params: Bundle?) {}
            })
            val intent = Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH).apply {
                putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
                putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true)
                putExtra(RecognizerIntent.EXTRA_LANGUAGE, Locale.getDefault().toLanguageTag())
                putExtra(RecognizerIntent.EXTRA_SPEECH_INPUT_COMPLETE_SILENCE_LENGTH_MILLIS, 1500L)
                putExtra(RecognizerIntent.EXTRA_SPEECH_INPUT_POSSIBLY_COMPLETE_SILENCE_LENGTH_MILLIS, 1200L)
            }
            runCatching { sr.startListening(intent) }.onFailure {
                if (transcribeAvailable) forceRecorderMode = true
                else {
                    statusError = tr("无法启动语音识别")
                    phase = LivePhase.Paused
                }
            }
        } else {
            // 回退方案：本地 AAC 录音 + 音量律动 + 静音自动断句（VAD）+ /api/v1/transcribe
            if (!transcribeAvailable) {
                statusError = tr("当前设备缺少语音识别服务且服务器未配置听写模型")
                phase = LivePhase.Paused
                return@LaunchedEffect
            }
            stopListeningResources()
            val started = runCatching { liveRecorder.start() }.isSuccess
            if (!started) {
                statusError = tr("无法打开麦克风，请检查系统录音权限")
                phase = LivePhase.Paused
                return@LaunchedEffect
            }
            var heardSpeech = false
            var silenceMs = 0L
            var elapsedMs = 0L
            while (phase == LivePhase.Listening && !muted && liveRecorder.isRecording) {
                delay(120)
                elapsedMs += 120
                val amp = liveRecorder.maxAmplitude()
                audioLevel = (amp / 14000f).coerceIn(0.05f, 1f)
                if (amp > 1200) {
                    heardSpeech = true
                    silenceMs = 0L
                } else if (heardSpeech) {
                    silenceMs += 120
                    if (silenceMs >= 1400L) {
                        finishRecorderAndSend()
                        break
                    }
                }
                if (elapsedMs >= 30_000L) {
                    finishRecorderAndSend()
                    break
                }
            }
        }
    }

    val modelTitle = state.currentModel?.displayName ?: tr("语音助手")
    val bgTop = Color(0xFF141413)
    val bgBottom = Color(0xFF1D1B19)

    Dialog(
        onDismissRequest = { shutdownAll(); onClose() },
        properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false),
    ) {
        Box(
            Modifier
                .fillMaxSize()
                .background(Brush.verticalGradient(listOf(bgTop, bgBottom)))
                .statusBarsPadding()
                .navigationBarsPadding(),
        ) {
            Column(
                Modifier.fillMaxSize().padding(horizontal = 24.dp, vertical = 14.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                // 顶栏：模型标识 + 可选原生 WebRTC 切换 + 字幕开关
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.SpaceBetween) {
                    Row(
                        Modifier
                            .clip(CircleShape)
                            .background(Color.White.copy(alpha = 0.08f))
                            .border(0.5.dp, Color.White.copy(alpha = 0.12f), CircleShape)
                            .padding(horizontal = 12.dp, vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Icon(Icons.Outlined.GraphicEq, null, Modifier.size(14.dp), tint = c.accent)
                        Text(
                            if (useWebRtc && realtimeModel.isNotBlank()) realtimeModel else modelTitle,
                            color = Color.White.copy(alpha = 0.9f),
                            style = MaterialTheme.typography.labelMedium,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                        if (realtimeModel.isNotBlank()) {
                            Text(
                                if (useWebRtc) tr("切回通用") else "WebRTC",
                                color = Color.White.copy(alpha = 0.78f),
                                style = MaterialTheme.typography.labelSmall,
                                modifier = Modifier
                                    .clip(CircleShape)
                                    .background(Color.White.copy(alpha = 0.1f))
                                    .clickable {
                                        shutdownAll()
                                        useWebRtc = !useWebRtc
                                        if (!useWebRtc) {
                                            phase = LivePhase.Listening
                                            listenNonce++
                                        }
                                    }
                                    .padding(horizontal = 10.dp, vertical = 6.dp),
                            )
                        }
                        Box(
                            Modifier
                                .size(36.dp)
                                .clip(CircleShape)
                                .background(if (showCaptions) Color.White.copy(alpha = 0.16f) else Color.White.copy(alpha = 0.06f))
                                .clickable { showCaptions = !showCaptions },
                            contentAlignment = Alignment.Center,
                        ) {
                            Icon(Icons.Outlined.Subtitles, tr("切换字幕"), Modifier.size(18.dp), tint = Color.White.copy(alpha = 0.9f))
                        }
                    }
                }

                Spacer(Modifier.weight(1f))

                if (useWebRtc && realtimeModel.isNotBlank()) {
                    WebRtcLiveView(realtimeModel = realtimeModel, vm = vm, onFallback = {
                        useWebRtc = false
                        phase = LivePhase.Listening
                        listenNonce++
                    })
                } else {
                    // 核心 GPT 风格动态律动光球（点击可打断 AI 发言或手动唤醒聆听）
                    LiveVoiceOrb(
                        phase = phase,
                        level = audioLevel,
                        accent = c.accent,
                        onClick = {
                            if (!hasMicPerm) {
                                permLauncher.launch(Manifest.permission.RECORD_AUDIO)
                                return@LiveVoiceOrb
                            }
                            when (phase) {
                                LivePhase.Speaking -> {
                                    // Barge-in：立即打断 AI 朗读并切换至聆听
                                    speech.stop()
                                    muted = false
                                    phase = LivePhase.Listening
                                    listenNonce++
                                }
                                LivePhase.Paused -> {
                                    muted = false
                                    phase = LivePhase.Listening
                                    listenNonce++
                                }
                                LivePhase.Listening -> {
                                    if (forceRecorderMode && liveRecorder.isRecording) {
                                        finishRecorderAndSend()
                                    }
                                }
                                else -> {}
                            }
                        },
                    )

                    Spacer(Modifier.height(26.dp))

                    val phaseLabel = when {
                        permDenied -> tr("需要麦克风权限才能语音对话")
                        !hasMicPerm -> tr("正在请求麦克风权限…")
                        phase == LivePhase.Listening -> if (forceRecorderMode) tr("正在聆听… 说完自动发送或轻点光球发送") else tr("正在聆听，请直接说话…")
                        phase == LivePhase.Transcribing -> tr("正在识别语音…")
                        phase == LivePhase.Thinking -> tr("正在思考回复…")
                        phase == LivePhase.Speaking -> tr("正在回应 · 轻点光球可随时打断")
                        else -> tr("已暂停 · 点击麦克风继续对话")
                    }
                    Text(
                        phaseLabel,
                        color = Color.White.copy(alpha = 0.72f),
                        style = MaterialTheme.typography.bodyMedium,
                        textAlign = TextAlign.Center,
                    )

                    statusError?.let { err ->
                        Spacer(Modifier.height(10.dp))
                        Text(
                            err,
                            color = Color(0xFFFF8A80),
                            style = MaterialTheme.typography.bodySmall,
                            textAlign = TextAlign.Center,
                            modifier = Modifier
                                .clip(RoundedCornerShape(10.dp))
                                .background(Color(0x33FF5252))
                                .padding(horizontal = 12.dp, vertical = 6.dp),
                        )
                    }

                    if (showCaptions && (userCaption.isNotBlank() || aiCaption.isNotBlank())) {
                        Spacer(Modifier.height(22.dp))
                        Column(
                            Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(18.dp))
                                .background(Color.White.copy(alpha = 0.06f))
                                .border(0.5.dp, Color.White.copy(alpha = 0.09f), RoundedCornerShape(18.dp))
                                .padding(horizontal = 16.dp, vertical = 14.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            if (userCaption.isNotBlank()) {
                                Text(
                                    userCaption,
                                    color = Color.White.copy(alpha = 0.62f),
                                    style = MaterialTheme.typography.bodySmall,
                                    maxLines = 2,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            if (aiCaption.isNotBlank()) {
                                Text(
                                    aiCaption,
                                    color = Color.White.copy(alpha = 0.94f),
                                    style = MaterialTheme.typography.bodyMedium,
                                    maxLines = 5,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                        }
                    }
                }

                Spacer(Modifier.weight(1f))

                // 底部控制栏：静音/继续 +（录音模式下手动发送）+ 红色挂断
                Row(
                    Modifier.fillMaxWidth().padding(bottom = 18.dp),
                    horizontalArrangement = Arrangement.spacedBy(22.dp, Alignment.CenterHorizontally),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    // 静音 / 恢复聆听
                    Box(
                        Modifier
                            .size(56.dp)
                            .pressable {
                                if (!hasMicPerm) {
                                    permLauncher.launch(Manifest.permission.RECORD_AUDIO)
                                    return@pressable
                                }
                                if (muted || phase == LivePhase.Paused) {
                                    muted = false
                                    phase = LivePhase.Listening
                                    listenNonce++
                                } else {
                                    muted = true
                                    stopListeningResources()
                                    speech.stop()
                                    phase = LivePhase.Paused
                                }
                            }
                            .clip(CircleShape)
                            .background(if (muted || phase == LivePhase.Paused) Color.White else Color.White.copy(alpha = 0.14f)),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            if (muted || phase == LivePhase.Paused) Icons.Outlined.MicOff else Icons.Outlined.Mic,
                            if (muted) tr("取消静音") else tr("静音"),
                            Modifier.size(24.dp),
                            tint = if (muted || phase == LivePhase.Paused) Color(0xFF141413) else Color.White,
                        )
                    }

                    // 录音回退模式下提供一键“说完了”发送键
                    if (!useWebRtc && forceRecorderMode && phase == LivePhase.Listening && !muted) {
                        Box(
                            Modifier
                                .size(56.dp)
                                .pressable { finishRecorderAndSend() }
                                .clip(CircleShape)
                                .background(c.accent),
                            contentAlignment = Alignment.Center,
                        ) {
                            Icon(Icons.Outlined.Check, tr("发送本轮语音"), Modifier.size(24.dp), tint = Color.White)
                        }
                    }

                    // 挂断
                    Box(
                        Modifier
                            .size(56.dp)
                            .pressable { shutdownAll(); onClose() }
                            .clip(CircleShape)
                            .background(Color(0xFFE53935)),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(Icons.Outlined.CallEnd, tr("挂断"), Modifier.size(24.dp), tint = Color.White)
                    }
                }
            }
        }
    }
}

@Composable
private fun LiveVoiceOrb(
    phase: LivePhase,
    level: Float,
    accent: Color,
    onClick: () -> Unit,
) {
    val inf = rememberInfiniteTransition(label = "liveOrb")
    val breathe by inf.animateFloat(
        initialValue = 0.94f,
        targetValue = 1.07f,
        animationSpec = infiniteRepeatable(tween(1700, easing = LinearEasing), RepeatMode.Reverse),
        label = "breathe",
    )
    val smoothLevel by animateFloatAsState(level, tween(110), label = "level")
    val targetCore by animateColorAsState(
        when (phase) {
            LivePhase.Listening -> accent
            LivePhase.Speaking -> Color(0xFFF09D6B)
            LivePhase.Thinking, LivePhase.Transcribing -> Color(0xFF7B9ACC)
            LivePhase.Paused -> Color(0xFF5A5955)
        },
        tween(280),
        label = "orbColor",
    )

    Box(
        Modifier
            .size(210.dp)
            .clip(CircleShape)
            .clickable(onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Canvas(Modifier.fillMaxSize()) {
            val cx = size.width / 2f
            val cy = size.height / 2f
            val baseR = size.minDimension * 0.31f
            val dyn = baseR * (breathe + smoothLevel * 0.24f)
            // 外层柔和光晕
            drawCircle(
                brush = Brush.radialGradient(
                    colors = listOf(targetCore.copy(alpha = 0.30f), targetCore.copy(alpha = 0.08f), Color.Transparent),
                    center = Offset(cx, cy),
                    radius = dyn * 1.55f,
                ),
                radius = dyn * 1.55f,
                center = Offset(cx, cy),
            )
            // 中层律动环
            drawCircle(
                color = targetCore.copy(alpha = 0.22f),
                radius = dyn * 1.16f,
                center = Offset(cx, cy),
            )
            // 核心球体
            drawCircle(
                brush = Brush.radialGradient(
                    colors = listOf(Color.White.copy(alpha = 0.92f), targetCore, targetCore.copy(alpha = 0.78f)),
                    center = Offset(cx - dyn * 0.22f, cy - dyn * 0.24f),
                    radius = dyn * 1.2f,
                ),
                radius = dyn,
                center = Offset(cx, cy),
            )
        }
    }
}

@Composable
private fun WebRtcLiveView(realtimeModel: String, vm: ChatViewModel, onFallback: () -> Unit) {
    val scope = rememberCoroutineScope()
    var connected by remember { mutableStateOf(false) }
    var failed by remember { mutableStateOf(false) }

    Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(
            if (failed) tr("原生 WebRTC 连接失败") else if (connected) tr("原生实时语音通话中") else tr("正在建立 WebRTC 连接…"),
            color = Color.White.copy(alpha = 0.88f),
            style = MaterialTheme.typography.titleMedium,
            fontWeight = FontWeight.Medium,
        )
        if (failed) {
            Text(
                tr("点击切换至通用连续 Live 语音"),
                color = LunarisTheme.colors.accent,
                style = MaterialTheme.typography.labelLarge,
                modifier = Modifier
                    .clip(CircleShape)
                    .background(Color.White.copy(alpha = 0.1f))
                    .clickable(onClick = onFallback)
                    .padding(horizontal = 16.dp, vertical = 8.dp),
            )
        }
        AndroidView(
            modifier = Modifier.size(1.dp),
            factory = { ctx ->
                WebView(ctx).apply {
                    settings.javaScriptEnabled = true
                    settings.allowFileAccess = false
                    settings.allowContentAccess = false
                    settings.mediaPlaybackRequiresUserGesture = false
                    webViewClient = object : WebViewClient() {
                        override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = true
                    }
                    webChromeClient = object : WebChromeClient() {
                        override fun onPermissionRequest(request: PermissionRequest) {
                            if (request.origin.toString().trimEnd('/') == ORIGIN.trimEnd('/') &&
                                request.resources.contentEquals(arrayOf(PermissionRequest.RESOURCE_AUDIO_CAPTURE))
                            ) {
                                request.grant(request.resources)
                            } else request.deny()
                        }
                    }
                    addJavascriptInterface(object {
                        @JavascriptInterface fun status(value: String) {
                            post {
                                if (value == "connected") connected = true
                                if (value in listOf("failed", "disconnected")) failed = true
                            }
                        }
                        @JavascriptInterface fun offer(sdp: String) {
                            scope.launch {
                                failed = true
                            }
                        }
                    }, "Native")
                    loadDataWithBaseURL(ORIGIN, WEBRTC_PAGE, "text/html", "utf-8", null)
                }
            },
            onRelease = { it.removeJavascriptInterface("Native"); it.destroy() },
        )
    }
}
