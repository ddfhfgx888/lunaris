package app.lunaris.ui.chat

import android.Manifest
import android.annotation.SuppressLint
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Bundle
import android.speech.RecognitionListener
import android.speech.RecognizerIntent
import android.speech.SpeechRecognizer
import android.util.Log
import android.view.View
import android.view.ViewGroup
import android.webkit.ConsoleMessage
import android.webkit.JavascriptInterface
import android.webkit.PermissionRequest
import android.webkit.WebChromeClient
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.ArrowUpward
import androidx.compose.material.icons.outlined.AutoAwesome
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.FaceRetouchingNatural
import androidx.compose.material.icons.outlined.GraphicEq
import androidx.compose.material.icons.outlined.Mic
import androidx.compose.material.icons.outlined.MicOff
import androidx.compose.material.icons.outlined.Subtitles
import androidx.compose.material3.CircularProgressIndicator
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
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import app.lunaris.BuildConfig
import app.lunaris.i18n.tr
import app.lunaris.ui.components.pressable
import app.lunaris.ui.theme.LunarisTheme
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.util.Locale
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.sin

private enum class LivePhase { Listening, Transcribing, Thinking, Speaking, Paused }

private val AVATAR_TAG_REGEX = Regex("\\[avatar:([a-z_]+)(?::([a-z_]+))?(?::([a-z_]+))?]", RegexOption.IGNORE_CASE)

private data class ParsedAvatarCue(val emotion: String?, val action: String?)

private fun cleanCaption(raw: String): String =
    raw.replace(AVATAR_TAG_REGEX, "").trim()

private fun extractAvatarCue(raw: String): ParsedAvatarCue? {
    val matches = AVATAR_TAG_REGEX.findAll(raw).toList()
    if (matches.isNotEmpty()) {
        val last = matches.last()
        val em = last.groupValues.getOrNull(1)?.lowercase()?.takeIf { it.isNotBlank() }
        val act = last.groupValues.getOrNull(2)?.lowercase()?.takeIf { it.isNotBlank() }
        return ParsedAvatarCue(em, act)
    }
    // 未显式带 [avatar:...] 标签时，从回复语气自动推断自然表情与轻动作，使 Live2D 始终灵动
    val t = raw.lowercase()
    return when {
        t.contains("哈哈") || t.contains("开心") || t.contains("太好了") || t.contains("太棒") || t.contains("glad") || t.contains("happy") ->
            ParsedAvatarCue("happy", "cheer")
        t.contains("抱歉") || t.contains("对不起") || t.contains("遗憾") || t.contains("难过") || t.contains("sorry") ->
            ParsedAvatarCue("sad", "bow")
        t.contains("害羞") || t.contains("不好意思") || t.contains("夸") || t.contains("blush") ->
            ParsedAvatarCue("shy", "tilt_head")
        t.contains("哇") || t.contains("居然") || t.contains("真的吗") || t.contains("惊") || t.contains("wow") ->
            ParsedAvatarCue("surprised", "look_up")
        t.contains("你好") || t.contains("嗨") || t.contains("早安") || t.contains("晚安") || t.contains("hello") || t.contains("hi ") ->
            ParsedAvatarCue("sparkle", "wave")
        t.contains("让我想") || t.contains("分析") || t.contains("原理") || t.contains("步骤") ->
            ParsedAvatarCue("thinking", "nod")
        else -> null
    }
}

/**
 * 全屏连续 Live 语音对话 + Live2D 虚拟人偶（仿 ChatGPT Voice 视觉风格，直接渲染在 Activity 顶层以原生适配状态栏、三键导航栏与软键盘）：
 * - 当服务端配置了听写模型（transcribeAvailable=true）时，默认直接使用自适应降噪 VAD 录音 + /api/v1/transcribe，
 *   彻底解决国产 Android ROM 上系统 SpeechRecognizer 静默挂死、无法识别的问题；
 * - 支持底部“询问…”实时文字输入、手动轻点发送、随时点击光球/人偶打断（Barge-in）、服务端/本机 TTS 自动无缝衔接多轮对话；
 * - 顶部右上角一键在「蓝天白云液态光球」与「Live2D 交互式虚拟人偶（Mao / Arch-chan）」之间流畅切换，支持口型同步与表情动作驱动。
 */
