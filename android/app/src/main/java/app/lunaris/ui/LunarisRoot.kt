package app.lunaris.ui

import android.animation.ValueAnimator
import android.app.Activity
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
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
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalView
import androidx.core.view.WindowCompat
import app.lunaris.data.SettingsStore
import app.lunaris.net.ApiClient
import app.lunaris.net.teamPlanUrl
import app.lunaris.ui.chat.ChatScreen
import app.lunaris.ui.chat.ChatViewModel
import app.lunaris.ui.components.Backdrop
import app.lunaris.ui.components.LocalHaptics
import app.lunaris.ui.components.LocalReduceMotion
import app.lunaris.ui.theme.Motion
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Density
import app.lunaris.ui.screens.AccountSettingsScreen
import app.lunaris.ui.screens.BillingSettingsScreen
import app.lunaris.ui.screens.FeaturesSettingsScreen
import app.lunaris.ui.screens.DownloadsScreen
import app.lunaris.ui.screens.GalleryScreen
import app.lunaris.ui.screens.MarketScreen
import app.lunaris.ui.screens.PersonalizationScreen
import app.lunaris.ui.screens.PersonalizationMarketScreen
import app.lunaris.ui.screens.DevicesScreen
import app.lunaris.ui.screens.ChangePasswordScreen
import app.lunaris.ui.screens.SecurityScreen
import app.lunaris.ui.screens.StoreScreen
import app.lunaris.ui.screens.InviteScreen
import app.lunaris.ui.screens.GeneralSettingsScreen
import app.lunaris.ui.screens.PrivacySettingsScreen
import app.lunaris.ui.screens.AccountViewModel
import app.lunaris.ui.screens.ArtifactsScreen
import app.lunaris.ui.screens.Prefs
import app.lunaris.ui.screens.AssistantsScreen
import app.lunaris.ui.screens.AuthScreen
import app.lunaris.ui.screens.CodeHubScreen
import app.lunaris.ui.screens.ConnectorsScreen
import app.lunaris.ui.screens.LibraryViewModel
import app.lunaris.ui.screens.MemoriesScreen
import app.lunaris.ui.screens.ProjectsScreen
import app.lunaris.ui.screens.PluginsScreen
import app.lunaris.ui.screens.ReflectScreen
import app.lunaris.ui.screens.NewProjectScreen
import app.lunaris.ui.screens.ImportScreen
import app.lunaris.ui.screens.OrgDetailScreen
import app.lunaris.ui.screens.OrganizationsScreen
import app.lunaris.ui.screens.PERM_BILLING
import app.lunaris.ui.screens.TeamChatsScreen
import app.lunaris.ui.screens.TeamHomeScreen
import app.lunaris.ui.screens.TeamKnowledgeScreen
import app.lunaris.ui.screens.TeamLockedDialog
import app.lunaris.ui.screens.openWeb
import app.lunaris.ui.screens.ProjectDetailScreen
import app.lunaris.ui.screens.ProjectViewModel
import app.lunaris.ui.screens.ServerScreen
import app.lunaris.ui.screens.SettingsScreen
import app.lunaris.ui.screens.SkillsScreen
import app.lunaris.ui.screens.TasksScreen
import app.lunaris.ui.screens.TasksViewModel
import app.lunaris.ui.screens.UsageScreen
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.parseAccent
import kotlinx.coroutines.launch
import org.koin.androidx.compose.koinViewModel
import org.koin.compose.koinInject

