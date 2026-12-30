package app.lunaris.ui.chat

import androidx.compose.ui.focus.focusRequester
import app.lunaris.i18n.tr
import android.Manifest
import android.content.pm.PackageManager
import androidx.compose.material.icons.outlined.GraphicEq
import android.net.Uri
import android.widget.Toast
import androidx.compose.ui.unit.em
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.ui.zIndex
import androidx.compose.material.icons.outlined.ExpandLess
import androidx.compose.foundation.verticalScroll
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.material.icons.outlined.Close
import androidx.compose.ui.draw.drawBehind
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.border
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.width
import androidx.compose.ui.unit.sp
import androidx.compose.material.icons.outlined.PhotoLibrary
import androidx.compose.material.icons.outlined.Palette
import androidx.compose.material.icons.outlined.Tune
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.ArrowUpward
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.BugReport
import androidx.compose.material.icons.outlined.Business
import androidx.compose.material.icons.outlined.Forum
import androidx.compose.material.icons.outlined.MenuBook
import androidx.compose.material.icons.outlined.ChatBubbleOutline
import androidx.compose.material.icons.outlined.Code
import androidx.compose.material.icons.outlined.FileUpload
import androidx.compose.material.icons.outlined.EditNote
import androidx.compose.material.icons.outlined.Extension
import androidx.compose.material.icons.outlined.ExpandMore
import androidx.compose.material.icons.outlined.Mic
import androidx.compose.material.icons.outlined.Schedule
import androidx.compose.material.icons.outlined.Terminal
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Interests
import androidx.compose.material.icons.outlined.WorkspacePremium
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.MoreHoriz
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.Psychology
import androidx.compose.material.icons.outlined.Search
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material.icons.outlined.SmartToy
import androidx.compose.material.icons.outlined.Stop
import androidx.compose.material.icons.outlined.Web
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DrawerValue
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalNavigationDrawer
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberDrawerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import androidx.core.content.FileProvider
import androidx.lifecycle.repeatOnLifecycle
import app.lunaris.data.Artifact
import app.lunaris.data.Artifacts
import app.lunaris.data.MessageTree
import app.lunaris.net.ChatItem
import app.lunaris.net.Msg
import app.lunaris.ui.Dest
import app.lunaris.ui.Phase
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.IconButton44
import app.lunaris.ui.components.LunarisIcons
import app.lunaris.ui.components.card
import app.lunaris.ui.components.pressable
import app.lunaris.ui.readUri
import app.lunaris.ui.fileLimitMb
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.displayFont
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File
import java.time.LocalTime