@Composable
fun LiveVoiceOverlay(
    state: ChatUiState,
    vm: ChatViewModel,
    speech: SpeechPlayer,
    serverBaseUrl: String,
    transcribeAvailable: Boolean,
    realtimeModel: String,
    onPickModel: () -> Unit,
    onClose: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val context = LocalContext.current
    val focusManager = LocalFocusManager.current
    val scope = rememberCoroutineScope()
    val lifecycle = LocalLifecycleOwner.current.lifecycle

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

    // 当服务端可用听写时，优先使用高兼容性的自适应 VAD 录音模式，避免国产 ROM SpeechRecognizer 静默卡死
    val useRecorderEngine = remember(transcribeAvailable) {
        transcribeAvailable || !SpeechRecognizer.isRecognitionAvailable(context)
    }
    var phase by remember { mutableStateOf(LivePhase.Listening) }
    var heardSpeech by remember { mutableStateOf(false) }
    var muted by remember { mutableStateOf(false) }
    var showCaptions by remember { mutableStateOf(true) }
    var live2dEnabled by remember { mutableStateOf(false) }
    var live2dRig by remember { mutableStateOf("mao") }
    var live2dFullBody by remember { mutableStateOf(false) }
    var live2dReady by remember { mutableStateOf(false) }
    var live2dError by remember { mutableStateOf<String?>(null) }
    var live2dWebView by remember { mutableStateOf<WebView?>(null) }
    var lastDispatchedCueKey by remember { mutableStateOf("") }

    var typedInput by remember { mutableStateOf("") }
    var statusError by remember { mutableStateOf<String?>(null) }
    var userCaption by remember { mutableStateOf("") }
    var aiCaption by remember { mutableStateOf("") }
    var audioLevel by remember { mutableFloatStateOf(0f) }
    var speechGeneration by remember { mutableStateOf(0) }
    var pendingReplyForPrompt by remember { mutableStateOf<String?>(null) }
    var listenNonce by remember { mutableIntStateOf(0) }

    val liveRecorder = remember { VoiceRecorder(context) }
    var recognizer by remember { mutableStateOf<SpeechRecognizer?>(null) }

    fun pushJs(script: String) {
        live2dWebView?.post { runCatching { live2dWebView?.evaluateJavascript(script, null) } }
    }

    fun dispatchAvatarCue(cue: ParsedAvatarCue) {
        if (!live2dEnabled) return
        val obj = JSONObject()
        cue.emotion?.let { obj.put("emotion", it) }
        cue.action?.let { obj.put("action", it) }
        obj.put("intensity", 0.92)
        obj.put("duration", 4.8)
        pushJs("window.__lunarisLive2D && window.__lunarisLive2D.dispatch($obj);")
    }

    fun stopListeningResources() {
        runCatching { recognizer?.cancel() }
        runCatching { recognizer?.destroy() }
        recognizer = null
        liveRecorder.cancel()
        heardSpeech = false
        audioLevel = 0f
    }

    fun shutdownAll() {
        speechGeneration++
        stopListeningResources()
        speech.stop()
        pendingReplyForPrompt = null
    }

    BackHandler(enabled = true) {
        shutdownAll()
        onClose()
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

    // 同步 Live2D 状态与口型能量
    LaunchedEffect(live2dEnabled, live2dReady, phase, heardSpeech, muted) {
        if (!live2dEnabled || !live2dReady) return@LaunchedEffect
        val stagePhase = when {
            muted || phase == LivePhase.Paused -> "idle"
            phase == LivePhase.Listening && heardSpeech -> "user_speaking"
            phase == LivePhase.Listening -> "listening"
            phase == LivePhase.Transcribing || phase == LivePhase.Thinking -> "thinking"
            phase == LivePhase.Speaking -> "speaking"
            else -> "listening"
        }
        pushJs("window.__lunarisLive2D && window.__lunarisLive2D.setPhase('$stagePhase');")
    }

    LaunchedEffect(live2dEnabled, live2dReady, live2dRig) {
        if (live2dEnabled && live2dReady) {
            pushJs("window.__lunarisLive2D && window.__lunarisLive2D.setRig('$live2dRig');")
        }
    }

    LaunchedEffect(live2dEnabled, live2dReady, live2dFullBody) {
        if (live2dEnabled && live2dReady) {
            pushJs("window.__lunarisLive2D && window.__lunarisLive2D.setFullBody(${if (live2dFullBody) "true" else "false"});")
        }
    }

    // 朗读时驱动平滑律动能量（同时服务光球与 Live2D 口型）
    LaunchedEffect(phase) {
        if (phase != LivePhase.Speaking) return@LaunchedEffect
        var tick = 0
        while (phase == LivePhase.Speaking) {
            val t = tick * 0.22
            val lvl = (0.42 + 0.30 * sin(t) + 0.22 * sin(t * 1.73)).toFloat().coerceIn(0.12f, 0.96f)
            audioLevel = lvl
            if (live2dEnabled && live2dReady) {
                pushJs("window.__lunarisLive2D && window.__lunarisLive2D.setLevel($lvl);")
            }
            tick++
            delay(50)
        }
        if (live2dEnabled && live2dReady) {
            pushJs("window.__lunarisLive2D && window.__lunarisLive2D.setLevel(0);")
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
        lastDispatchedCueKey = ""
        speechGeneration++
        pendingReplyForPrompt = clean
        phase = LivePhase.Thinking
        vm.send(clean)
    }

    fun finishRecorderAndSend() {
        val f = liveRecorder.stop()
        heardSpeech = false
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
            if (bytes.size < 1200) {
                if (!muted) {
                    phase = LivePhase.Listening
                    listenNonce++
                }
                return@launch
            }
            var settled = false
            vm.dictate(
                name = "live.m4a",
                mime = "audio/mp4",
                bytes = bytes,
                onText = { text ->
                    if (settled) return@dictate
                    settled = true
                    val trimmed = text.trim()
                    if (trimmed.isNotBlank() && trimmed.any { it.isLetterOrDigit() || it.code > 127 }) {
                        submitSpokenTurn(trimmed)
                    } else if (!muted) {
                        phase = LivePhase.Listening
                        listenNonce++
                    }
                },
                onError = { msg ->
                    if (settled) return@dictate
                    settled = true
                    statusError = msg.ifBlank { tr("语音识别失败，请再试一次") }
                    if (!muted) {
                        scope.launch {
                            delay(1400)
                            if (phase == LivePhase.Transcribing && !muted) {
                                phase = LivePhase.Listening
                                listenNonce++
                            }
                        }
                    } else {
                        phase = LivePhase.Paused
                    }
                },
            )
            delay(18_000)
            if (!settled && phase == LivePhase.Transcribing) {
                settled = true
                statusError = tr("语音识别超时，请再说一次")
                if (!muted) {
                    phase = LivePhase.Listening
                    listenNonce++
                } else {
                    phase = LivePhase.Paused
                }
            }
        }
    }

    // 监听当前轮次流式回复，驱动字幕、Live2D 表情、朗读与下一轮自动续听
    val lastMsg = state.path.lastOrNull()
    LaunchedEffect(state.busy, lastMsg?.id, lastMsg?.content?.text, pendingReplyForPrompt) {
        val prompt = pendingReplyForPrompt ?: return@LaunchedEffect
        val assistant = state.path.lastOrNull()?.takeIf { it.role == "assistant" }
        val prevUser = state.path.dropLast(1).lastOrNull()
        val matchesTurn = assistant != null && prevUser?.role == "user" && prevUser.content.text.trim().endsWith(prompt)
        if (matchesTurn && assistant != null && assistant.content.text.isNotBlank()) {
            val raw = assistant.content.text
            aiCaption = cleanCaption(raw)
            val cue = extractAvatarCue(raw)
            if (cue != null) {
                val key = "${assistant.id}:${cue.emotion}:${cue.action}"
                if (key != lastDispatchedCueKey) {
                    lastDispatchedCueKey = key
                    dispatchAvatarCue(cue)
                }
            }
        }
        if (!state.busy && !vm.state.value.busy) {
            pendingReplyForPrompt = null
            val replyText = if (matchesTurn) cleanCaption(assistant?.content?.text.orEmpty()) else ""
            if (replyText.isNotEmpty() && !muted) {
                val generation = speechGeneration
                phase = LivePhase.Speaking
                val afterSpeak: () -> Unit = {
                    if (generation == speechGeneration && phase == LivePhase.Speaking) {
                        if (muted) {
                            phase = LivePhase.Paused
                        } else {
                            scope.launch {
                                delay(320)
                                if (generation == speechGeneration && phase == LivePhase.Speaking && !muted) {
                                    phase = LivePhase.Listening
                                    listenNonce++
                                }
                            }
                        }
                    }
                }
                val current = { generation == speechGeneration && phase == LivePhase.Speaking && !muted }
                val fallback: () -> Unit = {
                    if (current()) speech.speakLocal(replyText, onComplete = afterSpeak)
                }
                vm.speak(
                    text = speech.stripMarkup(replyText).ifBlank { replyText },
                    onAudio = { bytes ->
                        if (current()) speech.play(bytes, onComplete = afterSpeak, onError = fallback)
                    },
                    onFallback = { fallback() },
                )
            } else {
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

    // 核心语音聆听引擎：优先自适应降噪 VAD + 服务端听写；无服务端听写时降级系统 SpeechRecognizer
    LaunchedEffect(hasMicPerm, phase, muted, useRecorderEngine, listenNonce, typedInput.isNotEmpty()) {
        if (!hasMicPerm || muted || phase != LivePhase.Listening || typedInput.isNotEmpty()) {
            stopListeningResources()
            return@LaunchedEffect
        }
        if (useRecorderEngine) {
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
            statusError = null
            var noiseFloor = 420f
            var speechFrames = 0
            var silenceMs = 0L
            var elapsedMs = 0L
            // 首 200ms 丢弃硬件启动瞬态脉冲
            delay(180)
            liveRecorder.maxAmplitude()
            while (phase == LivePhase.Listening && !muted && liveRecorder.isRecording) {
                delay(90)
                elapsedMs += 90
                val amp = liveRecorder.maxAmplitude()
                if (elapsedMs <= 450 && !heardSpeech) {
                    noiseFloor = (noiseFloor * 0.65f + amp * 0.35f).coerceIn(180f, 1800f)
                } else if (!heardSpeech && amp < noiseFloor * 1.4f) {
                    noiseFloor = (noiseFloor * 0.92f + amp * 0.08f).coerceIn(180f, 1800f)
                }
                val trigger = maxOf(650f, noiseFloor * 2.1f)
                val norm = ((amp - noiseFloor * 0.55f) / 9500f).coerceIn(0.03f, 1f)
                audioLevel = norm
                if (live2dEnabled && live2dReady) {
                    pushJs("window.__lunarisLive2D && window.__lunarisLive2D.setLevel(${norm * 0.35f});")
                }

                if (amp > trigger) {
                    speechFrames++
                    if (speechFrames >= 2) {
                        heardSpeech = true
                    }
                    silenceMs = 0L
                } else if (heardSpeech) {
                    silenceMs += 90
                    if (silenceMs >= 1150L) {
                        finishRecorderAndSend()
                        break
                    }
                } else {
                    speechFrames = 0
                }

                if (!heardSpeech && elapsedMs >= 24_000L) {
                    // 长时间无声：静默重启录音避免临时文件过大
                    liveRecorder.cancel()
                    listenNonce++
                    break
                }
                if (heardSpeech && elapsedMs >= 45_000L) {
                    finishRecorderAndSend()
                    break
                }
            }
        } else {
            // 无服务端听写时的系统 SpeechRecognizer 兜底（带 4 秒看门狗）
            stopListeningResources()
            val sr = runCatching { SpeechRecognizer.createSpeechRecognizer(context) }.getOrNull()
            if (sr == null) {
                statusError = tr("当前设备未安装系统语音识别服务")
                phase = LivePhase.Paused
                return@LaunchedEffect
            }
            recognizer = sr
            var gotResult = false
            var gotReady = false
            sr.setRecognitionListener(object : RecognitionListener {
                override fun onReadyForSpeech(params: Bundle?) {
                    gotReady = true
                    statusError = null
                }
                override fun onBeginningOfSpeech() {
                    heardSpeech = true
                    audioLevel = 0.45f
                }
                override fun onRmsChanged(rmsdB: Float) {
                    audioLevel = ((rmsdB + 2f) / 12f).coerceIn(0.05f, 1f)
                }
                override fun onBufferReceived(buffer: ByteArray?) {}
                override fun onEndOfSpeech() {
                    heardSpeech = false
                    audioLevel = 0.1f
                }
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
                            if (!muted) {
                                scope.launch {
                                    delay(260)
                                    if (phase == LivePhase.Listening && !muted) listenNonce++
                                }
                            }
                        }
                        else -> {
                            statusError = tr("系统语音识别不可用（错误码 {0}），可直接使用下方文字输入", error)
                            phase = LivePhase.Paused
                        }
                    }
                }
                override fun onEvent(eventType: Int, params: Bundle?) {}
            })
            val intent = Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH).apply {
                putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
                putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true)
                putExtra(RecognizerIntent.EXTRA_LANGUAGE, Locale.getDefault().toLanguageTag())
            }
            runCatching { sr.startListening(intent) }.onFailure {
                statusError = tr("无法启动系统语音识别，请直接输入文字或在后台启用听写模型")
                phase = LivePhase.Paused
                return@LaunchedEffect
            }
            delay(4500)
            if (!gotReady && !gotResult && phase == LivePhase.Listening) {
                statusError = tr("系统语音服务无响应，请直接在下方“询问…”输入或检查语音服务")
            }
        }
    }

    val modelTitle = state.currentModel?.displayName ?: tr("语音助手")
    val stageOrigin = remember(serverBaseUrl) { serverBaseUrl.trimEnd('/') }
    val live2dStageUrl = remember(stageOrigin, live2dEnabled) {
        if (stageOrigin.isBlank() || !live2dEnabled) ""
        else "$stageOrigin/app/?live2d-stage=1&rig=$live2dRig&full=${if (live2dFullBody) 1 else 0}"
    }

    // 直接渲染为 Activity 顶层全屏叠加层（绝不套 Dialog），确保 statusBarsPadding + navigationBarsPadding + imePadding 在三键/手势导航手机上 100% 精准适配
    Box(
        modifier
            .fillMaxSize()
            .background(Color.Black)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
            ) { focusManager.clearFocus() },
    ) {
        // Live2D 模式下提供柔和深空光晕底衬与全屏透明 Live2D 舞台
        if (live2dEnabled) {
            Box(
                Modifier
                    .fillMaxSize()
                    .background(
                        Brush.radialGradient(
                            colors = listOf(Color(0xFF15243A), Color(0xFF070A10), Color.Black),
                            radius = 1200f,
                        ),
                    ),
            )
            if (live2dStageUrl.isNotBlank()) {
                Live2DWebViewStage(
                    url = live2dStageUrl,
                    onWebViewReady = { live2dWebView = it },
                    onStageLoaded = {
                        live2dReady = true
                        live2dError = null
                    },
                    onStageError = { err ->
                        live2dError = err
                        live2dReady = false
                    },
                    modifier = Modifier
                        .fillMaxSize()
                        .statusBarsPadding()
                        .navigationBarsPadding()
                        .padding(top = 56.dp, bottom = 88.dp),
                )
            }
        }

        Column(
            Modifier
                .fillMaxSize()
                .statusBarsPadding()
                .navigationBarsPadding()
                .imePadding()
                .padding(horizontal = 16.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            // 顶部栏（对齐 GPT Voice 风格：左侧圆角模型胶囊，右侧 Live2D + 字幕双按钮胶囊）
            Row(
                Modifier
                    .fillMaxWidth()
                    .padding(top = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Row(
                    Modifier
                        .height(42.dp)
                        .clip(CircleShape)
                        .background(Color(0xFF1C1C1E))
                        .border(0.5.dp, Color.White.copy(alpha = 0.08f), CircleShape)
                        .clickable { onPickModel() }
                        .padding(horizontal = 14.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(7.dp),
                ) {
                    Icon(Icons.Outlined.GraphicEq, null, Modifier.size(16.dp), tint = Color(0xFF38BDF8))
                    Text(
                        modelTitle,
                        color = Color.White.copy(alpha = 0.92f),
                        style = MaterialTheme.typography.labelLarge,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }

                // 右上角双图标胶囊（Live2D 虚拟人偶开关 + 字幕开关）
                Row(
                    Modifier
                        .height(42.dp)
                        .clip(CircleShape)
                        .background(Color(0xFF1C1C1E))
                        .border(0.5.dp, Color.White.copy(alpha = 0.08f), CircleShape)
                        .padding(horizontal = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    Box(
                        Modifier
                            .size(36.dp)
                            .clip(CircleShape)
                            .background(if (live2dEnabled) Color(0xFF0EA5E9).copy(alpha = 0.28f) else Color.Transparent)
                            .clickable {
                                if (stageOrigin.isBlank()) {
                                    statusError = tr("未配置服务器地址，无法加载 Live2D 模型")
                                } else {
                                    live2dError = null
                                    live2dReady = false
                                    if (live2dEnabled) live2dWebView = null
                                    live2dEnabled = !live2dEnabled
                                }
                            },
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            if (live2dEnabled) Icons.Outlined.AutoAwesome else Icons.Outlined.FaceRetouchingNatural,
                            tr("切换 Live2D 虚拟人偶"),
                            Modifier.size(20.dp),
                            tint = if (live2dEnabled) Color(0xFF7DD3FC) else Color.White.copy(alpha = 0.92f),
                        )
                    }
                    Box(
                        Modifier
                            .size(36.dp)
                            .clip(CircleShape)
                            .background(if (showCaptions) Color.White.copy(alpha = 0.14f) else Color.Transparent)
                            .clickable { showCaptions = !showCaptions },
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            Icons.Outlined.Subtitles,
                            tr("切换字幕"),
                            Modifier.size(19.dp),
                            tint = if (showCaptions) Color.White else Color.White.copy(alpha = 0.65f),
                        )
                    }
                }
            }

            // Live2D 开启时的轻量形象切换条（Mao / Arch-chan + 半身/全身）
            AnimatedVisibility(visible = live2dEnabled, enter = fadeIn(), exit = fadeOut()) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .padding(top = 10.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    LiveChip("Mao", selected = live2dRig == "mao") { live2dRig = "mao" }
                    LiveChip("Arch-chan", selected = live2dRig == "arch") { live2dRig = "arch" }
                    LiveChip(if (live2dFullBody) tr("全身") else tr("半身"), selected = live2dFullBody) {
                        live2dFullBody = !live2dFullBody
                    }
                }
            }

            // 中央舞台：光球模式展示 GPT 风格蓝天白云液态球；Live2D 模式展示透明底全屏模型
            Box(
                Modifier
                    .weight(1f)
                    .fillMaxWidth(),
                contentAlignment = Alignment.Center,
            ) {
                if (!live2dEnabled) {
                    CloudVoiceOrb(
                        phase = phase,
                        heardSpeech = heardSpeech,
                        level = audioLevel,
                        onClick = {
                            if (!hasMicPerm) {
                                permLauncher.launch(Manifest.permission.RECORD_AUDIO)
                                return@CloudVoiceOrb
                            }
                            when (phase) {
                                LivePhase.Speaking -> {
                                    speechGeneration++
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
                                    if (useRecorderEngine && liveRecorder.isRecording && heardSpeech) {
                                        finishRecorderAndSend()
                                    }
                                }
                                else -> {}
                            }
                        },
                    )
                } else {
                    if (!live2dReady && live2dError == null) {
                        Column(
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            CircularProgressIndicator(
                                color = Color(0xFF38BDF8),
                                strokeWidth = 2.dp,
                                modifier = Modifier.size(28.dp),
                            )
                            Text(
                                tr("正在载入 Live2D 虚拟人偶…"),
                                color = Color.White.copy(alpha = 0.72f),
                                style = MaterialTheme.typography.bodySmall,
                            )
                        }
                    } else if (live2dError != null) {
                        Column(
                            Modifier
                                .clip(RoundedCornerShape(16.dp))
                                .background(Color(0xCC1C1C1E))
                                .padding(horizontal = 18.dp, vertical = 14.dp),
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Text(
                                tr("Live2D 舞台暂未就绪"),
                                color = Color.White,
                                style = MaterialTheme.typography.titleSmall,
                            )
                            Text(
                                live2dError.orEmpty(),
                                color = Color.White.copy(alpha = 0.65f),
                                style = MaterialTheme.typography.bodySmall,
                                textAlign = TextAlign.Center,
                            )
                            LiveChip(tr("切回液态光球"), selected = true) {
                                live2dEnabled = false
                                live2dError = null
                            }
                        }
                    }
                }
            }

            // 轻量浮动字幕与状态提示（紧贴底部控制栏上方，不挡人偶与光球）
            Column(
                Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 8.dp, vertical = 6.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                if (showCaptions && (userCaption.isNotBlank() || aiCaption.isNotBlank())) {
                    if (userCaption.isNotBlank()) {
                        Text(
                            userCaption,
                            color = Color.White.copy(alpha = 0.58f),
                            style = MaterialTheme.typography.bodySmall,
                            textAlign = TextAlign.Center,
                            maxLines = 2,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    if (aiCaption.isNotBlank()) {
                        Text(
                            aiCaption,
                            color = Color.White.copy(alpha = 0.94f),
                            style = MaterialTheme.typography.bodyMedium,
                            textAlign = TextAlign.Center,
                            maxLines = 4,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier
                                .clip(RoundedCornerShape(14.dp))
                                .background(if (live2dEnabled) Color.Black.copy(alpha = 0.56f) else Color.Transparent)
                                .padding(horizontal = if (live2dEnabled) 12.dp else 4.dp, vertical = if (live2dEnabled) 6.dp else 0.dp),
                        )
                    }
                }

                val statusText = when {
                    permDenied -> tr("需要麦克风权限，或直接在下方输入文字")
                    !hasMicPerm -> tr("正在请求麦克风权限…")
                    statusError != null -> statusError!!
                    phase == LivePhase.Listening && heardSpeech -> tr("正在收音… 说完自动发送")
                    phase == LivePhase.Listening -> tr("正在聆听，请直接说话…")
                    phase == LivePhase.Transcribing -> tr("正在识别语音…")
                    phase == LivePhase.Thinking -> tr("正在思考…")
                    phase == LivePhase.Speaking -> tr("正在回应 · 轻点光球或静音可打断")
                    else -> tr("已静音")
                }
                Text(
                    statusText,
                    color = if (statusError != null) Color(0xFFFF8A80) else Color.White.copy(alpha = 0.52f),
                    style = MaterialTheme.typography.labelSmall,
                    textAlign = TextAlign.Center,
                    maxLines = 2,
                )
            }

            // 底部控制栏（对齐 ChatGPT Voice：左侧“询问…”胶囊 + 中间静音圆键 + 右侧纯白 X 关闭键，已完整留出导航栏安全间距）
            Row(
                Modifier
                    .fillMaxWidth()
                    .padding(top = 8.dp, bottom = 14.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                // 左侧胶囊：快捷切人偶/发消息 + 内联“询问…”输入框 + 智能发送/声波指示
                Row(
                    Modifier
                        .weight(1f)
                        .height(52.dp)
                        .clip(CircleShape)
                        .background(Color(0xFF1F1F21))
                        .border(0.5.dp, Color.White.copy(alpha = 0.08f), CircleShape)
                        .padding(horizontal = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Box(
                        Modifier
                            .size(36.dp)
                            .clip(CircleShape)
                            .clickable {
                                if (stageOrigin.isNotBlank()) {
                                    live2dError = null
                                    live2dReady = false
                                    if (live2dEnabled) live2dWebView = null
                                    live2dEnabled = !live2dEnabled
                                }
                            },
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(Icons.Outlined.Add, tr("切换 Live2D"), Modifier.size(21.dp), tint = Color.White.copy(alpha = 0.88f))
                    }

                    Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
                        if (typedInput.isEmpty()) {
                            Text(
                                tr("询问…"),
                                color = Color.White.copy(alpha = 0.45f),
                                style = MaterialTheme.typography.bodyLarge,
                                maxLines = 1,
                            )
                        }
                        BasicTextField(
                            value = typedInput,
                            onValueChange = { typedInput = it },
                            singleLine = true,
                            textStyle = TextStyle(
                                color = Color.White,
                                fontSize = 15.5.sp,
                                fontWeight = FontWeight(400),
                            ),
                            cursorBrush = SolidColor(Color(0xFF38BDF8)),
                            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                            keyboardActions = KeyboardActions(onSend = {
                                val t = typedInput.trim()
                                if (t.isNotEmpty()) {
                                    typedInput = ""
                                    focusManager.clearFocus()
                                    submitSpokenTurn(t)
                                }
                            }),
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }

                    // 右侧动作钮：有输入时发送；录音收到人声时可一键提前发送；否则展示实时声波指示
                    val canSendTyped = typedInput.isNotBlank()
                    val canSendVoice = !canSendTyped && useRecorderEngine && phase == LivePhase.Listening && heardSpeech
                    Box(
                        Modifier
                            .size(36.dp)
                            .clip(CircleShape)
                            .background(
                                when {
                                    canSendTyped -> Color.White
                                    canSendVoice -> Color(0xFF0EA5E9)
                                    else -> Color.White.copy(alpha = 0.08f)
                                },
                            )
                            .clickable(enabled = canSendTyped || canSendVoice) {
                                if (canSendTyped) {
                                    val t = typedInput.trim()
                                    typedInput = ""
                                    focusManager.clearFocus()
                                    submitSpokenTurn(t)
                                } else if (canSendVoice) {
                                    finishRecorderAndSend()
                                }
                            },
                        contentAlignment = Alignment.Center,
                    ) {
                        when {
                            canSendTyped -> Icon(Icons.Outlined.ArrowUpward, tr("发送"), Modifier.size(18.dp), tint = Color.Black)
                            canSendVoice -> Icon(Icons.Outlined.Check, tr("立即发送语音"), Modifier.size(18.dp), tint = Color.White)
                            else -> Icon(
                                Icons.Outlined.GraphicEq,
                                null,
                                Modifier.size(18.dp),
                                tint = if (audioLevel > 0.14f) Color(0xFF38BDF8) else Color.White.copy(alpha = 0.55f),
                            )
                        }
                    }
                }

                // 中间静音 / 恢复聆听按钮
                val isPausedOrMuted = muted || phase == LivePhase.Paused
                Box(
                    Modifier
                        .size(52.dp)
                        .pressable {
                            if (!hasMicPerm) {
                                permLauncher.launch(Manifest.permission.RECORD_AUDIO)
                                return@pressable
                            }
                            if (isPausedOrMuted) {
                                muted = false
                                statusError = null
                                phase = LivePhase.Listening
                                listenNonce++
                            } else {
                                muted = true
                                speechGeneration++
                                pendingReplyForPrompt = null
                                stopListeningResources()
                                speech.stop()
                                phase = LivePhase.Paused
                            }
                        }
                        .clip(CircleShape)
                        .background(if (isPausedOrMuted) Color.White else Color(0xFF262628)),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        if (isPausedOrMuted) Icons.Outlined.MicOff else Icons.Outlined.Mic,
                        if (isPausedOrMuted) tr("取消静音") else tr("静音"),
                        Modifier.size(22.dp),
                        tint = if (isPausedOrMuted) Color.Black else Color.White,
                    )
                }

                // 右侧纯白圆形 X 关闭按钮（对齐 ChatGPT Voice 质感）
                Box(
                    Modifier
                        .size(52.dp)
                        .pressable {
                            shutdownAll()
                            onClose()
                        }
                        .clip(CircleShape)
                        .background(Color.White),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(Icons.Outlined.Close, tr("退出语音对话"), Modifier.size(22.dp), tint = Color.Black)
                }
            }
        }
    }
}

@Composable
private fun LiveChip(label: String, selected: Boolean, onClick: () -> Unit) {
    Text(
        label,
        color = if (selected) Color.White else Color.White.copy(alpha = 0.72f),
        style = MaterialTheme.typography.labelSmall,
        modifier = Modifier
            .clip(CircleShape)
            .background(if (selected) Color(0xFF0EA5E9).copy(alpha = 0.34f) else Color(0x991C1C1E))
            .border(0.5.dp, if (selected) Color(0xFF38BDF8).copy(alpha = 0.65f) else Color.White.copy(alpha = 0.12f), CircleShape)
            .clickable(onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 6.dp),
    )
}

/**
 * 仿 ChatGPT Advanced Voice 蓝天白云液态球：
 * 干净利落的纯圆裁剪 + 通透蔚蓝苍穹渐变 + 多层柔和翻涌的白云浪羽，实时随人声与 AI 播报能量呼吸流转。
 */
@Composable
private fun CloudVoiceOrb(
    phase: LivePhase,
    heardSpeech: Boolean,
    level: Float,
    onClick: () -> Unit,
) {
    val inf = rememberInfiniteTransition(label = "cloudOrb")
    val drift by inf.animateFloat(
        initialValue = 0f,
        targetValue = (2.0 * PI).toFloat(),
        animationSpec = infiniteRepeatable(tween(9000, easing = LinearEasing), RepeatMode.Restart),
        label = "drift",
    )
    val swell by inf.animateFloat(
        initialValue = 0.97f,
        targetValue = 1.035f,
        animationSpec = infiniteRepeatable(tween(2400, easing = LinearEasing), RepeatMode.Reverse),
        label = "swell",
    )
    val smoothLevel by animateFloatAsState(level, tween(90), label = "orbLevel")

    val skyTop by animateColorAsState(
        when {
            phase == LivePhase.Paused -> Color(0xFF283442)
            phase == LivePhase.Thinking || phase == LivePhase.Transcribing -> Color(0xFF1D4ED8)
            phase == LivePhase.Speaking -> Color(0xFF009EFF)
            heardSpeech -> Color(0xFF00B4FF)
            else -> Color(0xFF0096FF)
        },
        tween(320),
        label = "skyTop",
    )
    val skyMid by animateColorAsState(
        when {
            phase == LivePhase.Paused -> Color(0xFF475569)
            phase == LivePhase.Thinking || phase == LivePhase.Transcribing -> Color(0xFF38BDF8)
            phase == LivePhase.Speaking -> Color(0xFF3FD0FF)
            heardSpeech -> Color(0xFF4EE0FF)
            else -> Color(0xFF2CC5FF)
        },
        tween(320),
        label = "skyMid",
    )
    val cloudTint by animateColorAsState(
        when (phase) {
            LivePhase.Paused -> Color(0xFFDCE6F0)
            LivePhase.Thinking, LivePhase.Transcribing -> Color(0xFFE0F2FE)
            else -> Color(0xFFFFFFFF)
        },
        tween(320),
        label = "cloudTint",
    )

    val scale = (swell + smoothLevel * 0.08f).coerceIn(0.95f, 1.14f)
    val orbSize = (224f * scale).dp

    Box(
        Modifier
            .size(264.dp)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        // 极轻外层氛围微光（无粗边框）
        Canvas(Modifier.fillMaxSize()) {
            val r = size.minDimension * 0.5f
            drawCircle(
                brush = Brush.radialGradient(
                    colors = listOf(skyMid.copy(alpha = 0.22f + smoothLevel * 0.14f), Color.Transparent),
                    center = center,
                    radius = r,
                ),
                radius = r,
                center = center,
            )
        }

        // 干净利落的蓝天白云圆球主体
        Canvas(
            Modifier
                .size(orbSize)
                .clip(CircleShape),
        ) {
            val w = size.width
            val h = size.height
            val cx = w / 2f
            val cy = h / 2f
            val r = size.minDimension / 2f

            // 1. 通透天蓝底色（上深下浅的苍穹层次）
            drawRect(
                brush = Brush.linearGradient(
                    colors = listOf(skyTop, skyMid, Color(0xFFA7E8FF)),
                    start = Offset(w * 0.25f, 0f),
                    end = Offset(w * 0.78f, h),
                ),
            )

            // 2. 顶部柔和天光高光
            drawCircle(
                brush = Brush.radialGradient(
                    colors = listOf(Color(0xFF56DCFF).copy(alpha = 0.55f), Color.Transparent),
                    center = Offset(cx - r * 0.18f, cy - r * 0.42f),
                    radius = r * 0.85f,
                ),
                radius = r * 0.85f,
                center = Offset(cx - r * 0.18f, cy - r * 0.42f),
            )

            // 3. 斜向翻涌的多层柔白云海（模仿 ChatGPT 蓝白云球标志性斜切云带）
            val waveShift = smoothLevel * r * 0.16f
            val puffs = listOf(
                Triple(-0.52f, 0.34f, 0.62f),
                Triple(-0.18f, 0.26f, 0.66f),
                Triple(0.18f, 0.16f, 0.68f),
                Triple(0.56f, 0.02f, 0.64f),
                Triple(-0.28f, 0.68f, 0.78f),
                Triple(0.24f, 0.62f, 0.82f),
                Triple(0.64f, 0.46f, 0.72f),
            )
            puffs.forEachIndexed { i, (ox, oy, rad) ->
                val phaseAng = drift + i * 0.95f
                val dx = cos(phaseAng.toDouble()).toFloat() * r * (0.06f + smoothLevel * 0.05f)
                val dy = sin((phaseAng * 1.2f).toDouble()).toFloat() * r * (0.05f + smoothLevel * 0.04f) - waveShift
                val px = cx + ox * r + dx
                val py = cy + oy * r + dy
                val pr = r * rad * (1f + smoothLevel * 0.08f)
                drawCircle(
                    brush = Brush.radialGradient(
                        colors = listOf(
                            cloudTint.copy(alpha = if (i < 4) 0.94f else 0.98f),
                            cloudTint.copy(alpha = 0.62f),
                            Color(0xFFCFF4FF).copy(alpha = 0.18f),
                            Color.Transparent,
                        ),
                        center = Offset(px, py),
                        radius = pr,
                    ),
                    radius = pr,
                    center = Offset(px, py),
                )
            }

            // 4. 底部淡蓝空气透视柔光（使球体下部呈现清澈的冰蓝云雾质感）
            drawRect(
                brush = Brush.verticalGradient(
                    colors = listOf(Color.Transparent, Color(0x389BE8FF), Color(0x557AD8FF)),
                    startY = h * 0.52f,
                    endY = h,
                ),
            )
        }
    }
}

@SuppressLint("SetJavaScriptEnabled")
@Composable
private fun Live2DWebViewStage(
    url: String,
    onWebViewReady: (WebView) -> Unit,
    onStageLoaded: () -> Unit,
    onStageError: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val allowedUri = remember(url) { runCatching { Uri.parse(url) }.getOrNull() }
    val allowedHost = allowedUri?.host.orEmpty()
    val allowedScheme = allowedUri?.scheme.orEmpty()
    val allowedPort = allowedUri?.port ?: -1
    var activeView by remember { mutableStateOf<WebView?>(null) }

    DisposableEffect(Unit) {
        onDispose {
            activeView?.let { v ->
                runCatching { v.stopLoading() }
                runCatching { v.loadUrl("about:blank") }
                runCatching { v.destroy() }
            }
            activeView = null
        }
    }

    AndroidView(
        modifier = modifier,
        factory = { ctx ->
            if (BuildConfig.DEBUG) {
                WebView.setWebContentsDebuggingEnabled(true)
            }
            WebView(ctx).apply {
                layoutParams = ViewGroup.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT,
                    ViewGroup.LayoutParams.MATCH_PARENT,
                )
                // 使用不透明黑色底并保持默认 LAYER_TYPE_NONE（Activity 已开启原生硬件加速）：
                // 切勿对 WebView 调用 LAYER_TYPE_HARDWARE，否则会破坏 Chromium DrawFunctor 合成导致全屏黑屏
                setBackgroundColor(android.graphics.Color.BLACK)
                overScrollMode = View.OVER_SCROLL_NEVER
                settings.javaScriptEnabled = true
                settings.domStorageEnabled = true
                settings.useWideViewPort = true
                settings.loadWithOverviewMode = true
                settings.allowFileAccess = false
                settings.allowContentAccess = false
                @Suppress("DEPRECATION")
                settings.allowFileAccessFromFileURLs = false
                @Suppress("DEPRECATION")
                settings.allowUniversalAccessFromFileURLs = false
                settings.mediaPlaybackRequiresUserGesture = false
                webViewClient = object : WebViewClient() {
                    override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                        val u = request.url
                        val sameOrigin = u.scheme.equals(allowedScheme, true) &&
                            u.host.equals(allowedHost, true) &&
                            u.port == allowedPort
                        val safePath = (u.path ?: "").startsWith("/app")
                        return !(sameOrigin && safePath)
                    }
                    override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                        if (request.isForMainFrame) {
                            Log.w("LunarisLive2D", "MainFrame error: ${error.errorCode} ${error.description}")
                            post { onStageError(error.description?.toString() ?: tr("网络连接失败")) }
                        }
                    }
                    override fun onReceivedHttpError(view: WebView, request: WebResourceRequest, errorResponse: WebResourceResponse) {
                        if (request.isForMainFrame) {
                            Log.w("LunarisLive2D", "HTTP error: ${errorResponse.statusCode} ${request.url}")
                            post { onStageError("HTTP ${errorResponse.statusCode}") }
                        }
                    }
                }
                webChromeClient = object : WebChromeClient() {
                    override fun onPermissionRequest(request: PermissionRequest) {
                        request.deny()
                    }
                    override fun onConsoleMessage(cm: ConsoleMessage): Boolean {
                        if (BuildConfig.DEBUG || cm.messageLevel() == ConsoleMessage.MessageLevel.ERROR) {
                            Log.d("LunarisLive2D", "[JS ${cm.messageLevel()}] ${cm.message()} (${cm.sourceId()}:${cm.lineNumber()})")
                        }
                        return true
                    }
                }
                addJavascriptInterface(
                    object {
                        @JavascriptInterface
                        fun onReady(rig: String) {
                            Log.i("LunarisLive2D", "Stage ready: rig=$rig")
                            post { onStageLoaded() }
                        }

                        @JavascriptInterface
                        fun onError(msg: String) {
                            Log.e("LunarisLive2D", "Stage error: $msg")
                            post { onStageError(msg.ifBlank { tr("模型初始化失败") }) }
                        }

                        @JavascriptInterface
                        fun onTap(zone: String) {
                            // 触摸互动已由前端 Live2D 引擎即时响应
                        }
                    },
                    "LunarisStageBridge",
                )
                activeView = this
                onWebViewReady(this)
                loadUrl(url)
            }
        },
    )
}