@Composable
fun LunarisRoot() {
    val app: AppViewModel = koinViewModel()
    val settings: SettingsStore = koinInject()
    val scope = rememberCoroutineScope()
    val phase by app.phase.collectAsState()
    val busy by app.busy.collectAsState()
    val error by app.error.collectAsState()
    val totpRequired by app.totpRequired.collectAsState()
    val snapshot by settings.flow.collectAsState(initial = null)
    val accent = (phase as? Phase.SignedIn)?.boot?.brand?.accent ?: (phase as? Phase.SignedOut)?.boot?.brand?.accent
    val mode = snapshot?.themeMode ?: "system"
    val dark = when (mode) {
        "dark" -> true
        "light" -> false
        else -> isSystemInDarkTheme()
    }

    val plan by app.plan.collectAsState()
    val prefs = Prefs(
        themeMode = mode, fontStyle = snapshot?.fontStyle ?: "default", haptics = snapshot?.haptics ?: true,
        textSize = snapshot?.textSize ?: "default", reduceMotion = snapshot?.reduceMotion ?: false, voiceLang = snapshot?.voiceLang ?: "auto",
        onTextSize = { v -> scope.launch { settings.setTextSize(v) } },
        onReduceMotion = { v -> scope.launch { settings.setReduceMotion(v) } },
        onVoiceLang = { v -> scope.launch { settings.setVoiceLang(v) } },
        onThemeMode = { v -> scope.launch { settings.setThemeMode(v) } },
        onFontStyle = { v -> scope.launch { settings.setFontStyle(v) } },
        onHaptics = { v -> scope.launch { settings.setHaptics(v) } },
    )

    val ctx = androidx.compose.ui.platform.LocalContext.current
    val inviteCode by app.inviteCode.collectAsState()
    val updates: app.lunaris.data.UpdateManager = koinInject()
    val ready = phase !is Phase.Loading && phase !is Phase.NeedServer
    androidx.compose.runtime.LaunchedEffect(ready) { if (ready) updates.check() }

    val view = LocalView.current
    DisposableEffect(dark, view) {
        val window = (view.context as? Activity)?.window
        if (window != null) {
            val ctrl = WindowCompat.getInsetsController(window, view)
            ctrl.isAppearanceLightStatusBars = !dark
            ctrl.isAppearanceLightNavigationBars = !dark
        }
        onDispose {}
    }

    val effectiveReduce = prefs.reduceMotion || !ValueAnimator.areAnimatorsEnabled()

    LunarisTheme(accent = parseAccent(accent), dark = dark, serifBody = prefs.fontStyle == "serif") {
      val base = LocalDensity.current
      val scale = when (prefs.textSize) { "small" -> 0.9f; "large" -> 1.12f; "xlarge" -> 1.25f; else -> 1f }
      CompositionLocalProvider(
          LocalHaptics provides prefs.haptics,
          LocalReduceMotion provides effectiveReduce,
          LocalPlan provides plan,
          LocalBillingOn provides ((app.phase.value as? Phase.SignedIn)?.boot?.billing?.enabled ?: true),
          LocalCurrencySymbol provides ((app.phase.value as? Phase.SignedIn)?.boot?.billing?.symbol ?: "¥"),
          LocalDensity provides Density(base.density, base.fontScale * scale),
      ) {
        UpdateHost()
        AnimatedContent(
            targetState = phase,
            contentKey = { it::class },
            transitionSpec = {
                if (effectiveReduce) EnterTransition.None togetherWith ExitTransition.None
                else fadeIn(tween(180)) togetherWith fadeOut(tween(140))
            },
            label = "phase",
        ) { p ->
            when (p) {
                Phase.Loading -> Backdrop(Modifier.fillMaxSize()) {
                    CircularProgressIndicator(Modifier.align(Alignment.Center), color = LunarisTheme.colors.accent)
                }
                is Phase.NeedServer -> ServerScreen(p.error, busy, app::connect, p.url)
                is Phase.SignedOut -> AuthScreen(
                    boot = p.boot, notice = p.notice, error = error, busy = busy,
                    onLogin = app::login, onRegister = app::register, onCodeLogin = app::loginWithCode, onSendCode = app::sendCode, onReset = app::resetPassword,
                    onGoogle = { provider -> runCatching { ctx.startActivity(android.content.Intent(android.content.Intent.ACTION_VIEW, android.net.Uri.parse(app.googleStartUrl(provider)))) } },
                    widgetUrl = app.turnstileWidgetUrl, onChangeServer = app::changeServer, onClearError = app::clearError, inviteCode = inviteCode,
                    onCancelAdd = if (p.adding) app::cancelAddAccount else null,
                    totpRequired = totpRequired, onSubmitTotp = app::submitTotp, onCancelTotp = app::cancelTotp,
                )
                is Phase.SignedIn ->
                    if (p.me.mustChangePassword) ChangePasswordScreen(forced = true, onSubmit = app::changePassword, onDone = {}, onBack = {}, onLogout = app::logout)
                    else SignedIn(p, app, prefs)
            }
        }
      }
    }
}