@Composable
fun ChatScreen(
    session: Phase.SignedIn,
    vm: ChatViewModel,
    onNavigate: (Dest) -> Unit,
    onBalance: (Long) -> Unit,
    onBackToProject: (() -> Unit)? = null,
    accounts: List<app.lunaris.data.SavedAccount> = emptyList(),
    activeEmail: String? = null,
    onSwitchAccount: (app.lunaris.data.SavedAccount) -> Unit = {},
    onAddAccount: () -> Unit = {},
    onSwitchOrg: (String) -> Unit = {},
) {
    val state by vm.state.collectAsState()
    val activeOrg = session.orgs.firstOrNull { it.active }
    val inTeam = activeOrg?.type == "team"
    var spaces by remember { mutableStateOf(false) }
    if (spaces) app.lunaris.ui.screens.SpaceSwitcherSheet(session.orgs, onSwitchOrg, { onNavigate(Dest.Organizations) }) { spaces = false }
    var sharing by remember { mutableStateOf(false) }
    if (sharing) AlertDialog(
        onDismissRequest = { sharing = false },
        title = { Text(tr("共享给团队？")) },
        text = { Text(tr("设为团队可见后，团队成员可以查看整段对话（包括此前的内容和附件）并接着发言。继续吗？")) },
        confirmButton = { TextButton({ sharing = false; vm.setShared(true) }) { Text(tr("共享"), color = LunarisTheme.colors.accent) } },
        dismissButton = { TextButton({ sharing = false }) { Text(tr("取消"), color = LunarisTheme.colors.text) } },
        containerColor = LunarisTheme.colors.surface,
        shape = RoundedCornerShape(28.dp),
    )
    var showSwitcher by remember { mutableStateOf(false) }
    if (showSwitcher) app.lunaris.ui.components.AccountSwitcherSheet(accounts, activeEmail ?: session.me.email, onSwitchAccount, onAddAccount) { showSwitcher = false }
    val c = LunarisTheme.colors
    val context = LocalContext.current
    val density = LocalDensity.current
    val scope = rememberCoroutineScope()
    // Keep the state bound to the measured drawer. Replacing just the state
    // leaves the new instance without anchors when the width hasn't changed.
    val drawer = rememberDrawerState(DrawerValue.Closed)
    val focus = androidx.compose.ui.platform.LocalFocusManager.current
    LaunchedEffect(drawer.targetValue) { if (drawer.targetValue == DrawerValue.Open) focus.clearFocus() } // 收起键盘，别挡住会话列表
    val brand = session.boot.brand.name
    val plan = app.lunaris.ui.LocalPlan.current

    var input by rememberSaveable { mutableStateOf("") }
    var modelSheet by remember { mutableStateOf(false) }
    var addSheet by remember { mutableStateOf(false) }
    var artifactId by rememberSaveable { mutableStateOf<String?>(null) }
    var editing by rememberSaveable { mutableStateOf<String?>(null) } // 正在编辑的消息 id
    var gitSheet by remember { mutableStateOf(false) }
    var summarySheet by remember { mutableStateOf(false) }
    var shareSheet by remember { mutableStateOf(false) }
    var topActionsMenu by remember { mutableStateOf(false) }
    var liveOpen by remember { mutableStateOf(false) }
    var openAnnouncementId by remember { mutableStateOf<String?>(null) }
    var autoShownAnnouncementIds by rememberSaveable { mutableStateOf(emptyList<String>()) }

    LaunchedEffect(state.announcements) {
        if (openAnnouncementId == null) {
            val modalTarget = state.announcements.firstOrNull {
                (it.displayMode == "modal" || it.displayMode == "both") && it.id !in autoShownAnnouncementIds
            }
            if (modalTarget != null) {
                autoShownAnnouncementIds = autoShownAnnouncementIds + modalTarget.id
                openAnnouncementId = modalTarget.id
            }
        }
    }

    LaunchedEffect(session.models) { vm.setModels(session.models) }
    // 进入应用、登录、切换组织时都从服务端重新拉一遍（登录时带来的列表只是起点）
    LaunchedEffect(session.me.orgId) { vm.refreshModels() }
    val lifecycle = androidx.lifecycle.compose.LocalLifecycleOwner.current.lifecycle
    DisposableEffect(lifecycle, drawer) {
        val obs = androidx.lifecycle.LifecycleEventObserver { _, e ->
            // 不要在 ON_STOP 期间（Compose 帧时钟暂停）调用 drawer.snapTo，避免从其他应用返回后抽屉/手势状态卡死。
            if (e == androidx.lifecycle.Lifecycle.Event.ON_START) vm.refreshModels()
            if (e == androidx.lifecycle.Lifecycle.Event.ON_RESUME) {
                topActionsMenu = false
                addSheet = false
                modelSheet = false
                focus.clearFocus(force = true)
                if (drawer.currentValue != DrawerValue.Closed || drawer.targetValue != DrawerValue.Closed || drawer.isAnimationRunning) {
                    scope.launch { runCatching { drawer.snapTo(DrawerValue.Closed) } }
                }
            }
        }
        lifecycle.addObserver(obs)
        onDispose { lifecycle.removeObserver(obs) }
    }
    state.pendingDevice?.let {
        androidx.compose.material3.AlertDialog(
            onDismissRequest = vm::cancelPendingDevice,
            title = { Text(tr("让模型读取你的电脑")) },
            text = { Text(tr("模型读取到的文件内容会经过服务器转给模型供应商处理；服务器只保存截断后的结果。目前只能读取，不能修改或运行命令。")) },
            confirmButton = { androidx.compose.material3.TextButton(vm::confirmPendingDevice) { Text(tr("我知道了，继续"), color = c.accent) } },
            dismissButton = { androidx.compose.material3.TextButton(vm::cancelPendingDevice) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
            shape = RoundedCornerShape(28.dp),
        )
    }
    LaunchedEffect(state.prefill) { state.prefill?.let { input = it; vm.setPrefill(null) } }
    // 没发出去的内容放回原处：新消息回到输入框，编辑回到编辑框
    var editBack by rememberSaveable { mutableStateOf<String?>(null) }
    LaunchedEffect(state.returned) {
        vm.takeReturned()?.let { r -> if (r.editId != null) { editBack = r.text; editing = r.editId } else input = app.lunaris.data.ChatSync.giveBack(r.text, input) }
    }
    LaunchedEffect(session.me.id) { vm.refreshAll() }
    LaunchedEffect(session.boot.researchConfigured, session.boot.sandboxConfigured, plan.has("sandbox")) {
        vm.setFeatures(session.boot.researchConfigured, session.boot.sandboxConfigured && plan.has("sandbox"))
    }

    // 语音听写：录音 → 上传识别 → 把文字追加到输入框
    val speech = remember { SpeechPlayer(context) }
    DisposableEffect(Unit) { onDispose { speech.release() } }
    val recorder = remember { VoiceRecorder(context) }
    var recording by remember { mutableStateOf(false) }
    var voiceTurn by remember { mutableStateOf(false) }
    var spokenPrompt by remember { mutableStateOf<String?>(null) }
    var voiceSession by remember { mutableStateOf(0) }
    DisposableEffect(lifecycle) {
        val observer = androidx.lifecycle.LifecycleEventObserver { _, event ->
            if (event == androidx.lifecycle.Lifecycle.Event.ON_STOP) {
                recorder.cancel(); recording = false; speech.stop(); spokenPrompt = null; voiceSession++
            }
        }
        lifecycle.addObserver(observer)
        onDispose { lifecycle.removeObserver(observer); recorder.cancel(); voiceSession++ }
    }
    LaunchedEffect(state.busy, state.chatId, state.leaf) {
        val prompt = spokenPrompt ?: return@LaunchedEffect
        if (!state.busy) {
            spokenPrompt = null
            val last = state.path.lastOrNull()
            val sessionId = voiceSession
            if (last?.role == "assistant" && state.path.dropLast(1).lastOrNull()?.content?.text == prompt && last.content.text.isNotBlank()) {
                vm.speak(last.content.text, onAudio = { if (voiceSession == sessionId) speech.play(it) }, onFallback = { if (voiceSession == sessionId) speech.speakLocal(it) })
            }
        }
    }
    fun startRecording() {
        runCatching { recorder.start() }
            .onSuccess { recording = true }
            .onFailure { Toast.makeText(context, tr("无法开始录音"), Toast.LENGTH_SHORT).show() }
    }
    fun stopRecording() {
        recording = false
        val quick = voiceTurn
        val sessionId = voiceSession
        val original = state.chatId
        val f = recorder.stop()
        if (f == null) {
            Toast.makeText(context, tr("录音太短"), Toast.LENGTH_SHORT).show()
            return
        }
        scope.launch {
            val bytes = withContext(Dispatchers.IO) { f.readBytes().also { f.delete() } }
            vm.dictate("voice.m4a", "audio/mp4", bytes) { t ->
                if (voiceSession == sessionId && vm.state.value.chatId == original && t.isNotBlank()) {
                    if (quick && input.isBlank() && vm.state.value.files.isEmpty() && !vm.state.value.busy) {
                        spokenPrompt = t.trim()
                        vm.send(t.trim())
                    } else input = listOf(input.trim(), t.trim()).filter { it.isNotEmpty() }.joinToString(" ")
                }
            }
        }
    }
    val micPermission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { ok ->
        if (ok) startRecording() else Toast.makeText(context, tr("需要麦克风权限才能语音输入"), Toast.LENGTH_SHORT).show()
    }
    fun onMic() {
        when {
            recording -> stopRecording()
            ContextCompat.checkSelfPermission(context, Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED -> startRecording()
            else -> micPermission.launch(Manifest.permission.RECORD_AUDIO)
        }
    }
    LaunchedEffect(Unit) { vm.balance.collect { onBalance(it) } }
    LaunchedEffect(state.notice) {
        state.notice?.let { Toast.makeText(context, it, Toast.LENGTH_SHORT).show(); vm.clearNotice() }
    }
    LaunchedEffect(state.error) {
        state.error?.let { Toast.makeText(context, it, Toast.LENGTH_SHORT).show(); vm.clearError() }
    }
    BackHandler(drawer.isOpen) { scope.launch { drawer.close() } }

    fun attachAll(uris: List<Uri>) {
        scope.launch {
            for (uri in uris) {
                val file = withContext(Dispatchers.IO) { readUri(context, uri) }
                if (file == null) Toast.makeText(context, tr("无法读取文件，或文件超过 20MB"), Toast.LENGTH_SHORT).show()
                else if (file.third.size > plan.fileLimitMb() * 1024 * 1024) Toast.makeText(context, tr("单个文件不能超过 {0}MB", plan.fileLimitMb()), Toast.LENGTH_SHORT).show()
                else vm.attach(file.first, file.second, file.third)
            }
        }
    }

    val filePicker = rememberLauncherForActivityResult(ActivityResultContracts.GetMultipleContents()) { attachAll(it) }
    val archivePicker = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { uri ->
        if (uri != null) scope.launch {
            val file = withContext(Dispatchers.IO) { readUri(context, uri) }
            if (file == null) Toast.makeText(context, tr("无法读取这个文件，或超过 20MB"), Toast.LENGTH_SHORT).show()
            else vm.pickArchive(file.first, file.second, file.third)
        }
    }
    val photoPicker = rememberLauncherForActivityResult(ActivityResultContracts.GetMultipleContents()) { attachAll(it) }
    var cameraUri by remember { mutableStateOf<Uri?>(null) }
    val camera = rememberLauncherForActivityResult(ActivityResultContracts.TakePicture()) { ok ->
        val u = cameraUri
        cameraUri = null
        if (ok && u != null) attachAll(listOf(u))
    }
    fun startCamera() {
        runCatching {
            val dir = File(context.cacheDir, "images").apply { mkdirs() }
            val uri = FileProvider.getUriForFile(context, "${context.packageName}.files", File(dir, "photo_${System.currentTimeMillis()}.jpg"))
            cameraUri = uri
            camera.launch(uri)
        }.onFailure { Toast.makeText(context, tr("无法打开相机"), Toast.LENGTH_SHORT).show() }
    }

    val path = state.path
    val artifactVersions = remember(path) {
        val map = LinkedHashMap<String, MutableList<Artifact>>()
        for (m in path) if (m.role == "assistant") for (a in Artifacts.of(m.content.text)) map.getOrPut(a.identifier) { mutableListOf() } += a
        map
    }

    // 从 Artifacts 总览点进来：对话加载完后自动打开对应的 artifact
    LaunchedEffect(state.openArtifact, artifactVersions) {
        val id = state.openArtifact
        if (id != null && artifactVersions.containsKey(id)) {
            artifactId = id
            vm.consumeArtifact()
        }
    }

    Box(Modifier.fillMaxSize()) {
    ModalNavigationDrawer(
        drawerState = drawer,
        scrimColor = Color.Black.copy(alpha = 0.4f),
        drawerContent = {
            Sidebar(
                brand = brand,
                email = session.me.email,
                avatarUrl = session.me.avatarUrl,
                activeOrg = activeOrg,
                onSpaces = { spaces = true },
                chats = state.chats.filter { it.mode != "code" },
                onlineDevices = state.devices.count { it.online },
                current = state.chatId,
                onNew = { vm.setMode("chat"); vm.newChat(); scope.launch { drawer.close() } },
                onOpen = { vm.open(it); scope.launch { drawer.close() } },
                onPin = vm::togglePin,
                onRename = vm::rename,
                onDelete = vm::delete,
                onNavigate = { d ->
                    onNavigate(d)
                    scope.launch {
                        kotlinx.coroutines.delay(220)
                        drawer.snapTo(DrawerValue.Closed)
                    }
                },
                onAvatarLong = { showSwitcher = true },
            )
        },
    ) {
        Box(Modifier.fillMaxSize().background(c.bg)) {
            var topH by remember { mutableStateOf(0.dp) }
            var bottomH by remember { mutableStateOf(0.dp) }
            val list = rememberLazyListState()

            // 跟随到底部：只在用户没有自己翻动时才跟随流式输出。用户一旦手动拖动（往上翻去看开头）就停止跟随，
            // 松手也不会被拉回底部；用户自己滑到底部、或者发出新消息时，才重新开始跟随。
            var follow by rememberSaveable { mutableStateOf(true) } // 旋转后保持：在翻看历史时不能被拉回底部
            LaunchedEffect(list) {
                list.interactionSource.interactions.collect { if (it is androidx.compose.foundation.interaction.DragInteraction.Start) follow = false }
            }
            // 滚回底部附近（距末尾不到 72dp）就恢复跟随；不在底部附近时保持用户的位置
            val nearPx = with(density) { 72.dp.toPx() }
            val nearBottom by remember(nearPx) {
                androidx.compose.runtime.derivedStateOf {
                    val info = list.layoutInfo
                    val last = info.visibleItemsInfo.lastOrNull()
                    isNearBottom(last?.index, last?.let { it.offset + it.size } ?: 0, info.totalItemsCount, info.viewportEndOffset - info.afterContentPadding, nearPx)
                }
            }
            LaunchedEffect(nearBottom) { if (nearBottom == true) follow = true }
            // 旋转后回到原来读到的地方（Markdown 晚一步量出高度，多校正几次；用户一拖动就停）
            val anchor = rememberSaveable(saver = ScrollAnchor.saver(list)) { ScrollAnchor.NONE }
            LaunchedEffect(Unit) {
                if (anchor.index < 0) return@LaunchedEffect
                repeat(4) {
                    if (follow || list.isScrollInProgress) return@LaunchedEffect
                    val size = list.layoutInfo.visibleItemsInfo.firstOrNull { it.index == anchor.index }?.size
                    list.scrollToItem(anchor.index, size?.let(anchor::offsetIn) ?: 0)
                    kotlinx.coroutines.delay(60)
                }
            }
            // 文字平滑显示、键盘弹出都会在最后一个增量之后继续改变高度（回复在后台结束、回到前台时尤其明显）：
            // 生成期间和刚结束的一小段时间里，跟随状态下只要底部被挤出去就补到底。
            var settling by remember { mutableStateOf(false) }
            LaunchedEffect(state.busy) {
                if (state.busy) settling = true
                // 只算在前台的时间：后台不重新布局，回到前台才会量出变长的内容
                else if (settling) lifecycle.repeatOnLifecycle(androidx.lifecycle.Lifecycle.State.STARTED) { kotlinx.coroutines.delay(2000); settling = false }
            }
            LaunchedEffect(list) {
                androidx.compose.runtime.snapshotFlow { list.layoutInfo }
                    .collect { if (settling && follow && list.canScrollForward && !list.isScrollInProgress) list.scrollBy(1_000_000f) }
            }
            val lastMsg = path.lastOrNull()
            val lastSignal = (lastMsg?.content?.text?.length ?: 0) +
                (lastMsg?.content?.reasoning?.length ?: 0) +
                (lastMsg?.content?.steps?.size ?: 0) * 100 +
                (lastMsg?.content?.media?.size ?: 0) * 100
            var lastChat by rememberSaveable { mutableStateOf<String?>(null) }
            var lastSize by rememberSaveable { mutableStateOf(0) }
            LaunchedEffect(state.chatId, path.size, lastSignal) {
                if (path.isEmpty()) { lastChat = null; return@LaunchedEffect }
                if (lastChat != state.chatId) {
                    lastChat = state.chatId
                    follow = true
                    list.scrollToItem(0) // 切换对话时清掉上一个对话的滚动位置
                    list.scrollBy(1_000_000f)
                    // Markdown / 图片晚一步量出高度时内容会继续变长，补几次贴底（用户一拖动就停）
                    repeat(4) { kotlinx.coroutines.delay(120); if (follow) list.scrollBy(1_000_000f) }
                }
                // 出现新消息（发送、收到回复开头）时回到跟随状态；只是同一条消息的文字变长则尊重用户当前位置
                if (path.size != lastSize) { lastSize = path.size; follow = true }
                if (follow) list.scrollBy(1_000_000f)
            }

            // 不在底部时平滑浮现回底胶囊：流式输出显示“有新内容 ↓”，历史翻看显示“回到底部 ↓”
            val reduceMotion = app.lunaris.ui.components.LocalReduceMotion.current
            Box(Modifier.fillMaxSize().zIndex(2f).padding(bottom = bottomH + 12.dp), contentAlignment = Alignment.BottomCenter) {
                AnimatedVisibility(
                    visible = (!follow || !state.busy) && nearBottom == false && path.isNotEmpty(),
                    enter = if (reduceMotion) fadeIn(tween(120)) else fadeIn(tween(160, easing = app.lunaris.ui.theme.Motion.easeOut)) + slideInVertically(tween(180, easing = app.lunaris.ui.theme.Motion.easeOut)) { it / 2 } + scaleIn(tween(160, easing = app.lunaris.ui.theme.Motion.easeOut), initialScale = 0.94f),
                    exit = if (reduceMotion) fadeOut(tween(100)) else fadeOut(tween(130, easing = app.lunaris.ui.theme.Motion.easeOut)) + slideOutVertically(tween(130, easing = app.lunaris.ui.theme.Motion.easeOut)) { it / 3 } + scaleOut(tween(130, easing = app.lunaris.ui.theme.Motion.easeOut), targetScale = 0.95f),
                ) {
                    Text(
                        if (state.busy) tr("有新内容 ↓") else tr("回到底部 ↓"),
                        style = MaterialTheme.typography.labelLarge,
                        color = c.onInk,
                        modifier = Modifier
                            .pressable {
                                follow = true
                                scope.launch {
                                    val last = (list.layoutInfo.totalItemsCount - 1).coerceAtLeast(0)
                                    list.animateScrollToItem(last)
                                    list.scrollBy(1_000_000f)
                                }
                            }
                            .clip(CircleShape)
                            .background(c.ink)
                            .padding(horizontal = 16.dp, vertical = 10.dp),
                    )
                }
            }
            val gens = state.localGens.filter { g -> g.chatId == state.chatId && state.msgs.none { m -> m.content.media?.any { it.generationId == g.generationId } == true } }
            val showEmpty = state.empty && gens.isEmpty()
            AnimatedContent(
                targetState = showEmpty,
                transitionSpec = {
                    if (reduceMotion) fadeIn(tween(90)) togetherWith fadeOut(tween(70))
                    else (fadeIn(tween(200, easing = app.lunaris.ui.theme.Motion.easeOut)) + slideInVertically(tween(200, easing = app.lunaris.ui.theme.Motion.easeOut)) { 14 }) togetherWith
                        fadeOut(tween(110, easing = app.lunaris.ui.theme.Motion.easeOut))
                },
                modifier = Modifier.fillMaxSize(),
                label = "chatEmptySwap",
            ) { isEmpty ->
                if (isEmpty) {
                    EmptyState(state, session.me.displayName, session.me.email, Modifier.padding(top = topH, bottom = bottomH), vm::setCodeRepo, vm::setCodeBranch, vm::setCodePermission) { input = it }
                } else {
                    LazyColumn(
                        state = list,
                        contentPadding = PaddingValues(start = Space.s4, end = Space.s4, top = topH + Space.s2, bottom = bottomH + Space.s4),
                        verticalArrangement = Arrangement.spacedBy(Space.s6),
                        modifier = Modifier.fillMaxSize(),
                    ) {
                        items(path, key = { it.id }) { m ->
                            val sibs = MessageTree.siblings(state.msgs, m)
                            val idx = sibs.indexOfFirst { it.id == m.id }
                            val versions = if (sibs.size > 1) idx to sibs.size else null
                            val switch: (Int) -> Unit = { d -> sibs.getOrNull(idx + d)?.let(vm::switchVersion) }
                            Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
                                Box(Modifier.widthIn(max = 720.dp).fillMaxWidth()) {
                                    if (m.role == "user") {
                                        UserMessage(m, versions, state.busy, switch, author = m.author?.takeIf { state.chatShared || !state.chatMine }, canEdit = state.chatMine) { editing = m.id }
                                    } else {
                                        AssistantMessage(
                                            m, versions, state.busy, artifactId, switch,
                                            onRegenerate = m.parentId?.let { { vm.regenerate(m) } },
                                            onOpenArtifact = { artifactId = it.identifier },
                                            onApprove = vm::approve,
                                            onSpeak = if (plan.has("speech")) ({ t -> vm.speak(t, onAudio = { b -> speech.play(b) }, onFallback = { speech.speakLocal(it) }) }) else null,
                                            onRegenerateImage = vm::prefillImage,
                                        )
                                    }
                                }
                            }
                        }
                        items(gens, key = { "g-" + it.generationId }) { g ->
                            Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
                                Column(Modifier.widthIn(max = 720.dp).fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(Space.s3)) {
                                    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.CenterEnd) {
                                        Text(
                                            g.prompt, Modifier.widthIn(max = 300.dp).clip(RoundedCornerShape(20.dp)).background(c.subtle).padding(horizontal = 16.dp, vertical = 10.dp),
                                            style = MaterialTheme.typography.bodyLarge, color = c.text,
                                        )
                                    }
                                    GenerationInline(g.generationId, onRegenerate = vm::prefillImage)
                                }
                            }
                        }
                    }
                }
            }

            // 顶栏：左侧菜单、中间对话标题、右侧临时对话 / 新对话。无底板，内容从下方滚过时用渐变遮罩
            Column(
                Modifier
                    .fillMaxWidth()
                    .background(Brush.verticalGradient(0f to c.bg, 0.8f to c.bg, 1f to Color.Transparent))
                    .onSizeChanged { topH = with(density) { it.height.toDp() } } // 在内边距之前测量，含状态栏高度
                    .statusBarsPadding()
                    .padding(horizontal = Space.s1, vertical = Space.s1),
            ) {
                Row(Modifier.fillMaxWidth().height(50.dp), verticalAlignment = Alignment.CenterVertically) {
                    if (onBackToProject != null) IconButton44(Icons.AutoMirrored.Outlined.ArrowBack, tr("返回项目"), onBackToProject, tint = c.text)
                    else IconButton44(LunarisIcons.MenuShort, tr("打开侧边栏"), {
                        focus.clearFocus(force = true)
                        scope.launch {
                            if (drawer.isOpen) {
                                runCatching { drawer.close() }.onFailure { runCatching { drawer.snapTo(DrawerValue.Closed) } }
                            } else {
                                runCatching { drawer.open() }.onFailure { runCatching { drawer.snapTo(DrawerValue.Open) } }
                            }
                        }
                    }, tint = c.text)
                    val headerKey = when {
                        state.empty && onBackToProject == null -> "mode"
                        state.temporary -> "temp"
                        else -> "title:${state.currentTitle}"
                    }
                    AnimatedContent(
                        targetState = headerKey,
                        transitionSpec = {
                            val d = if (reduceMotion) 0 else 150
                            fadeIn(tween(d, easing = app.lunaris.ui.theme.Motion.easeOut)) togetherWith fadeOut(tween((d * 0.7f).toInt()))
                        },
                        modifier = Modifier.weight(1f),
                        label = "topHeaderCenter",
                    ) { hk ->
                        when {
                            hk == "mode" -> Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                                ModeSwitch(state.mode) { m ->
                                    if (m == "code" && !plan.has("code")) Toast.makeText(context, app.lunaris.net.planText(tr("当前套餐不包含 Code"), tr("管理员未开放 Code")), Toast.LENGTH_SHORT).show() else vm.setMode(m)
                                }
                            }
                            hk == "temp" -> Row(
                                Modifier.fillMaxWidth().padding(horizontal = Space.s2),
                                horizontalArrangement = Arrangement.Center,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Icon(LunarisIcons.Ghost, null, Modifier.size(17.dp), tint = c.accent)
                                Spacer(Modifier.width(6.dp))
                                Text(
                                    tr("临时对话"),
                                    style = MaterialTheme.typography.titleMedium,
                                    color = c.text,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            else -> Text(
                                state.currentTitle.ifBlank { tr("新对话") } + (if (!state.chatMine) tr(" · 同事的对话") else ""),
                                Modifier.fillMaxWidth().padding(horizontal = Space.s1),
                                style = MaterialTheme.typography.titleMedium, color = c.text, textAlign = TextAlign.Start, maxLines = 1, overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                    if (state.empty) {
                        IconButton44(LunarisIcons.Ghost, if (state.temporary) tr("关闭临时对话") else tr("开启临时对话"), vm::toggleTemporary, tint = if (state.temporary) c.accent else c.text)
                    } else {
                        val canShareOrSummarize = !state.temporary && state.chatId != null && path.isNotEmpty()
                        val showGit = state.mode == "code" && state.chatCode?.environment == "cloud"
                        if (canShareOrSummarize && !showGit && !inTeam) {
                            IconButton44(Icons.Outlined.Description, tr("对话概要总结"), { summarySheet = true }, tint = c.text)
                            IconButton44(Icons.Outlined.Share, tr("分享对话"), { shareSheet = true }, tint = c.text)
                        } else if (canShareOrSummarize || showGit) {
                            Box {
                                IconButton44(Icons.Outlined.MoreVert, tr("更多操作"), { if (inTeam) vm.loadShareState(); topActionsMenu = true }, tint = c.text)
                                DropdownMenu(topActionsMenu, { topActionsMenu = false }, containerColor = c.surface) {
                                    if (inTeam && state.chatInTeam && state.chatMine && !state.temporary) {
                                        DropdownMenuItem(
                                            text = { Text(if (state.chatShared) tr("收回团队共享") else tr("共享给团队")) },
                                            leadingIcon = { Icon(Icons.Outlined.Business, null, Modifier.size(18.dp), tint = c.text2) },
                                            onClick = { topActionsMenu = false; if (state.chatShared) vm.setShared(false) else sharing = true },
                                        )
                                    }
                                    if (canShareOrSummarize) {
                                        DropdownMenuItem(
                                            text = { Text(tr("对话概要总结")) },
                                            leadingIcon = { Icon(Icons.Outlined.Description, null, Modifier.size(18.dp), tint = c.text2) },
                                            onClick = { topActionsMenu = false; summarySheet = true },
                                        )
                                        if (state.chatMine) DropdownMenuItem(
                                            text = { Text(if (inTeam) tr("公开链接分享") else tr("分享对话")) },
                                            leadingIcon = { Icon(Icons.Outlined.Share, null, Modifier.size(18.dp), tint = c.text2) },
                                            onClick = { topActionsMenu = false; shareSheet = true },
                                        )
                                    }
                                    if (showGit) {
                                        DropdownMenuItem(
                                            text = { Text("Git") },
                                            leadingIcon = { Icon(Icons.Outlined.Terminal, null, Modifier.size(18.dp), tint = c.text2) },
                                            onClick = { topActionsMenu = false; gitSheet = true },
                                        )
                                    }
                                }
                            }
                        }
                        IconButton44(Icons.Outlined.EditNote, tr("新对话"), vm::newChat, tint = c.text)
                    }
                }
                val bannerAnn = state.announcements.firstOrNull { it.displayMode == "banner" || it.displayMode == "both" }
                if (bannerAnn != null) {
                    AnnouncementBanner(
                        ann = bannerAnn,
                        onOpen = { openAnnouncementId = bannerAnn.id },
                        onDismiss = if (bannerAnn.dismissible) ({ vm.dismissAnnouncement(bannerAnn.id) }) else null,
                    )
                }
            }

            // 输入框：贴底悬浮、跟随键盘
            Column(
                Modifier
                    .align(Alignment.BottomCenter)
                    .fillMaxWidth()
                    .background(Brush.verticalGradient(0f to Color.Transparent, 0.3f to c.bg, 1f to c.bg))
                    .onSizeChanged { bottomH = with(density) { it.height.toDp() } } // 含导航栏与键盘高度
                    .navigationBarsPadding()
                    .imePadding()
                    .padding(horizontal = Space.s3, vertical = Space.s2),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Composer(
                    state = state,
                    placeholder = if (state.mode == "code") tr("描述你想构建或修复的内容…") else if (state.img.on) tr("描述你想生成的图片，或点 + 添加参考图…") else tr("与 {0} 对话…", brand),
                    input = input,
                    onInput = { input = it },
                    micAvailable = session.boot.transcribeConfigured && plan.has("transcribe"),
                    recording = recording,
                    onMic = { if (!recording) voiceTurn = false; onMic() },
                    realtime = {},
                    onVoice = if (state.mode == "chat" && state.model.isNotBlank() && !state.img.on) ({
                        speech.stop()
                        recorder.cancel()
                        recording = false
                        liveOpen = true
                    }) else null,
                    onCancelMic = { recorder.cancel(); recording = false },
                    onPlus = { addSheet = true },
                    onModel = { vm.refreshModels(); modelSheet = true },
                    onSend = { vm.send(it) },
                    onImageOpts = vm::setImageOpts,
                    onStop = vm::stop,
                    onRemoveFile = vm::removeFile,
                    onClearSandbox = vm::clearSandbox,
                    onClearResearch = vm::clearResearch,
                    onClearSearch = vm::resetSearchToAuto,
                    onClearProject = { vm.pickProject(null) },
                    onClearAssistant = { vm.pickAssistant(null) },
                    onClearDevice = { vm.selectDevice(null) },
                )
            }
        }
    }

    if (liveOpen) {
        LiveVoiceOverlay(
            state = state,
            vm = vm,
            speech = speech,
            serverBaseUrl = vm.serverBaseUrl,
            transcribeAvailable = session.boot.transcribeConfigured && plan.has("transcribe"),
            realtimeModel = session.me.realtimeModel,
            onPickModel = { vm.refreshModels(); modelSheet = true },
            onClose = { liveOpen = false },
            modifier = Modifier.zIndex(60f),
        )
    }
    }
    if (modelSheet) ModelSheet(state.models, state.model, state.effort, vm::selectModel, vm::setEffort, locked = state.lockedModels, imageModels = state.imageModels, imageModel = state.defaults["image"]?.model.orEmpty(), onImageModel = { vm.setDefaultModel("image", it); vm.rememberImageModel(it) }, recent = state.recentModels, recentImages = state.recentImages) { modelSheet = false }
    if (addSheet) {
        AddSheet(
            state,
            searchAvailable = session.boot.searchConfigured,
            sandboxAvailable = session.boot.sandboxConfigured,
            researchAvailable = session.boot.researchConfigured,
            allowAutoApproval = session.boot.allowAutoApproval,
            onCamera = { addSheet = false; startCamera() },
            onPhotos = { addSheet = false; photoPicker.launch("image/*") },
            onFiles = { addSheet = false; filePicker.launch("*/*") },
            onSearch = vm::cycleSearch,
            onSandbox = vm::toggleSandbox,
            onConnector = vm::toggleConnector,
            onMemory = vm::toggleMemory,
            onResearch = vm::toggleResearch,
            onApproval = vm::setToolApproval,
            onLoadSkills = vm::loadSkills,
            onSkill = vm::toggleSkill,
            onTemporary = vm::toggleTemporary,
            onProject = vm::pickProject,
            onAssistant = vm::pickAssistant,
            onImageModel = { vm.setDefaultModel("image", it) },
            onImageMode = { addSheet = false; vm.toggleImageMode() },
            onRepo = { r, b -> vm.setCodeRepo(r); vm.setCodeBranch(b) },
            onPickArchive = { addSheet = false; archivePicker.launch("*/*") },
            onLoadDevices = vm::loadDevices,
            onLoadPersona = vm::loadAccountPersona,
            onPersona = vm::setPersona,
            onDevice = vm::selectDevice,
            onClearArchive = vm::clearArchive,
            onCodePermission = vm::setCodePermission,
            onDismiss = { addSheet = false },
        )
    }
    if (gitSheet) GitSheet(vm) { gitSheet = false }
    if (summarySheet && state.chatId != null) {
        ChatSummarySheet(chatId = state.chatId!!, chatTitle = state.currentTitle) { summarySheet = false }
    }
    if (shareSheet && state.chatId != null) {
        ChatShareSheet(chatId = state.chatId!!, chatTitle = state.currentTitle, msgs = path) { shareSheet = false }
    }
    artifactId?.let { artifactVersions[it] }?.let { versions ->
        ArtifactSheet(versions, onShare = if (plan.has("artifactShare")) ({ ident, email -> vm.shareArtifact(ident, email) }) else null) { artifactId = null }
    }
    editing?.let { id -> state.msgs.firstOrNull { it.id == id } }?.let { m ->
        EditDialog(editBack ?: m.content.text, onDismiss = { editing = null; editBack = null }) { text -> editing = null; editBack = null; vm.edit(m, text) }
    }
    openAnnouncementId?.let { annId -> state.announcements.firstOrNull { it.id == annId } }?.let { ann ->
        AnnouncementDetailSheet(
            ann = ann,
            onSelectModel = { slug ->
                if (state.models.any { it.id == slug }) {
                    vm.selectModel(slug)
                    val label = state.models.firstOrNull { it.id == slug }?.displayName ?: slug
                    Toast.makeText(context, tr("已切换至 {0}", label), Toast.LENGTH_SHORT).show()
                } else {
                    vm.refreshModels()
                    Toast.makeText(context, tr("正在刷新模型列表，请稍后重试"), Toast.LENGTH_SHORT).show()
                }
            },
            onOpenSettings = { tab ->
                val dest = when (tab.lowercase()) {
                    "billing", "plan", "store", "upgrade" -> if (session.boot.billing.enabled) Dest.SettingsBilling else Dest.Settings
                    "usage" -> Dest.Usage
                    "downloads" -> Dest.Downloads
                    "account" -> Dest.SettingsAccount
                    else -> Dest.Settings
                }
                onNavigate(dest)
            },
            onOpenUrl = { url ->
                if (url.startsWith("https://") || url.startsWith("http://")) {
                    runCatching {
                        context.startActivity(android.content.Intent(android.content.Intent.ACTION_VIEW, Uri.parse(url)))
                    }
                }
            },
            onDismissForever = if (ann.dismissible) ({ vm.dismissAnnouncement(ann.id) }) else null,
            onClose = { openAnnouncementId = null },
        )
    }
}

private data class CodeQuickAction(
    val icon: ImageVector,
    val tint: Color,
    val title: String,
    val subtitle: String,
    val prompt: String,
)

@Composable
private fun EmptyState(
    state: ChatUiState, displayName: String?, email: String, modifier: Modifier,
    onRepo: (String) -> Unit, onBranch: (String) -> Unit, onPermission: (String) -> Unit,
    onSuggest: (String) -> Unit,
) {
    val c = LunarisTheme.colors
    Column(
        modifier.fillMaxSize().padding(horizontal = Space.s6).padding(bottom = 24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
    ) {
        val code = state.mode == "code"
        val reduce = app.lunaris.ui.components.LocalReduceMotion.current
        AnimatedVisibility(
            visible = state.temporary,
            enter = if (reduce) fadeIn(tween(100)) else fadeIn(tween(200, easing = app.lunaris.ui.theme.Motion.easeOut)) + scaleIn(tween(200, easing = app.lunaris.ui.theme.Motion.easeOut), initialScale = 0.9f),
            exit = if (reduce) fadeOut(tween(80)) else fadeOut(tween(140)) + scaleOut(tween(140), targetScale = 0.92f),
        ) {
            Column(horizontalAlignment = Alignment.CenterHorizontally) {
                Icon(LunarisIcons.Ghost, null, Modifier.size(44.dp), tint = c.text)
                Spacer(Modifier.height(Space.s3))
            }
        }
        val g = remember(
            state.chatId,
            state.mode,
            state.temporary,
            state.persGreetingName,
            state.persNickname,
            state.persShowGreetingName,
            displayName,
            email,
        ) {
            Greetings.pick(
                code = code,
                temporary = state.temporary,
                greetingName = state.persGreetingName,
                nickname = state.persNickname,
                showGreetingName = state.persShowGreetingName,
                displayName = displayName,
                email = email,
            )
        }
        AnimatedContent(
            targetState = g,
            transitionSpec = {
                if (reduce) fadeIn(tween(90)) togetherWith fadeOut(tween(70))
                else (fadeIn(tween(190, easing = app.lunaris.ui.theme.Motion.easeOut)) + slideInVertically(tween(190, easing = app.lunaris.ui.theme.Motion.easeOut)) { 10 }) togetherWith
                    fadeOut(tween(100))
            },
            label = "greetingText",
        ) { greeting ->
            val compact = greeting.length > 8
            Text(
                greeting,
                style = MaterialTheme.typography.displaySmall.copy(
                    fontFamily = displayFont(greeting),
                    fontSize = if (compact) 25.sp else 29.sp,
                    lineHeight = if (compact) 33.sp else 38.sp,
                    fontWeight = androidx.compose.ui.text.font.FontWeight(400),
                    letterSpacing = (-0.01).em,
                ),
                color = c.text,
                textAlign = TextAlign.Center,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
        AnimatedVisibility(
            visible = state.temporary,
            enter = if (reduce) fadeIn(tween(90)) else expandVertically(tween(170, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeIn(tween(170)),
            exit = if (reduce) fadeOut(tween(70)) else shrinkVertically(tween(130, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeOut(tween(100)),
        ) {
            Column(horizontalAlignment = Alignment.CenterHorizontally) {
                Spacer(Modifier.height(Space.s2))
                Text(tr("不保存历史，也不读写记忆"), style = MaterialTheme.typography.bodyMedium, color = c.text2)
            }
        }
        if (code && !state.temporary) {
            Spacer(Modifier.height(Space.s2))
            Text(
                tr("云端沙箱 · 编写与运行"),
                textAlign = TextAlign.Center,
                style = MaterialTheme.typography.labelMedium,
                color = c.text3,
            )
            Spacer(Modifier.height(24.dp))
            val actions = listOf(
                CodeQuickAction(Icons.Outlined.Terminal, c.accent, tr("写脚本"), tr("批处理与自动化"), tr("写一个脚本，批量重命名文件")),
                CodeQuickAction(Icons.Outlined.BugReport, Color(0xFFC25E4A), tr("修 Bug"), tr("定位并修复问题"), tr("帮我定位并修复这段代码的 bug：")),
                CodeQuickAction(Icons.Outlined.Web, Color(0xFF4A7298), tr("做原型"), tr("可交互网页预览"), tr("做一个简洁、可交互的网页原型：")),
                CodeQuickAction(Icons.Outlined.Code, Color(0xFF4E8264), tr("读代码"), tr("解析与重构建议"), tr("解释这段代码并给出改进建议：")),
            )
            Column(
                Modifier.fillMaxWidth().widthIn(max = 360.dp).padding(horizontal = Space.s2),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                actions.chunked(2).forEach { pair ->
                    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        pair.forEach { item ->
                            Column(
                                Modifier
                                    .weight(1f)
                                    .pressable { onSuggest(item.prompt) }
                                    .clip(RoundedCornerShape(20.dp))
                                    .background(c.surface)
                                    .border(0.75.dp, c.line, RoundedCornerShape(20.dp))
                                    .padding(horizontal = 14.dp, vertical = 14.dp),
                                verticalArrangement = Arrangement.spacedBy(10.dp),
                            ) {
                                Box(
                                    Modifier
                                        .size(36.dp)
                                        .clip(RoundedCornerShape(11.dp))
                                        .background(item.tint.copy(alpha = 0.12f)),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Icon(item.icon, null, Modifier.size(19.dp), tint = item.tint)
                                }
                                Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                    Text(item.title, style = MaterialTheme.typography.titleSmall, color = c.text, maxLines = 1)
                                    Text(item.subtitle, style = MaterialTheme.typography.labelSmall, color = c.text3, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                }
                            }
                        }
                    }
                }
            }
        }
        if (state.models.isEmpty()) {
            Spacer(Modifier.height(Space.s3))
            Text(if (state.lockedModels.isEmpty()) tr("管理员尚未配置模型") else tr("当前账号还没有可用的模型"), style = MaterialTheme.typography.bodyMedium, color = c.warning)
        }
    }
}

/** 顶栏中间的 Chat / Code 切换（带丝滑滑动高亮指示器的分段胶囊）。 */
@Composable
private fun ModeSwitch(mode: String, onMode: (String) -> Unit) {
    val c = LunarisTheme.colors
    val reduce = app.lunaris.ui.components.LocalReduceMotion.current
    val dur = if (reduce) 0 else 200
    val tabW = 70.dp
    val thumbOffset by animateDpAsState(
        targetValue = if (mode == "code") tabW else 0.dp,
        animationSpec = tween(dur, easing = app.lunaris.ui.theme.Motion.easeOut),
        label = "modeThumb",
    )
    Box(
        Modifier
            .clip(CircleShape)
            .background(c.subtle)
            .border(0.5.dp, c.line, CircleShape)
            .padding(3.dp),
    ) {
        Box(
            Modifier
                .graphicsLayer { translationX = thumbOffset.toPx() }
                .width(tabW)
                .height(34.dp)
                .clip(CircleShape)
                .background(c.surface),
        )
        Row {
            listOf("chat" to "Chat", "code" to "Code").forEach { (key, label) ->
                val on = key == mode
                val fg by animateColorAsState(if (on) c.text else c.text2, tween(if (reduce) 0 else 150, easing = app.lunaris.ui.theme.Motion.easeOut), label = "modeFg_$key")
                Box(
                    Modifier
                        .width(tabW)
                        .height(34.dp)
                        .pressable { onMode(key) }
                        .clip(CircleShape),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(label, style = MaterialTheme.typography.labelLarge.copy(fontSize = 14.sp), color = fg)
                }
            }
        }
    }
}

@Composable
private fun RoundIcon(icon: ImageVector, label: String, bg: Color, tint: Color, enabled: Boolean = true, onClick: () -> Unit) {
    Box(
        Modifier
            .size(40.dp)
            .pressable(enabled = enabled, onClick = onClick)
            .clip(CircleShape)
            .background(bg)
            .semantics { contentDescription = label },
        contentAlignment = Alignment.Center,
    ) {
        Icon(icon, null, Modifier.size(20.dp), tint = tint)
    }
}

/**
 * 输入框（参照 Claude 安卓版）：未聚焦时是单行 “＋ 提示语 麦克风 发送”；
 * 聚焦或有内容时展开成两行：上面输入，下面是 ＋、模型胶囊（带思考强度）、麦克风和发送键。
 */
@Composable
private fun Composer(
    state: ChatUiState,
    placeholder: String,
    input: String,
    onInput: (String) -> Unit,
    micAvailable: Boolean,
    recording: Boolean,
    onMic: () -> Unit,
    realtime: @Composable () -> Unit,
    onVoice: (() -> Unit)?,
    onCancelMic: () -> Unit = {},
    onPlus: () -> Unit,
    onModel: () -> Unit,
    onSend: (String) -> Unit,
    onImageOpts: (app.lunaris.net.ImageGenOpts) -> Unit = {},
    onStop: () -> Unit,
    onRemoveFile: (String) -> Unit,
    onClearSandbox: () -> Unit = {},
    onClearResearch: () -> Unit = {},
    onClearSearch: () -> Unit = {},
    onClearProject: () -> Unit = {},
    onClearAssistant: () -> Unit = {},
    onClearDevice: () -> Unit = {},
) {
    val c = LunarisTheme.colors
    var focused by remember { mutableStateOf(false) }
    val active = buildList<Pair<String, (() -> Unit)?>> {
        state.projects.firstOrNull { it.id == state.projectId }?.let { add(tr("项目：{0}", it.name) to onClearProject) }
        state.devices.firstOrNull { it.id == state.deviceId }?.let { add(tr("电脑：{0}", it.name) to onClearDevice) } ?: state.deviceId?.let { add(tr("电脑") to onClearDevice) }
        if (state.mode == "code" && state.empty && state.codeArchive != null) add((tr("压缩包：") + state.codeArchive.name) to null)
        if (state.mode == "code" && state.empty && state.codeRepo.isNotBlank()) add((tr("仓库：") + state.codeRepo.trim().removeSuffix(".git").substringAfterLast("://").substringAfter("/").ifBlank { state.codeRepo.trim() } + (state.codeBranch.trim().takeIf { it.isNotEmpty() }?.let { "@$it" } ?: "")) to null)
        state.assistants.firstOrNull { it.id == state.assistantId }?.let { add(tr("助手：{0}", it.name) to onClearAssistant) }
        if (state.research && state.researchAvailable) add(tr("研究") to onClearResearch)
        if (state.searchEffective == "on") add(tr("联网搜索") to onClearSearch)
        if (state.searchEffective == "off") add(tr("不联网") to onClearSearch)
        if (state.sandbox && state.sandboxAvailable && state.mode != "code") add(tr("沙箱") to onClearSandbox)
        val n = state.mcpIds.count { id -> state.connectors.any { it.id == id } }
        if (n > 0) add(tr("{0} 个连接器", n) to null)
    }
    val expanded = focused || input.isNotEmpty() || state.files.isNotEmpty() || active.isNotEmpty() || state.img.on || state.busy || recording || state.transcribing
    val canSend = (input.isNotBlank() || state.files.isNotEmpty()) && state.model.isNotEmpty() && !state.uploading && !recording && !state.transcribing

    @Composable
    fun MicButton() {
        if (!state.busy && !recording && !state.transcribing) realtime()
        if (state.busy) return
        if (onVoice != null && !recording && !state.transcribing && !state.img.on && state.model.isNotBlank()) {
            RoundIcon(Icons.Outlined.GraphicEq, tr("实时语音对话（Live）"), c.accent.copy(alpha = 0.12f), c.accent, onClick = onVoice)
        }
        if (!micAvailable) return
        if (state.transcribing) {
            Box(Modifier.size(40.dp).clip(CircleShape).background(c.subtle), contentAlignment = Alignment.Center) {
                CircularProgressIndicator(Modifier.size(18.dp), color = c.text2, strokeWidth = 1.8.dp)
            }
        } else {
            RoundIcon(
                if (recording) Icons.Outlined.Stop else Icons.Outlined.Mic,
                if (recording) tr("停止录音") else tr("语音听写"),
                if (recording) c.danger.copy(alpha = 0.14f) else Color.Transparent,
                if (recording) c.danger else c.text2,
                onClick = onMic,
            )
        }
    }

    @Composable
    fun SendButton() {
        val reduce = app.lunaris.ui.components.LocalReduceMotion.current
        val dur = if (reduce) 0 else 150
        val targetBg = if (state.busy || canSend) c.ink else c.subtle
        val targetTint = if (state.busy || canSend) c.onInk else c.text3
        val bg by animateColorAsState(targetBg, tween(dur, easing = app.lunaris.ui.theme.Motion.easeOut), label = "sendBg")
        val tint by animateColorAsState(targetTint, tween(dur, easing = app.lunaris.ui.theme.Motion.easeOut), label = "sendTint")
        Box(
            Modifier
                .size(40.dp)
                .pressable(enabled = state.busy || canSend) {
                    if (state.busy) onStop()
                    else {
                        val t = input.trim()
                        onInput("")
                        onSend(t)
                    }
                }
                .clip(CircleShape)
                .background(bg)
                .semantics { contentDescription = if (state.busy) tr("停止生成") else tr("发送") },
            contentAlignment = Alignment.Center,
        ) {
            AnimatedContent(
                targetState = state.busy,
                transitionSpec = {
                    if (reduce) fadeIn(tween(80)) togetherWith fadeOut(tween(60))
                    else (fadeIn(tween(140, easing = app.lunaris.ui.theme.Motion.easeOut)) + scaleIn(tween(140, easing = app.lunaris.ui.theme.Motion.easeOut), initialScale = 0.85f)) togetherWith
                        (fadeOut(tween(90)) + scaleOut(tween(90), targetScale = 0.85f))
                },
                label = "sendIcon",
            ) { isBusy ->
                Icon(if (isBusy) Icons.Outlined.Stop else Icons.Outlined.ArrowUpward, null, Modifier.size(20.dp), tint = tint)
            }
        }
    }

    val dashColor = c.text3
    val reduceMotion = app.lunaris.ui.components.LocalReduceMotion.current
    Column(
        Modifier
            .fillMaxWidth()
            .widthIn(max = 720.dp)
            .card(RoundedCornerShape(26.dp), elevation = 2.dp)
            .then(
                if (state.temporary) Modifier.drawBehind {
                    drawRoundRect(
                        dashColor, cornerRadius = androidx.compose.ui.geometry.CornerRadius(26.dp.toPx()),
                        style = androidx.compose.ui.graphics.drawscope.Stroke(1.2.dp.toPx(), pathEffect = androidx.compose.ui.graphics.PathEffect.dashPathEffect(floatArrayOf(12f, 8f))),
                    )
                } else Modifier,
            )
            .padding(horizontal = 8.dp, vertical = 7.dp)
            .then(
                if (reduceMotion) Modifier
                else Modifier.animateContentSize(tween(app.lunaris.ui.theme.Motion.durNormal, easing = app.lunaris.ui.theme.Motion.easeOut)),
            ),
    ) {
        if (recording) {
            RecordingBar(onCancel = onCancelMic, onDone = onMic)
            return@Column
        }
        AnimatedVisibility(
            visible = state.files.isNotEmpty(),
            enter = if (reduceMotion) fadeIn(tween(80)) else expandVertically(tween(170, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeIn(tween(150)),
            exit = if (reduceMotion) fadeOut(tween(60)) else shrinkVertically(tween(140, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeOut(tween(100)),
        ) {
            FileChips(state.files, Modifier.padding(start = 8.dp, top = 6.dp, end = 8.dp, bottom = 4.dp), onRemove = { onRemoveFile(it.id) })
        }
        AnimatedVisibility(
            visible = active.isNotEmpty(),
            enter = if (reduceMotion) fadeIn(tween(80)) else expandVertically(tween(160, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeIn(tween(140)),
            exit = if (reduceMotion) fadeOut(tween(60)) else shrinkVertically(tween(130, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeOut(tween(90)),
        ) {
            Row(
                Modifier
                    .fillMaxWidth()
                    .horizontalScroll(androidx.compose.foundation.rememberScrollState())
                    .padding(start = 10.dp, end = 10.dp, top = 6.dp, bottom = 2.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                active.forEach { (label, onDismiss) ->
                    Row(
                        Modifier
                            .clip(CircleShape)
                            .background(c.accent.copy(alpha = 0.11f))
                            .border(0.75.dp, c.accent.copy(alpha = 0.24f), CircleShape)
                            .then(if (onDismiss != null) Modifier.pressable(onClick = onDismiss) else Modifier)
                            .padding(start = 10.dp, end = if (onDismiss != null) 7.dp else 10.dp, top = 4.dp, bottom = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Text(label, style = MaterialTheme.typography.labelSmall, color = c.accent, maxLines = 1)
                        if (onDismiss != null) {
                            Icon(Icons.Outlined.Close, tr("移除 {0}", label), Modifier.size(13.dp), tint = c.accent.copy(alpha = 0.85f))
                        }
                    }
                }
            }
        }
        AnimatedVisibility(
            visible = state.img.on,
            enter = if (reduceMotion) fadeIn(tween(80)) else expandVertically(tween(180, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeIn(tween(160)),
            exit = if (reduceMotion) fadeOut(tween(60)) else shrinkVertically(tween(140, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeOut(tween(100)),
        ) {
            ImageOptionsRow(state, onImageOpts)
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            if (!expanded) RoundIcon(Icons.Outlined.Add, tr("添加附件与工具"), Color.Transparent, c.text2, onClick = onPlus)
            val screenH = androidx.compose.ui.platform.LocalConfiguration.current.screenHeightDp.dp
            var big by remember { mutableStateOf(false) }
            LaunchedEffect(input.isEmpty()) { if (input.isEmpty()) big = false }   // 发送 / 清空后恢复
            val dpTween = tween<androidx.compose.ui.unit.Dp>(if (reduceMotion) 0 else app.lunaris.ui.theme.Motion.durNormal, easing = app.lunaris.ui.theme.Motion.easeOut)
            val capH by androidx.compose.animation.core.animateDpAsState(if (big) screenH * 0.6f else screenH * 0.4f, dpTween, label = "composerCap")
            val minH by androidx.compose.animation.core.animateDpAsState(if (big) screenH * 0.6f else 40.dp, dpTween, label = "composerMin")
            val inputScroll = androidx.compose.foundation.rememberScrollState()
            val showToggle = input.count { it == '\n' } >= 2 || input.length > 120 || big
            Box(Modifier.weight(1f).heightIn(min = minH, max = capH).padding(horizontal = 10.dp, vertical = 8.dp), contentAlignment = Alignment.CenterStart) {
                BasicTextField(
                    value = input,
                    onValueChange = onInput,
                    textStyle = MaterialTheme.typography.bodyLarge.copy(color = c.text),
                    cursorBrush = SolidColor(c.accent),
                    modifier = Modifier.fillMaxWidth().then(if (showToggle) Modifier.padding(end = 34.dp) else Modifier).verticalScroll(inputScroll).onFocusChanged { focused = it.isFocused }.semantics { contentDescription = tr("消息") },
                    decorationBox = { inner ->
                        Box {
                            if (input.isEmpty()) {
                                Text(
                                    if (recording) tr("正在录音…再点一次麦克风结束") else if (state.transcribing) tr("正在识别…") else placeholder,
                                    style = MaterialTheme.typography.bodyLarge, color = if (recording) c.danger else c.text3, maxLines = 1,
                                )
                            }
                            inner()
                        }
                    },
                )
                if (showToggle) {
                    Box(
                        Modifier.align(Alignment.TopEnd).size(34.dp).pressable { big = !big }.clip(CircleShape).semantics { contentDescription = if (big) tr("收起输入框") else tr("放大输入框") },
                        contentAlignment = Alignment.Center,
                    ) { Icon(if (big) Icons.Outlined.ExpandMore else Icons.Outlined.ExpandLess, null, Modifier.size(16.dp), tint = c.text3) }
                }
            }
            if (!expanded) {
                MicButton()
                SendButton()
            }
        }
        AnimatedVisibility(
            visible = expanded,
            enter = if (reduceMotion) fadeIn(tween(80)) else expandVertically(tween(180, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeIn(tween(150)),
            exit = if (reduceMotion) fadeOut(tween(60)) else shrinkVertically(tween(140, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeOut(tween(100)),
        ) {
            Row(Modifier.padding(top = 4.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                RoundIcon(Icons.Outlined.Add, tr("添加附件与工具"), Color.Transparent, c.text2, onClick = onPlus)
                val model = state.currentModel
                val modelLabel = model?.displayName ?: tr("选择模型")
                val effortTag = if (model != null && model.efforts.isNotEmpty()) model.effectiveEffort(state.effort).let { e -> model.effortName(e).let { n -> if (n == e) effortLabel(n) else n } } else ""
                Box(Modifier.weight(1f)) {
                    Row(
                        Modifier
                            .height(36.dp)
                            .pressable(onClick = onModel)
                            .clip(CircleShape)
                            .background(c.subtle)
                            .border(0.5.dp, c.line, CircleShape)
                            .padding(horizontal = 12.dp)
                            .semantics { contentDescription = tr("选择模型") },
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                    ) {
                        Text(modelLabel, style = MaterialTheme.typography.labelMedium, color = c.text, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
                        if (effortTag.isNotEmpty()) Text(effortTag, style = MaterialTheme.typography.labelSmall, color = c.text3, maxLines = 1)
                        Icon(Icons.Outlined.ExpandMore, null, Modifier.size(15.dp), tint = c.text3)
                    }
                }
                MicButton()
                SendButton()
            }
        }
    }
}

private class NavItem(val dest: Dest, val label: String, val icon: ImageVector)

/** 团队空间里多出来的入口。 */
private val teamNavItems = listOf(
    NavItem(Dest.TeamHome, tr("团队主页"), Icons.Outlined.Business),
    NavItem(Dest.TeamChats, tr("共享对话"), Icons.Outlined.Forum),
    NavItem(Dest.TeamKnowledge, tr("知识库"), Icons.Outlined.MenuBook),
)

private val navItems = listOf(
    NavItem(Dest.CodeHub, "Code", Icons.Outlined.Terminal),
    NavItem(Dest.Projects, tr("项目"), Icons.Outlined.Folder),
    NavItem(Dest.Artifacts, "Artifacts", Icons.Outlined.Interests),
    NavItem(Dest.PersonaMarket, tr("个性化市场"), Icons.Outlined.Palette),
    NavItem(Dest.Assistants, tr("助手"), Icons.Outlined.SmartToy),
    NavItem(Dest.Tasks, tr("定时任务"), Icons.Outlined.Schedule),
)

/** 侧栏（参照 Claude 安卓版）：品牌名 + 搜索；功能入口（含独立的 Code / 远程控制专页）；已置顶 / 最近使用（仅日常对话）；底部头像与“新建会话”。 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun Sidebar(
    brand: String,
    email: String,
    avatarUrl: String?,
    activeOrg: app.lunaris.net.OrgInfo?,
    chats: List<ChatItem>,
    onlineDevices: Int = 0,
    current: String?,
    onNew: () -> Unit,
    onOpen: (String) -> Unit,
    onPin: (ChatItem) -> Unit,
    onRename: (ChatItem, String) -> Unit,
    onDelete: (ChatItem) -> Unit,
    onNavigate: (Dest) -> Unit,
    onAvatarLong: () -> Unit = {},
    onSpaces: () -> Unit = {},
) {
    val c = LunarisTheme.colors
    var query by rememberSaveable { mutableStateOf("") }
    var searching by rememberSaveable { mutableStateOf(false) }
    var menuFor by remember { mutableStateOf<ChatItem?>(null) }
    var renaming by remember { mutableStateOf<ChatItem?>(null) }
    var deleting by remember { mutableStateOf<ChatItem?>(null) }
    val shown = if (query.isBlank()) chats else chats.filter { it.title.contains(query.trim(), ignoreCase = true) }
    val navigation = if (activeOrg?.type == "team") teamNavItems + navItems else navItems
    val (primary, secondary) = navigation.partition {
        it.dest == Dest.CodeHub || it.dest == Dest.TeamHome || it.dest == Dest.Projects || it.dest == Dest.Artifacts || it.dest == Dest.Assistants
    }
    var more by remember(activeOrg?.type, searching) { mutableStateOf(false) }
    val pinned = shown.filter { it.pinned }
    val recent = shown.filterNot { it.pinned }

    @Composable
    fun ChatRow(item: ChatItem) {
        val reduce = app.lunaris.ui.components.LocalReduceMotion.current
        val rowBg by androidx.compose.animation.animateColorAsState(
            if (item.id == current) c.selected else Color.Transparent,
            tween(if (reduce) 0 else app.lunaris.ui.theme.Motion.durFast, easing = app.lunaris.ui.theme.Motion.easeOut),
            label = "rowBg",
        )
        Box {
            Row(
                Modifier
                    .fillMaxWidth()
                    .pressable(onLongClick = { menuFor = item }, onLongClickLabel = tr("对话操作"), onClick = { onOpen(item.id) })
                    .clip(RoundedCornerShape(12.dp))
                    .background(rowBg)
                    .heightIn(min = 46.dp)
                    .padding(horizontal = 13.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(11.dp),
            ) {
                Box(Modifier.width(22.dp), contentAlignment = Alignment.Center) { Icon(Icons.Outlined.ChatBubbleOutline, null, Modifier.size(17.dp), tint = c.text3) }
                Text(item.title.ifBlank { tr("新对话") }, Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodyLarge, color = c.text)
            }
            DropdownMenu(menuFor?.id == item.id, { menuFor = null }, containerColor = c.surface) {
                DropdownMenuItem({ Text(if (item.pinned) tr("取消置顶") else tr("置顶")) }, { menuFor = null; onPin(item) })
                DropdownMenuItem({ Text(tr("重命名")) }, { menuFor = null; renaming = item })
                DropdownMenuItem({ Text(tr("删除"), color = c.danger) }, { menuFor = null; deleting = item })
            }
        }
    }

    Column(
        Modifier
            .fillMaxHeight()
            .widthIn(max = 340.dp)
            .background(c.sidebar)
            .drawBehind {
                drawLine(c.line, androidx.compose.ui.geometry.Offset(size.width, 0f), androidx.compose.ui.geometry.Offset(size.width, size.height), strokeWidth = 0.5.dp.toPx())
            }
            .statusBarsPadding()
            .navigationBarsPadding(),
    ) {
        Row(Modifier.fillMaxWidth().padding(start = 20.dp, end = 14.dp, top = 16.dp, bottom = 8.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(brand, Modifier.weight(1f), style = MaterialTheme.typography.displaySmall.copy(fontFamily = displayFont(brand), fontSize = 26.sp, lineHeight = 33.sp, fontWeight = androidx.compose.ui.text.font.FontWeight(450)), color = c.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Box(
                Modifier.size(44.dp).clip(CircleShape).clickable { searching = !searching; if (!searching) query = "" }.semantics { contentDescription = tr("搜索对话") },
                contentAlignment = Alignment.Center,
            ) { Icon(Icons.Outlined.Search, null, Modifier.size(22.dp), tint = c.text2) }
        }
        if (!searching && activeOrg != null) {
            val wsTitle = if (activeOrg.type == "personal") tr("个人空间") else activeOrg.name
            val wsBadge = app.lunaris.ui.screens.planBadge(activeOrg.plan, app.lunaris.ui.LocalBillingOn.current)
            Row(
                Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 4.dp)
                    .pressable(onClick = onSpaces)
                    .clip(RoundedCornerShape(14.dp))
                    .background(c.surface)
                    .border(0.5.dp, c.line, RoundedCornerShape(14.dp))
                    .heightIn(min = 44.dp)
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                app.lunaris.ui.screens.SpaceIcon(wsTitle, activeOrg.icon, 28.dp, personal = activeOrg.type != "team")
                Text(wsTitle, Modifier.weight(1f), style = MaterialTheme.typography.titleSmall, color = c.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (wsBadge.isNotBlank()) {
                    Text(wsBadge, style = MaterialTheme.typography.labelSmall, color = c.text3, maxLines = 1)
                }
                Icon(Icons.Outlined.ExpandMore, tr("切换空间"), Modifier.size(16.dp), tint = c.text3)
            }
        }
        val sideReduce = app.lunaris.ui.components.LocalReduceMotion.current
        AnimatedVisibility(
            visible = searching,
            enter = if (sideReduce) fadeIn(tween(80)) else expandVertically(tween(180, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeIn(tween(150)),
            exit = if (sideReduce) fadeOut(tween(60)) else shrinkVertically(tween(140, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeOut(tween(100)),
        ) {
            val req = remember { androidx.compose.ui.focus.FocusRequester() }
            LaunchedEffect(Unit) { req.requestFocus() }
            Field(query, { query = it }, tr("搜索对话"), Modifier.focusRequester(req).padding(horizontal = Space.s4, vertical = Space.s2))
        }
        LazyColumn(Modifier.weight(1f).padding(horizontal = 12.dp)) {
            if (!searching) {
                items(primary, key = { it.label }) { n ->
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .pressable { onNavigate(n.dest) }
                            .clip(RoundedCornerShape(12.dp))
                            .heightIn(min = 46.dp)
                            .padding(horizontal = 13.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(11.dp),
                    ) {
                        Box(Modifier.width(22.dp), contentAlignment = Alignment.Center) { Icon(n.icon, null, Modifier.size(19.dp), tint = c.text2) }
                        Text(n.label, Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge, color = c.text)
                        if (n.dest == Dest.CodeHub && onlineDevices > 0) {
                            Row(
                                Modifier
                                    .clip(CircleShape)
                                    .background(Color(0xFF2E8B57).copy(alpha = 0.14f))
                                    .padding(horizontal = 7.dp, vertical = 2.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(4.dp),
                            ) {
                                Box(Modifier.size(6.dp).clip(CircleShape).background(Color(0xFF2E8B57)))
                                Text("$onlineDevices", style = MaterialTheme.typography.labelSmall, color = Color(0xFF2E8B57))
                            }
                        }
                    }
                }
                item(key = "nav-more") {
                    Box {
                        Row(
                            Modifier.fillMaxWidth().pressable { more = true }.clip(RoundedCornerShape(12.dp)).heightIn(min = 46.dp).padding(horizontal = 13.dp),
                            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(11.dp),
                        ) {
                            Box(Modifier.width(22.dp), contentAlignment = Alignment.Center) { Icon(Icons.Outlined.MoreHoriz, null, Modifier.size(20.dp), tint = c.text2) }
                            Text(tr("更多"), style = MaterialTheme.typography.bodyLarge, color = c.text)
                        }
                        DropdownMenu(expanded = more, onDismissRequest = { more = false }, containerColor = c.surface, shape = RoundedCornerShape(16.dp)) {
                            secondary.forEach { entry ->
                                DropdownMenuItem(
                                    text = { Text(entry.label, color = c.text, style = MaterialTheme.typography.bodyMedium) },
                                    leadingIcon = { Icon(entry.icon, null, Modifier.size(19.dp), tint = c.text2) },
                                    onClick = { more = false; onNavigate(entry.dest) },
                                )
                            }
                        }
                    }
                }
                item { HorizontalDivider(Modifier.padding(horizontal = 8.dp, vertical = 12.dp), thickness = 0.5.dp, color = c.line) }
            }
            if (pinned.isNotEmpty()) {
                item(key = "h-pinned") { Text(tr("已置顶"), Modifier.padding(start = 13.dp, top = 6.dp, bottom = 5.dp), color = c.text3, style = MaterialTheme.typography.labelSmall) }
                items(pinned, key = { "p-" + it.id }) { ChatRow(it) }
            }
            if (recent.isNotEmpty()) {
                item(key = "h-recent") { Text(tr("最近使用"), Modifier.padding(start = 13.dp, top = 12.dp, bottom = 5.dp), color = c.text3, style = MaterialTheme.typography.labelSmall) }
                items(recent, key = { "r-" + it.id }) { ChatRow(it) }
            }
            item { Spacer(Modifier.height(14.dp)) }
        }
        Row(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 14.dp), verticalAlignment = Alignment.CenterVertically) {
            val avSrc = remember { androidx.compose.foundation.interaction.MutableInteractionSource() }
            val avPressed by avSrc.collectIsPressedAsState()
            val avReduce = app.lunaris.ui.components.LocalReduceMotion.current
            val avScale by androidx.compose.animation.core.animateFloatAsState(
                if (avPressed && !avReduce) 0.93f else 1f,
                tween(if (avReduce) 0 else if (avPressed) 70 else 150, easing = app.lunaris.ui.theme.Motion.easeOut),
                label = "avatarScale",
            )
            Box(
                Modifier
                    .size(42.dp)
                    .graphicsLayer { scaleX = avScale; scaleY = avScale }
                    .clip(CircleShape)
                    .combinedClickable(
                        interactionSource = avSrc,
                        indication = null,
                        onClick = { onNavigate(Dest.Settings) },
                        onLongClick = onAvatarLong,
                        onLongClickLabel = tr("切换账号"),
                    )
                    .background(c.accent)
                    .semantics { contentDescription = tr("设置") },
                contentAlignment = Alignment.Center,
            ) {
                app.lunaris.ui.Avatar(avatarUrl, email.firstOrNull()?.uppercase() ?: "?", 42.dp)
            }
            Spacer(Modifier.weight(1f))
            Row(
                Modifier
                    .height(42.dp)
                    .pressable(onClick = onNew)
                    .clip(CircleShape)
                    .background(c.ink)
                    .padding(horizontal = 20.dp)
                    .semantics { contentDescription = tr("新建会话") },
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(7.dp),
            ) {
                Icon(Icons.Outlined.Add, null, Modifier.size(18.dp), tint = c.onInk)
                Text(tr("新建会话"), style = MaterialTheme.typography.labelLarge.copy(fontSize = 14.5.sp), color = c.onInk, maxLines = 1, softWrap = false)
            }
        }
    }

    renaming?.let { item ->
        EditDialog(item.title, title = tr("重命名"), confirm = tr("保存"), onDismiss = { renaming = null }) { t -> renaming = null; onRename(item, t) }
    }
    deleting?.let { item ->
        AlertDialog(
            onDismissRequest = { deleting = null },
            title = { Text(tr("删除这个对话？")) },
            text = { Text(tr("删除后无法恢复。")) },
            confirmButton = { TextButton({ deleting = null; onDelete(item) }) { Text(tr("删除"), color = c.danger) } },
            dismissButton = { TextButton({ deleting = null }) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
            shape = RoundedCornerShape(28.dp),
        )
    }
}

@Composable
private fun EditDialog(initial: String, title: String = tr("编辑消息"), confirm: String = tr("发送"), onDismiss: () -> Unit, onConfirm: (String) -> Unit) {
    var text by rememberSaveable { mutableStateOf(initial) }
    val c = LunarisTheme.colors
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(title) },
        text = { Field(text, { text = it }, "", Modifier.fillMaxWidth(), singleLine = false) },
        confirmButton = { TextButton({ onConfirm(text) }, enabled = text.isNotBlank()) { Text(confirm, color = c.accent) } },
        dismissButton = { TextButton(onDismiss) { Text(tr("取消"), color = c.text) } },
        containerColor = c.surface,
        shape = RoundedCornerShape(28.dp),
    )
}

/** 语音听写时输入栏换成：取消 ✕、跳动的波形、完成 ■（结束并识别）——参照 Claude App 录屏。 */
@Composable
private fun RecordingBar(onCancel: () -> Unit, onDone: () -> Unit) {
    val c = LunarisTheme.colors
    val reduce = app.lunaris.ui.components.LocalReduceMotion.current
    val phase = if (reduce) 0f else {
        val t = androidx.compose.animation.core.rememberInfiniteTransition(label = "wave")
        val anim by t.animateFloat(0f, 6.2832f, androidx.compose.animation.core.infiniteRepeatable(tween(1100, easing = androidx.compose.animation.core.LinearEasing)), label = "phase")
        anim
    }
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        RoundIcon(Icons.Outlined.Close, tr("取消录音"), c.subtle, c.text, onClick = onCancel)
        androidx.compose.foundation.Canvas(Modifier.weight(1f).height(44.dp)) {
            val n = 36
            val gap = size.width / n
            for (i in 0 until n) {
                val a = if (reduce) 0.4f else 0.25f + 0.75f * kotlin.math.abs(kotlin.math.sin(phase + i * 0.45f) * kotlin.math.sin(i * 0.21f + 1f))
                val h = size.height * 0.7f * a
                drawLine(c.text2, androidx.compose.ui.geometry.Offset(gap * (i + 0.5f), (size.height - h) / 2), androidx.compose.ui.geometry.Offset(gap * (i + 0.5f), (size.height + h) / 2), strokeWidth = 2.5.dp.toPx(), cap = androidx.compose.ui.graphics.StrokeCap.Round)
            }
        }
        RoundIcon(Icons.Outlined.Stop, tr("完成录音"), c.ink, c.onInk, onClick = onDone)
    }
}

/** 生成图片模式的折叠参数栏（仿 ChatGPT）：默认只显示「生图 ×」和「参数」收起胶囊，展开后再微调模型/比例/尺寸/质量/张数；参考图走主栏 + 附件。 */
@Composable
private fun ImageOptionsRow(state: ChatUiState, onChange: (app.lunaris.net.ImageGenOpts) -> Unit) {
    val c = LunarisTheme.colors
    val o = state.img
    val m = state.imageModels.firstOrNull { it.id == o.model }
    val spec = m?.media
    var expanded by remember { mutableStateOf(false) }
    var menu by remember { mutableStateOf(false) }
    val custom = listOfNotNull(o.ratio, o.size, o.quality, if (o.n > 1) tr("{0}张", o.n) else null)
    Column(Modifier.fillMaxWidth().padding(start = 8.dp, end = 8.dp, top = 6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
            app.lunaris.ui.components.Pill(tr("生图"), { onChange(o.copy(on = false)) }, selected = true, trailing = Icons.Outlined.Close)
            app.lunaris.ui.components.Pill(
                if (custom.isNotEmpty()) tr("参数 · ") + custom.joinToString("·") else tr("参数"),
                { expanded = !expanded },
                selected = expanded || custom.isNotEmpty(),
                trailing = if (expanded) Icons.Outlined.ExpandLess else Icons.Outlined.ExpandMore,
            )
        }
        val imgReduce = app.lunaris.ui.components.LocalReduceMotion.current
        AnimatedVisibility(
            visible = expanded,
            enter = if (imgReduce) fadeIn(tween(80)) else expandVertically(tween(170, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeIn(tween(140)),
            exit = if (imgReduce) fadeOut(tween(60)) else shrinkVertically(tween(130, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeOut(tween(90)),
        ) {
            Row(
                Modifier.fillMaxWidth().horizontalScroll(androidx.compose.foundation.rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically,
            ) {
                Box {
                    app.lunaris.ui.components.Pill(m?.label ?: tr("选择图片模型"), { menu = true }, trailing = Icons.Outlined.ExpandMore)
                    DropdownMenu(menu, { menu = false }, containerColor = c.surface) {
                        state.imageModels.forEach { im ->
                            DropdownMenuItem(
                                { Column { Text(im.label, color = if (im.locked) c.text3 else c.text); if (im.locked) Text(im.lockHint, color = c.text3, style = MaterialTheme.typography.labelSmall) } },
                                { menu = false; onChange(o.copy(model = im.id, ratio = null, size = null, quality = null, n = 1)) },
                                enabled = !im.locked,
                            )
                        }
                    }
                }
                spec?.aspectRatios?.forEach { r -> app.lunaris.ui.components.Pill(r, { onChange(o.copy(ratio = if (o.ratio == r) null else r, size = null)) }, selected = o.ratio == r) }
                if (spec != null && spec.aspectRatios.isEmpty()) spec.sizes.filter { it != "auto" }.forEach { sz -> app.lunaris.ui.components.Pill(sz, { onChange(o.copy(size = if (o.size == sz) null else sz)) }, selected = o.size == sz) }
                spec?.qualities?.takeIf { it.size > 1 }?.let { qs ->
                    app.lunaris.ui.components.Pill(tr("质量：") + (o.quality ?: tr("自动")), {
                        val idx = if (o.quality == null) 0 else (qs.indexOf(o.quality) + 1)
                        onChange(o.copy(quality = qs.getOrNull(idx)))
                    }, selected = o.quality != null)
                }
                if ((spec?.maxImages ?: 1) > 1) app.lunaris.ui.components.Pill(if (o.n > 1) tr("{0} 张", o.n) else tr("张数：自动"), { onChange(o.copy(n = if (o.n >= spec!!.maxImages) 1 else o.n + 1)) }, selected = o.n > 1)
            }
        }
    }
}