/** 切换账号、组织或服务器后，所有对话与资料状态（包括界面里保存的输入、所在页面）都重新创建。 */
@Composable
private fun SignedIn(session: Phase.SignedIn, app: AppViewModel, prefs: Prefs) {
    val key = "${koinInject<ApiClient>().baseUrl}|${session.me.id}|${session.me.orgId}"
    androidx.compose.runtime.key(key) {
        CompositionLocalProvider(androidx.lifecycle.viewmodel.compose.LocalViewModelStoreOwner provides remember { app.sessionOwner(key) }) {
            SignedInContent(session, app, prefs)
        }
    }
}

@Composable
private fun SignedInContent(session: Phase.SignedIn, app: AppViewModel, prefs: Prefs) {
    val chat: ChatViewModel = koinViewModel()
    val account: AccountViewModel = koinViewModel()
    val accountsState by app.accounts.collectAsState()
    // 个性化 / 角色市场既能从侧栏进，也能从设置进：记下来路，返回时回到原处
    var personaFrom by remember { mutableStateOf(Dest.Settings) }
    var storeFrom by remember { mutableStateOf(Dest.Settings) }
    var marketViaPersonalization by remember { mutableStateOf(false) }
    // 团队页面同样有两个入口：侧栏与团队主页 / 空间管理
    var teamFrom by remember { mutableStateOf(Dest.Chat) }
    var orgBack by remember { mutableStateOf(Dest.Organizations) }
    var devicesFrom by remember { mutableStateOf(Dest.SettingsAccount) }
    var fromCodeHub by rememberSaveable { mutableStateOf(false) }
    val activeTeam = session.orgs.firstOrNull { it.active && it.type == "team" }
    androidx.compose.runtime.SideEffect { account.onPlanChanged = { app.refreshPlan(); chat.refreshModels() } }
    val library: LibraryViewModel = koinViewModel()
    val tasks: TasksViewModel = koinViewModel()
    val client: ApiClient = koinInject()
    val projectVm: ProjectViewModel = koinViewModel()
    val chatState by chat.state.collectAsState()
    var projectId by rememberSaveable { mutableStateOf<String?>(null) }
    var fromProject by rememberSaveable { mutableStateOf<String?>(null) }
    var fromChat by rememberSaveable { mutableStateOf<String?>(null) }
    var dest by rememberSaveable { mutableStateOf(Dest.Chat) }
    var navStack by remember { mutableStateOf(if (dest == Dest.Chat) listOf(Dest.Chat) else listOf(Dest.Chat, dest)) }
    var navForward by remember { mutableStateOf(true) }
    val reduceMotion = LocalReduceMotion.current

    fun go(target: Dest) {
        if (target == dest) return
        if (target == Dest.Chat) {
            navForward = false
            navStack = listOf(Dest.Chat)
        } else {
            val idx = navStack.indexOf(target)
            if (idx >= 0) {
                navForward = false
                navStack = navStack.subList(0, idx + 1)
            } else {
                navForward = true
                navStack = navStack + target
            }
        }
        dest = target
    }

    LaunchedEffect(prefs.voiceLang) { chat.setVoiceLang(prefs.voiceLang) }

    val teamLocked by app.teamLocked.collectAsState()
    val context = androidx.compose.ui.platform.LocalContext.current
    if (teamLocked && activeTeam != null) TeamLockedDialog(
        canManage = PERM_BILLING in activeTeam.permissions,
        onBuy = { context.openWeb(teamPlanUrl(client.baseUrl, activeTeam.id)) },
        onDismiss = app::closeTeamLocked,
    )

    val chatScale by animateFloatAsState(
        targetValue = if (dest == Dest.Chat || reduceMotion) 1f else 0.985f,
        animationSpec = tween(240, easing = Motion.easePage),
        label = "chatScale",
    )

    Box(Modifier.fillMaxSize().background(LunarisTheme.colors.bg)) {
        Box(
            Modifier
                .fillMaxSize()
                .graphicsLayer {
                    scaleX = chatScale
                    scaleY = chatScale
                },
        ) {
            ChatScreen(
                session, chat,
                accounts = accountsState.first, activeEmail = accountsState.second, onSwitchAccount = { app.switchAccount(it) }, onAddAccount = { app.addAccount() }, onNavigate = { personaFrom = Dest.Chat; marketViaPersonalization = false; storeFrom = Dest.Chat; teamFrom = Dest.Chat; fromCodeHub = false; go(it) }, onSwitchOrg = { app.switchOrg(it) }, onBalance = app::setBalance,
                onBackToProject = when {
                    fromCodeHub && (chatState.mode == "code" || chatState.chatId == fromChat) -> ({
                        fromCodeHub = false
                        go(Dest.CodeHub)
                    })
                    fromProject != null && (chatState.chatId == fromChat || chatState.projectId == fromProject) -> ({
                        projectId = fromProject
                        go(Dest.ProjectDetail)
                    })
                    else -> null
                },
            )
        }
        // 页面切换：基于真实导航栈记录的前进/返回方向推拉，全深度一致、不透明无残影
        androidx.compose.animation.AnimatedContent(
            targetState = dest,
            transitionSpec = { destTransition(navForward, reduceMotion) },
            label = "dest",
        ) { d ->
        when (d) {
                Dest.Chat -> Unit
                Dest.CodeHub -> CodeHubScreen(
                    vm = chat,
                    onBack = { go(Dest.Chat) },
                    onOpenChat = { id ->
                        fromProject = null
                        fromChat = id
                        fromCodeHub = true
                        chat.open(id)
                        go(Dest.Chat)
                    },
                    onStartSession = { pid, devId, prompt ->
                        fromProject = null
                        fromChat = null
                        fromCodeHub = true
                        chat.startCodeSession(projectId = pid, deviceId = devId, prompt = prompt)
                        go(Dest.Chat)
                    },
                    onManageDevices = { devicesFrom = Dest.CodeHub; go(Dest.Devices) },
                )
                Dest.Settings -> SettingsScreen(
                    onHelp = { runCatching { context.startActivity(android.content.Intent(android.content.Intent.ACTION_VIEW, android.net.Uri.parse(session.boot.brand.helpUrl?.takeIf { it.startsWith("https://") } ?: (client.baseUrl + "/help/")))) } },
                    session = session, vm = account,
                    onBack = { go(Dest.Chat) }, onOpen = { personaFrom = Dest.Settings; storeFrom = Dest.Settings; marketViaPersonalization = false; go(it) },
                    onLogout = { go(Dest.Chat); app.logout() },
                    accounts = accountsState.first, activeEmail = accountsState.second,
                    onSwitchAccount = { go(Dest.Chat); app.switchAccount(it) }, onAddAccount = { go(Dest.Chat); app.addAccount() },
                )
                Dest.SettingsGeneral -> GeneralSettingsScreen(prefs, onOpen = { go(it) }) { go(Dest.Settings) }
                Dest.Gallery -> GalleryScreen(onBack = { go(personaFrom) }, onRegenerate = { g -> chat.prefillImage(g); go(Dest.Chat) })
                Dest.Downloads -> DownloadsScreen(client.baseUrl) { go(Dest.SettingsGeneral) }
                Dest.SettingsAccount -> AccountSettingsScreen(
                    session, account, client.baseUrl, onBack = { go(Dest.Settings) },
                    onSwitchOrg = { go(Dest.Chat); app.switchOrg(it) },
                    onChangeServer = { go(Dest.Chat); app.changeServer() },
                    onLogout = { go(Dest.Chat); app.logout() },
                    onProfile = app::refreshMe,
                    onChangePassword = { go(Dest.ChangePassword) },
                    onDevices = { devicesFrom = Dest.SettingsAccount; go(Dest.Devices) },
                    onSecurity = { go(Dest.Security) },
                    onInvite = { go(Dest.Invite) },
                    onOrganizations = { go(Dest.Organizations) },
                )
                Dest.Devices -> DevicesScreen(onBack = { go(devicesFrom) })
                Dest.Security -> SecurityScreen(
                    onBack = { go(Dest.SettingsAccount) },
                    onPassword = { has -> go(if (has) Dest.ChangePassword else Dest.SetPassword) },
                    serverUrl = { path -> client.url(path) },
                )
                Dest.SetPassword -> ChangePasswordScreen(forced = false, setMode = true, onSubmit = app::changePassword, onDone = { go(Dest.Security) }, onBack = { go(Dest.Security) })
                Dest.Store -> StoreScreen(
                    onBack = { go(storeFrom) },
                    onPaid = { app.refreshMe(); app.refreshPlan(); chat.refreshModels() },
                )
                Dest.Invite -> InviteScreen(onBack = { go(Dest.SettingsAccount) }, siteBase = session.boot.brand.siteUrl?.takeIf { it.isNotBlank() } ?: client.baseUrl)
                Dest.ChangePassword -> ChangePasswordScreen(forced = false, onSubmit = app::changePassword, onDone = { go(Dest.SettingsAccount) }, onBack = { go(Dest.SettingsAccount) })
                Dest.SettingsPrivacy -> PrivacySettingsScreen(account, onBack = { go(Dest.Settings) }, onOpen = { go(it) }, onDeleted = { go(Dest.Chat); app.logout() })
                Dest.SettingsBilling -> BillingSettingsScreen(session, account, onBack = { go(Dest.Settings) }, onBalance = { app.setBalance(it); chat.refreshModels() }, onBuy = { storeFrom = Dest.SettingsBilling; go(Dest.Store) }, onTeam = { go(Dest.TeamHome) })
                Dest.SettingsFeatures -> FeaturesSettingsScreen(chat, account, session.boot, onBack = { go(Dest.Settings) })
                Dest.Usage -> UsageScreen(session, account) { go(Dest.Settings) }
                Dest.Projects -> ProjectsScreen(
                    library, onBack = { go(Dest.Chat) }, onCreate = { go(Dest.ProjectNew) },
                    onOpen = { projectId = it.id; go(Dest.ProjectDetail) },
                )
                Dest.ProjectNew -> NewProjectScreen(library, onBack = { go(Dest.Projects) }) { id ->
                    projectId = id; go(Dest.ProjectDetail)
                }
                Dest.ProjectDetail -> projectId?.let { pid ->
                    ProjectDetailScreen(
                        projectVm, pid, onBack = { go(Dest.Projects) },
                        onOpenChat = { id -> chat.open(id); fromProject = pid; fromChat = id; go(Dest.Chat) },
                        onNewChat = { p -> chat.newChat(); chat.pickProject(p.id); fromProject = pid; fromChat = null; go(Dest.Chat) },
                        onNewCodeChat = { p -> chat.newChat(); chat.setMode("code"); chat.pickProject(p.id); fromProject = pid; fromChat = null; go(Dest.Chat) },
                        models = chatState.models,
                        onAnswer = { tid, text -> chat.open(tid); chat.setPrefill(text); fromProject = pid; fromChat = tid; go(Dest.Chat) },
                        onDeleted = { library.loadProjects(); go(Dest.Projects) },
                    )
                }
                Dest.Assistants -> AssistantsScreen(library, onBack = { go(personaFrom) }) { a ->
                    chat.newChat(); chat.pickAssistant(a.id); go(Dest.Chat)
                }
                Dest.Artifacts -> ArtifactsScreen(
                    library, onBack = { go(Dest.Chat) },
                    onCreate = { prompt -> chat.newChat(); chat.setPrefill(prompt); go(Dest.Chat) },
                    onGallery = { personaFrom = Dest.Artifacts; go(Dest.Gallery) },
                ) { e ->
                    chat.open(e.chatId); chat.requestArtifact(e.artifact.identifier); go(Dest.Chat)
                }
                Dest.Tasks -> TasksScreen(tasks, chatState.models, onBack = { go(Dest.Chat) }) { id -> chat.open(id); go(Dest.Chat) }
                Dest.Connectors -> ConnectorsScreen(library, onMarket = { go(Dest.McpMarket) }) { go(personaFrom); chat.refreshAll() }
                Dest.Personalization -> PersonalizationScreen(
                    displayName = session.me.displayName,
                    email = session.me.email,
                    onBack = { chat.loadAccountPersona(); go(personaFrom) },
                    onChangePersona = { marketViaPersonalization = true; go(Dest.PersonaMarket) },
                    onChanged = chat::loadAccountPersona,
                )
                Dest.PersonaMarket -> PersonalizationMarketScreen(
                    initialTab = 0,
                    onBack = { chat.loadAccountPersona(); go(if (marketViaPersonalization) Dest.Personalization else personaFrom) },
                    onOpenSettings = {
                        marketViaPersonalization = false
                        personaFrom = Dest.PersonaMarket
                        go(Dest.Personalization)
                    },
                    onChanged = chat::loadAccountPersona,
                )
                Dest.McpMarket -> MarketScreen("mcp", onBack = { go(Dest.Connectors) }, onInstalled = {})
                Dest.SkillMarket -> MarketScreen("skills", onBack = { go(Dest.Skills) }, onInstalled = {})
                Dest.Reflect -> ReflectScreen { go(Dest.Settings) }
                Dest.Plugins -> PluginsScreen(library) { go(Dest.Settings) }
                Dest.Skills -> SkillsScreen(library, onMarket = { go(Dest.SkillMarket) }) { go(personaFrom) }
                Dest.Memories -> MemoriesScreen(library) { go(personaFrom); chat.refreshAll() }
                Dest.Organizations -> OrganizationsScreen(
                    session = session,
                    onBack = { go(Dest.Chat) },
                    onSwitchOrg = { id -> go(Dest.Chat); app.switchOrg(id) },
                    onOpenDetail = { orgBack = Dest.Organizations; go(Dest.OrgDetail) },
                    onOpenHome = { go(Dest.TeamHome) },
                )
                Dest.OrgDetail -> activeTeam?.let { active ->
                    OrgDetailScreen(
                        org = active, meId = session.me.id,
                        siteBase = session.boot.brand.siteUrl?.takeIf { it.isNotBlank() } ?: client.baseUrl,
                        onBack = { go(orgBack) },
                        onRefreshOrgs = app::refreshOrgs,
                        onSwitchedOrg = { id -> go(Dest.Chat); app.switchOrg(id) },
                    )
                }
                Dest.TeamHome -> activeTeam?.let { active ->
                    TeamHomeScreen(
                        active, client.baseUrl, onBack = { go(Dest.Chat) },
                        onOpen = { d -> teamFrom = Dest.TeamHome; orgBack = Dest.TeamHome; personaFrom = Dest.TeamHome; go(d) },
                        onChat = { id -> chat.open(id); go(Dest.Chat) },
                        onProject = { id -> projectId = id; go(Dest.ProjectDetail) },
                    )
                }
                Dest.TeamChats -> if (activeTeam != null) TeamChatsScreen(onBack = { go(teamFrom) }) { id -> chat.open(id); go(Dest.Chat) }
                Dest.TeamKnowledge -> activeTeam?.let { TeamKnowledgeScreen(it) { go(teamFrom) } }
                Dest.Import -> ImportScreen(
                    onBack = { go(Dest.Chat) },
                    onImported = { firstChatId ->
                        chat.refreshAll()
                        library.loadProjects()
                        if (firstChatId.isNotBlank()) chat.open(firstChatId)
                        go(Dest.Chat)
                    },
                )
            }
        }
    }
}

/**
 * 页面切换动效：仿原生共享轴水平推拉（240ms 共享页面曲线）：
 * - 前进推入：新页面从右侧 24% 实心平滑滑入（不透出底层 ChatScreen），旧页面轻微左退 8% 保持不透明，彻底消除跨子页切换闪烁；
 * - 返回弹出：顶层页面向右滑出并淡出，底层页面从 -8% 平稳复位；
 * - 减少动效时直接切换。
 */
private fun destTransition(forward: Boolean, reduce: Boolean): androidx.compose.animation.ContentTransform {
    val none = androidx.compose.animation.EnterTransition.None togetherWith androidx.compose.animation.ExitTransition.None
    if (reduce) return none
    val slideSpec = androidx.compose.animation.core.tween<androidx.compose.ui.unit.IntOffset>(
        240,
        easing = app.lunaris.ui.theme.Motion.easePage,
    )
    val fadeInSpec = androidx.compose.animation.core.tween<Float>(120, easing = app.lunaris.ui.theme.Motion.easeOut)
    val fadeOutSpec = androidx.compose.animation.core.tween<Float>(160, easing = app.lunaris.ui.theme.Motion.easeOut)
    return if (forward) {
        androidx.compose.animation.ContentTransform(
            androidx.compose.animation.slideInHorizontally(slideSpec) { (it * 0.24f).toInt() } + fadeIn(fadeInSpec, initialAlpha = 0.85f),
            androidx.compose.animation.slideOutHorizontally(slideSpec) { -(it * 0.08f).toInt() },
            targetContentZIndex = 1f,
        )
    } else {
        androidx.compose.animation.ContentTransform(
            androidx.compose.animation.slideInHorizontally(slideSpec) { -(it * 0.08f).toInt() },
            androidx.compose.animation.slideOutHorizontally(slideSpec) { (it * 0.24f).toInt() } + fadeOut(fadeOutSpec),
            targetContentZIndex = -1f,
        )
    }
}
