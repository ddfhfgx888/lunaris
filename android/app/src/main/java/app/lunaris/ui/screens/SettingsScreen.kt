package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.ui.unit.sp
import androidx.compose.foundation.layout.size
import androidx.compose.material.icons.outlined.Info
import androidx.compose.material.icons.outlined.ExpandMore
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.Logout
import androidx.compose.material.icons.outlined.AccountCircle
import androidx.compose.material.icons.outlined.Animation
import androidx.compose.material.icons.outlined.Business
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.Cloud
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material.icons.outlined.FileUpload
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.Interests
import androidx.compose.material.icons.outlined.PhotoLibrary
import androidx.compose.material.icons.outlined.SmartToy
import androidx.compose.material.icons.outlined.Face
import androidx.compose.material.icons.outlined.Computer
import androidx.compose.material.icons.outlined.Image
import androidx.compose.material.icons.outlined.Bolt
import androidx.compose.material.icons.outlined.AccountBalanceWallet
import androidx.compose.material.icons.outlined.Extension
import androidx.compose.material.icons.outlined.FastForward
import androidx.compose.material.icons.outlined.FormatSize
import androidx.compose.material.icons.outlined.Language
import androidx.compose.material.icons.outlined.GraphicEq
import androidx.compose.material.icons.outlined.Language
import androidx.compose.material.icons.outlined.Mail
import androidx.compose.material.icons.outlined.Palette
import androidx.compose.material.icons.outlined.PrivacyTip
import androidx.compose.material.icons.outlined.Psychology
import androidx.compose.material.icons.outlined.Receipt
import androidx.compose.material.icons.outlined.Schedule
import androidx.compose.material.icons.outlined.Speed
import androidx.compose.material.icons.outlined.Sync
import androidx.compose.material.icons.outlined.Terminal
import androidx.compose.material.icons.outlined.TextFields
import androidx.compose.material.icons.outlined.Tune
import androidx.compose.material.icons.outlined.TravelExplore
import androidx.compose.material.icons.outlined.Vibration
import androidx.compose.material.icons.outlined.WorkspacePremium
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.AlertDialog
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import app.lunaris.net.Bootstrap
import app.lunaris.net.LunarisApi
import app.lunaris.net.UsageResp
import app.lunaris.net.userMessage
import app.lunaris.ui.Dest
import app.lunaris.ui.Phase
import app.lunaris.ui.chat.ChatUiState
import app.lunaris.ui.chat.effortLabel
import app.lunaris.ui.components.ClaudeSwitch
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.GroupBlock
import app.lunaris.ui.components.GroupCard
import app.lunaris.ui.components.GroupRow
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

data class AccountState(
    val usage: UsageResp? = null,
    val ledger: List<app.lunaris.net.LedgerItem>? = null,
    val displayName: String? = null,
    val redeeming: Boolean = false,
    val message: String? = null,
    val error: String? = null,
    val summary: app.lunaris.net.UsageSummary? = null,
)

class AccountViewModel(private val api: LunarisApi) : ViewModel() {
    private val _state = MutableStateFlow(AccountState())
    val state = _state.asStateFlow()

    fun load() = viewModelScope.launch {
        runCatching { api.usage() }
            .onSuccess { u -> _state.update { it.copy(usage = u) } }
            .onFailure { e -> _state.update { it.copy(error = e.userMessage()) } }
    }

    fun loadSummary() = viewModelScope.launch {
        runCatching { api.usageSummary(30, java.util.TimeZone.getDefault().id) }.onSuccess { r -> _state.update { it.copy(summary = r) } }.onFailure(::fail)
    }

    private fun fail(e: Throwable) = _state.update { it.copy(error = e.userMessage()) }

    fun exportData(memoriesOnly: Boolean, onBytes: (ByteArray) -> Unit) = viewModelScope.launch {
        runCatching { if (memoriesOnly) api.exportMemories() else api.exportMe() }.onSuccess(onBytes).onFailure(::fail)
    }

    fun clearChats() = viewModelScope.launch {
        runCatching { api.clearChats() }.onSuccess { _state.update { it.copy(message = tr("已清空对话（置顶的保留）")) } }.onFailure(::fail)
    }

    fun clearMemories() = viewModelScope.launch {
        runCatching { api.clearMemories() }.onSuccess { _state.update { it.copy(message = tr("已清空记忆")) } }.onFailure(::fail)
    }

    fun deleteAccount(password: String, onDone: () -> Unit) = viewModelScope.launch {
        runCatching { api.deleteAccount(password) }.onSuccess { onDone() }.onFailure(::fail)
    }

    fun setAvatar(name: String, mime: String, bytes: ByteArray, onDone: () -> Unit) = viewModelScope.launch {
        runCatching { api.setAvatar(api.upload(name, mime, bytes).id) }
            .onSuccess { _state.update { it.copy(message = tr("头像已更新")) }; onDone() }.onFailure(::fail)
    }

    fun loadBilling() = viewModelScope.launch {
        runCatching { api.billing() }.onSuccess { b -> _state.update { it.copy(ledger = b.ledger) } }.onFailure(::fail)
    }

    fun rename(name: String, onDone: () -> Unit = {}) = viewModelScope.launch {
        runCatching { api.renameMe(name.trim()) }
            .onSuccess { r -> _state.update { it.copy(displayName = r.displayName, message = tr("已保存")) }; onDone() }
            .onFailure { e -> _state.update { it.copy(error = e.userMessage()) } }
    }

    fun setAllowExtraUsage(on: Boolean) = viewModelScope.launch {
        runCatching { api.setAllowExtraUsage(on) }.onSuccess { onPlanChanged() }.onFailure { e -> _state.update { it.copy(error = e.userMessage()) } }
    }

    /** 偏好 / 兑换后让根界面重新读取套餐。 */
    var onPlanChanged: () -> Unit = {}

    fun resetMessages() = _state.update { it.copy(message = null, error = null) }

    /** 兑换成功后回调新余额。 */
    fun redeem(code: String, onBalance: (Long) -> Unit) = viewModelScope.launch {
        if (code.isBlank()) return@launch
        _state.update { it.copy(redeeming = true, message = null, error = null) }
        try {
            val r = api.redeem(code)
            val msg = r.effect.ifBlank { if (r.type == "credits") tr("已到账 {0} 积分", r.credits) else tr("已开通「{0}」，到期 {1}", r.plan.orEmpty(), r.endsAt.orEmpty().take(10)) }
            _state.update { it.copy(message = msg) }
            onBalance(r.balance)
            load()
        } catch (e: Exception) {
            _state.update { it.copy(error = e.userMessage()) }
        } finally {
            _state.update { it.copy(redeeming = false) }
        }
    }
}

val themeNames = listOf("system" to tr("跟随系统"), "light" to tr("浅色"), "dark" to tr("深色"))
val fontNames = listOf("default" to tr("默认"), "serif" to tr("衬线"))
val textSizeNames = listOf("small" to tr("小"), "default" to tr("默认"), "large" to tr("大"), "xlarge" to tr("特大"))
val voiceLangNames = listOf(
    "auto" to tr("跟随系统"),
    "zh" to tr("中文"),
    "zh-TW" to tr("繁体中文"),
    "en" to "English",
    "ja" to tr("日本語"),
    "ko" to tr("韩语"),
    "fr" to tr("法语"),
    "de" to tr("德语"),
    "es" to tr("西班牙语"),
)

/** 本地外观与行为设置，由 SettingsStore 持久化。 */
class Prefs(
    val themeMode: String,
    val fontStyle: String,
    val haptics: Boolean,
    val textSize: String,
    val reduceMotion: Boolean,
    val voiceLang: String,
    val onThemeMode: (String) -> Unit,
    val onFontStyle: (String) -> Unit,
    val onHaptics: (Boolean) -> Unit,
    val onTextSize: (String) -> Unit,
    val onReduceMotion: (Boolean) -> Unit,
    val onVoiceLang: (String) -> Unit,
)

@Composable
private fun planOf(session: Phase.SignedIn, state: AccountState): String? = state.usage?.plan ?: session.me.plan

/** 设置主页（参照 Claude 安卓版）：账户卡，常规 / 账户 / 隐私 / 账单 / 使用情况，功能入口，退出登录。 */
@Composable
fun SettingsScreen(
    onHelp: () -> Unit,
    session: Phase.SignedIn,
    vm: AccountViewModel,
    onBack: () -> Unit,
    onOpen: (Dest) -> Unit,
    onLogout: () -> Unit,
    accounts: List<app.lunaris.data.SavedAccount> = emptyList(),
    activeEmail: String? = null,
    onSwitchAccount: (app.lunaris.data.SavedAccount) -> Unit = {},
    onAddAccount: () -> Unit = {},
) {
    val c = LunarisTheme.colors
    val state by vm.state.collectAsState()
    LaunchedEffect(Unit) { vm.load() }
    val plan = planOf(session, state)
    var switcher by remember { mutableStateOf(false) }
    if (switcher) app.lunaris.ui.components.AccountSwitcherSheet(accounts, activeEmail ?: session.me.email, onSwitchAccount, onAddAccount) { switcher = false }

    Page(tr("设置"), onBack) {
        Row(
            Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(22.dp))
                .background(c.surface)
                .clickable { switcher = true }
                .padding(Space.s4),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Space.s3),
        ) {
            Text(session.me.email, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium, color = c.text, maxLines = 1)
            if (plan != null) Text(plan, Modifier.clip(CircleShape).background(c.ink).padding(horizontal = 12.dp, vertical = 6.dp), style = MaterialTheme.typography.labelMedium, color = c.onInk)
            Icon(Icons.Outlined.ExpandMore, tr("切换账号"), Modifier.size(20.dp), tint = c.text3)
        }

        GroupCard {
            GroupRow(tr("常规"), icon = Icons.Outlined.Tune, subtitle = tr("主题、字体、文字大小、动效、语音"), onClick = { onOpen(Dest.SettingsGeneral) })
            GroupRow(tr("个性化"), icon = Icons.Outlined.Face, subtitle = tr("基础风格、语气、首页称呼与人格"), onClick = { onOpen(Dest.Personalization) })
            GroupRow(tr("账户"), icon = Icons.Outlined.AccountCircle, onClick = { onOpen(Dest.SettingsAccount) })
            GroupRow(tr("帮助"), icon = Icons.Outlined.Info, onClick = onHelp)
            GroupRow(tr("隐私"), icon = Icons.Outlined.PrivacyTip, onClick = { onOpen(Dest.SettingsPrivacy) })
            if (app.lunaris.ui.LocalBillingOn.current) {
            // 团队空间里只算团队的套餐，个人套餐到个人空间再买
            if (session.orgs.none { it.active && it.type == "team" }) GroupRow(tr("购买套餐"), icon = Icons.Outlined.WorkspacePremium, subtitle = tr("升级套餐、购买额外用量"), onClick = { onOpen(Dest.Store) })
            GroupRow(tr("账单"), icon = Icons.Outlined.Receipt, subtitle = tr("套餐额度、额外用量与兑换码"), onClick = { onOpen(Dest.SettingsBilling) })
            }
            GroupRow(tr("使用情况"), icon = Icons.Outlined.Speed, onClick = { onOpen(Dest.Usage) })
        }

        GroupCard {
            GroupRow(tr("功能"), icon = Icons.Outlined.Tune, subtitle = tr("联网搜索、记忆偏好、工具权限、默认模型"), onClick = { onOpen(Dest.SettingsFeatures) })
            GroupRow(tr("记忆"), icon = Icons.Outlined.Psychology, onClick = { onOpen(Dest.Memories) })
            GroupRow(tr("导入对话与项目"), icon = Icons.Outlined.FileUpload, subtitle = tr("从 ChatGPT、Claude、Codex 等迁移"), onClick = { onOpen(Dest.Import) })
            GroupRow(tr("技能"), icon = Icons.Outlined.Description, onClick = { onOpen(Dest.Skills) })
            GroupRow(tr("连接器"), icon = Icons.Outlined.Extension, onClick = { onOpen(Dest.Connectors) })
            GroupRow(tr("回顾"), icon = Icons.Outlined.Sync, onClick = { onOpen(Dest.Reflect) })
            GroupRow(tr("插件"), icon = Icons.Outlined.Interests, onClick = { onOpen(Dest.Plugins) })
        }

        GroupCard { GroupRow(tr("退出登录"), icon = Icons.AutoMirrored.Outlined.Logout, onClick = onLogout, danger = true) }
    }
}

/** 常规：主题、字体、文字大小、动效、语音、触感。 */
@Composable
fun GeneralSettingsScreen(prefs: Prefs, onOpen: (Dest) -> Unit, onBack: () -> Unit) {
    val c = LunarisTheme.colors
    val updates: app.lunaris.data.UpdateManager = org.koin.compose.koinInject()
    val context = androidx.compose.ui.platform.LocalContext.current
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    LaunchedEffect(updates) { updates.messages.collect { android.widget.Toast.makeText(context, it, android.widget.Toast.LENGTH_SHORT).show() } }
    var dialog by remember { mutableStateOf<String?>(null) }
    Page(tr("常规"), onBack) {
        SectionLabel(tr("外观"))
        GroupCard {
            GroupRow(tr("颜色模式"), icon = Icons.Outlined.Palette, subtitle = themeNames.labelOf(prefs.themeMode), onClick = { dialog = "theme" })
            GroupRow(tr("字体样式"), icon = Icons.Outlined.TextFields, subtitle = fontNames.labelOf(prefs.fontStyle), onClick = { dialog = "font" })
            GroupRow(tr("文字大小"), icon = Icons.Outlined.FormatSize, subtitle = textSizeNames.labelOf(prefs.textSize), onClick = { dialog = "size" })
            GroupRow(languageRowTitle(), icon = Icons.Outlined.Language, subtitle = languageNames().labelOf(app.lunaris.i18n.I18n.choice), onClick = { dialog = "lang" })
        }
        SectionLabel(tr("交互"))
        GroupCard {
            GroupRow(
                tr("减少动效"), icon = Icons.Outlined.Animation, subtitle = tr("按下不再缩放"),
                trailing = { Switch(prefs.reduceMotion, prefs.onReduceMotion, colors = SwitchDefaults.colors(checkedTrackColor = c.accent)) },
            )
            GroupRow(
                tr("触感反馈"), icon = Icons.Outlined.Vibration,
                trailing = { Switch(prefs.haptics, prefs.onHaptics, colors = SwitchDefaults.colors(checkedTrackColor = c.accent)) },
            )
        }
        SectionLabel(tr("语音"))
        GroupCard {
            GroupRow(tr("听写语言"), icon = Icons.Outlined.GraphicEq, subtitle = voiceLangNames.labelOf(prefs.voiceLang), onClick = { dialog = "voice" })
        }
        SectionLabel(tr("关于"))
        GroupCard {
            GroupRow(tr("版本"), icon = Icons.Outlined.Description, value = updates.currentVersion)
            GroupRow(tr("检查更新"), icon = Icons.Outlined.Sync, onClick = { scope.launch { updates.check(manual = true) } })
            GroupRow(tr("下载其它客户端"), icon = Icons.Outlined.Download, subtitle = tr("Windows / macOS 桌面版、网页版"), onClick = { onOpen(Dest.Downloads) })
        }
    }
    when (dialog) {
        "theme" -> ChoiceDialog(tr("颜色模式"), themeNames, prefs.themeMode, { prefs.onThemeMode(it); dialog = null }) { dialog = null }
        "font" -> ChoiceDialog(tr("字体样式"), fontNames, prefs.fontStyle, { prefs.onFontStyle(it); dialog = null }) { dialog = null }
        "size" -> ChoiceDialog(tr("文字大小"), textSizeNames, prefs.textSize, { prefs.onTextSize(it); dialog = null }) { dialog = null }
        "lang" -> ChoiceDialog(languageRowTitle(), languageNames(), app.lunaris.i18n.I18n.choice, { dialog = null; if (it != app.lunaris.i18n.I18n.choice) app.lunaris.i18n.I18n.setChoice(context, it) }) { dialog = null }
        "voice" -> ChoiceDialog(tr("听写语言"), voiceLangNames, prefs.voiceLang, { prefs.onVoiceLang(it); dialog = null }) { dialog = null }
    }
}

// 同时保留英文 "Language"，看不懂当前语言的人也能找到入口
private fun languageRowTitle() = if (app.lunaris.i18n.I18n.lang == "en") "Language / 语言" else tr("界面语言") + " / Language"

private fun languageNames(): List<Pair<String, String>> = buildList {
    add("system" to tr("跟随系统（{0}）", app.lunaris.i18n.I18n.labelOf(app.lunaris.i18n.I18n.detectedSystemLang)))
    for (item in app.lunaris.i18n.I18n.supported) {
        add(item.id to item.label)
    }
}

private fun List<Pair<String, String>>.labelOf(key: String) = firstOrNull { it.first == key }?.second ?: first().second

/** 账户：邮箱、套餐、组织切换、服务器、退出。 */
@Composable
fun AccountSettingsScreen(
    session: Phase.SignedIn,
    vm: AccountViewModel,
    server: String,
    onBack: () -> Unit,
    onSwitchOrg: (String) -> Unit,
    onChangeServer: () -> Unit,
    onLogout: () -> Unit,
    onProfile: () -> Unit,
    onChangePassword: () -> Unit = {},
    onDevices: () -> Unit = {},
    onSecurity: () -> Unit = {},
    onInvite: () -> Unit = {},
    onOrganizations: () -> Unit = {},
) {
    val c = LunarisTheme.colors
    val state by vm.state.collectAsState()
    val context = androidx.compose.ui.platform.LocalContext.current
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    var tick by remember { mutableStateOf(0) }
    var cropSource by remember { mutableStateOf<ByteArray?>(null) }
    cropSource?.let { src ->
        app.lunaris.ui.components.AvatarCropDialog(
            src,
            onDone = { bytes -> cropSource = null; vm.setAvatar("avatar.jpg", "image/jpeg", bytes) { tick++; onProfile() } },
            onCancel = { cropSource = null },
        )
    }
    val picker = androidx.activity.compose.rememberLauncherForActivityResult(androidx.activity.result.contract.ActivityResultContracts.GetContent()) { uri ->
        if (uri != null) scope.launch {
            val f = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) { app.lunaris.ui.readUri(context, uri) }
            if (f == null) android.widget.Toast.makeText(context, tr("无法读取图片，或超过 20MB"), android.widget.Toast.LENGTH_SHORT).show()
            else cropSource = f.third   // 先让用户拖动 / 缩放调整，确认后才上传
        }
    }
    LaunchedEffect(Unit) { vm.load() }
    val plan = planOf(session, state)
    var renaming by remember { mutableStateOf(false) }
    Page(tr("账户"), onBack) {
        GroupCard {
            GroupRow(
                tr("头像"), onClick = { picker.launch("image/*") },
                trailing = { app.lunaris.ui.Avatar(session.me.avatarUrl, session.me.email.firstOrNull()?.uppercase() ?: "?", 40.dp, tick) },
            )
            GroupRow(tr("邮箱"), icon = Icons.Outlined.Mail, value = session.me.email)
            GroupRow(
                tr("名称"), icon = Icons.Outlined.AccountCircle, value = (state.displayName ?: session.me.displayName)?.takeIf { it.isNotBlank() } ?: tr("未设置"),
                onClick = { renaming = true },
            )
            if (app.lunaris.ui.LocalBillingOn.current) GroupRow(tr("套餐"), icon = Icons.Outlined.WorkspacePremium, value = plan ?: tr("无"))
            GroupRow(tr("登录与安全"), icon = Icons.Outlined.Lock, subtitle = tr("邮箱验证、Google 绑定、密码"), onClick = onSecurity)
            GroupRow(tr("邀请好友"), icon = Icons.Outlined.WorkspacePremium, onClick = onInvite)
            if (app.lunaris.ui.LocalPlan.current.features["remoteControl"] == true) GroupRow(tr("我的电脑"), icon = Icons.Outlined.Computer, subtitle = tr("远程读取你电脑上的文件"), onClick = onDevices)
        }
        SectionLabel(tr("空间与团队"))
        GroupCard {
            val billingOn = app.lunaris.ui.LocalBillingOn.current
            session.orgs.forEach { o ->
                val personal = o.type == "personal"
                GroupRow(
                    if (personal) tr("个人空间") else o.name, icon = if (personal) Icons.Outlined.AccountCircle else Icons.Outlined.Business,
                    subtitle = listOf(if (personal) "" else roleLabel(o.role) + tr(" · {0} 人", o.memberCount), planBadge(o.plan, billingOn)).filter { it.isNotBlank() }.joinToString(" · ").ifBlank { null },
                    onClick = if (o.active) null else ({ onSwitchOrg(o.id) }),
                    trailing = { if (o.active) Icon(Icons.Outlined.Check, tr("当前空间"), tint = c.accent) },
                )
            }
            GroupRow(tr("管理空间与团队"), icon = Icons.Outlined.Tune, subtitle = tr("创建团队，或通过邀请加入"), onClick = onOrganizations)
        }
        SectionLabel(tr("服务器"))
        GroupCard {
            GroupRow(tr("当前服务器"), icon = Icons.Outlined.Cloud, subtitle = server.removePrefix("https://").removePrefix("http://"))
            GroupRow(tr("更换服务器"), icon = Icons.Outlined.Sync, onClick = onChangeServer)
        }
        GroupCard { GroupRow(tr("退出登录"), icon = Icons.AutoMirrored.Outlined.Logout, onClick = onLogout, danger = true) }
    ResultToast(vm)
    if (renaming) RenameDialog(state.displayName ?: session.me.displayName.orEmpty(), { renaming = false }) { n -> renaming = false; vm.rename(n) { onProfile() } }
    }
}

/** 操作结果与失败原因：每个会触发 [AccountViewModel] 操作的页面都要放一个，否则失败没有任何提示。 */
@Composable
private fun ResultToast(vm: AccountViewModel) {
    val state by vm.state.collectAsState()
    val context = androidx.compose.ui.platform.LocalContext.current
    LaunchedEffect(state.message, state.error) {
        (state.message ?: state.error)?.let { android.widget.Toast.makeText(context, it, android.widget.Toast.LENGTH_SHORT).show(); vm.resetMessages() }
    }
}

@Composable
private fun RenameDialog(initial: String, onDismiss: () -> Unit, onSave: (String) -> Unit) {
    var v by remember { mutableStateOf(initial) }
    val c = LunarisTheme.colors
    AlertDialog(
        onDismissRequest = onDismiss, title = { Text(tr("修改名称")) },
        text = { Field(v, { v = it.take(40) }, tr("显示名称（1 到 40 字）"), Modifier.fillMaxWidth()) },
        confirmButton = { TextButton({ onSave(v) }, enabled = v.isNotBlank()) { Text(tr("保存"), color = c.accent) } },
        dismissButton = { TextButton(onDismiss) { Text(tr("取消"), color = c.text) } },
        containerColor = c.surface, shape = RoundedCornerShape(28.dp),
    )
}

/** 隐私：导出我的数据、清空对话与记忆、删除账号。 */
@Composable
fun PrivacySettingsScreen(vm: AccountViewModel, onBack: () -> Unit, onOpen: (Dest) -> Unit, onDeleted: () -> Unit) {
    val c = LunarisTheme.colors
    val state by vm.state.collectAsState()
    val context = androidx.compose.ui.platform.LocalContext.current
    var confirm by remember { mutableStateOf<String?>(null) }
    var password by remember { mutableStateOf("") }
    ResultToast(vm)
    Page(tr("隐私"), onBack) {
        Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(22.dp)).background(c.surface).padding(Space.s4), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
            Text(tr("你的对话保存在你连接的服务器上，客户端只做缓存。"), style = MaterialTheme.typography.bodyLarge, color = c.text)
            Text(tr("临时对话不保存历史，也不读写记忆。"), style = MaterialTheme.typography.bodyMedium, color = c.text2)
        }
        GroupCard {
            GroupRow(tr("管理记忆"), icon = Icons.Outlined.Psychology, subtitle = tr("查看、编辑、清空，或关闭记忆"), onClick = { onOpen(Dest.Memories) })
            GroupRow(tr("导出我的数据"), icon = Icons.Outlined.Receipt, subtitle = tr("对话、记忆、项目等，打包成 zip"), onClick = {
                vm.exportData(false) { b -> app.lunaris.ui.shareBytes(context, "lunaris-export.zip", "application/zip", b) }
            })
        }
        GroupCard {
            GroupRow(tr("清空对话"), subtitle = tr("置顶的对话保留"), onClick = { confirm = "chats" }, danger = true)
            GroupRow(tr("清空记忆"), onClick = { confirm = "memories" }, danger = true)
            GroupRow(tr("删除账号"), subtitle = tr("账号和全部数据永久删除"), onClick = { password = ""; confirm = "account" }, danger = true)
        }
    }
    confirm?.let { kind ->
        AlertDialog(
            onDismissRequest = { confirm = null },
            title = { Text(when (kind) { "chats" -> tr("清空所有对话？"); "memories" -> tr("清空所有记忆？"); else -> tr("删除账号？") }) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                    Text(if (kind == "account") tr("账号以及对话、记忆、项目、文件等全部数据会被永久删除，无法恢复。请输入密码确认。") else tr("此操作无法恢复。"))
                    if (kind == "account") Field(password, { password = it }, tr("密码"), Modifier.fillMaxWidth(), password = true)
                }
            },
            confirmButton = {
                TextButton(
                    {
                        confirm = null
                        when (kind) {
                            "chats" -> vm.clearChats()
                            "memories" -> vm.clearMemories()
                            else -> vm.deleteAccount(password) { onDeleted() }
                        }
                    },
                    enabled = kind != "account" || password.isNotBlank(),
                ) { Text(if (kind == "account") tr("永久删除") else tr("清空"), color = c.danger) }
            },
            dismissButton = { TextButton({ confirm = null }) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
            shape = RoundedCornerShape(28.dp),
        )
    }
}

/** 账单：积分、套餐与兑换码（本平台的套餐只通过兑换码发放）。 */
@Composable
fun BillingSettingsScreen(session: Phase.SignedIn, vm: AccountViewModel, onBack: () -> Unit, onBalance: (Long) -> Unit, onBuy: () -> Unit = {}, onTeam: () -> Unit = {}) {
    val c = LunarisTheme.colors
    val state by vm.state.collectAsState()
    var code by remember { mutableStateOf("") }
    LaunchedEffect(Unit) { vm.resetMessages(); vm.load(); vm.loadBilling() }
    val plan = planOf(session, state)
    val ends = state.usage?.planEndsAt ?: session.me.planEndsAt
    val team = session.orgs.firstOrNull { it.active && it.type == "team" }
    if (team != null) {
        // 团队空间：用量只算团队的套餐，个人套餐、余额和兑换码回到个人空间再处理
        Page(tr("账单"), onBack) {
            Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(22.dp)).background(c.surface).padding(Space.s6), verticalArrangement = Arrangement.spacedBy(Space.s3)) {
                Text(tr("当前在团队空间“{0}”", team.name), style = MaterialTheme.typography.titleMedium, color = c.text)
                Text(tr("在这里的用量只计入团队套餐，不会动用你的个人套餐或余额。要查看个人账单，请先切换到个人空间。"), style = MaterialTheme.typography.bodyMedium, color = c.text2)
                PrimaryButton(tr("查看团队套餐与额度"), onTeam, Modifier.fillMaxWidth())
            }
        }
        return
    }
    Page(tr("账单"), onBack) {
        val pl = app.lunaris.ui.LocalPlan.current
        val regionLabel = if (pl.usageRegion.isBlank() || pl.usageRegion == "global") tr("全球节点 · 全端通用") else tr("{0} 区域 · 全端通用", pl.usageRegion)
        val cardBorder = if (c.isDark) c.line else androidx.compose.ui.graphics.Color(0x14141413)
        Column(
            Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(14.dp))
                .background(c.surface)
                .border(1.dp, cardBorder, RoundedCornerShape(14.dp))
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
                Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        plan ?: tr("未订阅套餐"),
                        style = MaterialTheme.typography.titleLarge.copy(
                            fontSize = 20.sp,
                            fontWeight = androidx.compose.ui.text.font.FontWeight.SemiBold,
                        ),
                        color = c.text,
                    )
                    if (ends != null) {
                        Text(
                            tr("到期 {0}", ends.take(10)),
                            style = MaterialTheme.typography.labelSmall.copy(fontFeatureSettings = "tnum"),
                            color = c.text3,
                        )
                    }
                }
                if (pl.slug.isNotBlank()) {
                    Text(
                        pl.slug.uppercase(),
                        style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.sp, fontWeight = androidx.compose.ui.text.font.FontWeight.Medium),
                        color = c.text2,
                        modifier = Modifier
                            .clip(RoundedCornerShape(6.dp))
                            .background(c.subtle)
                            .border(0.5.dp, cardBorder, RoundedCornerShape(6.dp))
                            .padding(horizontal = 7.dp, vertical = 2.dp),
                    )
                }
            }
            PrimaryButton(tr("购买 / 升级套餐"), onBuy, Modifier.fillMaxWidth())
            WindowBar(tr("5 小时配额"), pl.windows.fiveHour)
            WindowBar(tr("7 天配额（1W）"), pl.windows.sevenDay)
            Text(
                tr("使用区域：{0}（Web / 桌面 / 手机 / CLI）", regionLabel),
                style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.5.sp),
                color = c.text3,
            )
        }
        SectionLabel(tr("额外用量"))
        GroupCard {
            GroupRow(
                tr("允许使用额外用量"), icon = Icons.Outlined.Bolt,
                subtitle = tr("套餐窗口配额用完后，自动衔接使用已兑换的额外额度"),
                trailing = { ClaudeSwitch(pl.extraUsage.enabled, { vm.setAllowExtraUsage(it) }) },
            )
        }
        val imgRows = listOf(
            Triple(tr("基础图片 · 每天"), pl.images.basic.perDay, 0), Triple(tr("基础图片 · 每 7 天"), pl.images.basic.per7d, 0),
            Triple(tr("高级图片 · 每天"), pl.images.advanced.perDay, 0), Triple(tr("高级图片 · 每 7 天"), pl.images.advanced.per7d, 0),
        ).filter { (_, q, _) -> !q.unlimited || q.unavailable }
        if (imgRows.isNotEmpty()) {
            SectionLabel(tr("图片额度"))
            GroupCard { imgRows.forEach { (label, q, _) -> GroupRow(label, value = if (q.unavailable) tr("不含") else tr("{0} / {1} 张", q.used, q.limit)) } }
        }
        if (pl.lockedModels.isNotEmpty()) {
            SectionLabel(tr("升级后可用的模型"))
            GroupCard { pl.lockedModels.forEach { m -> GroupRow(m.displayName.ifBlank { m.id }, icon = Icons.Outlined.Lock, value = m.needPlan?.name?.takeIf { it.isNotBlank() }?.let { tr("{0} 起", it) }) } }
        }
        if (pl.name.isNotBlank()) {
            SectionLabel(tr("套餐限制"))
            GroupCard {
                if (pl.limits.maxProjects > 0) GroupRow(tr("项目"), value = "${pl.usage.projects} / ${pl.limits.maxProjects}")
                if (pl.limits.maxScheduledTasks > 0) GroupRow(tr("定时任务"), value = "${pl.usage.scheduledTasks} / ${pl.limits.maxScheduledTasks}")
                if (pl.limits.maxStorageMB > 0) GroupRow(tr("文件存储"), value = "%.1f / %d MB".format(pl.usage.storageMB, pl.limits.maxStorageMB))
                if (pl.concurrency > 0) GroupRow(tr("同时生成"), value = "${pl.usage.concurrent} / ${pl.concurrency}")
            }
        }
        SectionLabel(tr("兑换码"))
        // 单层极简输入框 + 紧凑按钮（去双层套娃边框）
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                Field(code, { code = it }, tr("输入兑换码"), Modifier.weight(1f))
                PrimaryButton(
                    tr("兑换"),
                    { vm.redeem(code) { b -> code = ""; onBalance(b) } },
                    enabled = code.isNotBlank(),
                    loading = state.redeeming,
                )
            }
            state.message?.let { Text(it, color = c.success, style = MaterialTheme.typography.labelSmall, modifier = Modifier.padding(horizontal = 4.dp)) }
            state.error?.let { Text(it, color = c.danger, style = MaterialTheme.typography.labelSmall, modifier = Modifier.padding(horizontal = 4.dp)) }
        }
        Text(tr("套餐、额外用量权益和重置卡可通过在线购买或兑换码获得。"), color = c.text3, style = MaterialTheme.typography.labelSmall, modifier = Modifier.padding(horizontal = 4.dp))
    }
}

/** 功能：默认启用哪些能力、记忆设置、工具确认方式、默认思考强度、各用途的默认模型。 */
@Composable
fun FeaturesSettingsScreen(chatVm: app.lunaris.ui.chat.ChatViewModel, account: AccountViewModel, boot: Bootstrap, onBack: () -> Unit) {
    val c = LunarisTheme.colors
    val chat by chatVm.state.collectAsState()
    val context = androidx.compose.ui.platform.LocalContext.current
    ResultToast(account)
    var dialog by remember { mutableStateOf<String?>(null) }
    var importText by remember { mutableStateOf("") }
    val plan = app.lunaris.ui.LocalPlan.current
    @Composable
    fun sw(on: Boolean, feature: String? = null, toggle: () -> Unit) {
        val off = feature != null && !plan.has(feature)
        Switch(on && !off, { toggle() }, enabled = !off, colors = SwitchDefaults.colors(checkedTrackColor = c.accent))
    }
    val kinds = listOf("chat" to tr("对话"), "title" to tr("标题"), "summary" to tr("摘要"), "research" to tr("研究"))
    val sourceName = mapOf("user" to tr("你设置的"), "platform" to tr("平台默认"), "fallback" to tr("自动"))
    LaunchedEffect(Unit) { chatVm.refreshAll() }
    Page(tr("功能"), onBack) {
        GroupCard {
            if (boot.searchConfigured) GroupRow(
                tr("联网搜索"), icon = Icons.Outlined.Language,
                subtitle = if (!plan.has("webSearch")) app.lunaris.net.planText(tr("当前套餐不包含联网搜索"), tr("管理员未开放联网搜索")) else when (chat.searchMode) { "on" -> tr("始终开启"); "off" -> tr("关闭"); else -> tr("自动：模型觉得需要时才搜索") },
                onClick = if (plan.has("webSearch")) ({ dialog = "search" }) else null,
            )
            if (plan.has("imageGen")) GroupRow(tr("对话中自动生图"), icon = Icons.Outlined.Image, subtitle = tr("你说想画图时，模型会自己调用生图，不用先打开“生成图片”"), trailing = { sw(chat.autoImageGen, null) { chatVm.setAutoImageGen(!chat.autoImageGen) } })
        }
        SectionLabel(tr("记忆设置"))
        GroupCard {
            GroupRow(tr("搜索过往对话"), subtitle = tr("允许模型检索你以前的对话"), trailing = { sw(chat.memSearchHistory) { chatVm.setMemPref("searchHistory", !chat.memSearchHistory) } })
            GroupRow(tr("从对话中记住内容"), subtitle = tr("允许模型保存记忆"), trailing = { sw(chat.memGenerate) { chatVm.setMemPref("generateFromChats", !chat.memGenerate) } })
            GroupRow(tr("包含敏感信息"), subtitle = tr("健康、财务、证件等也允许被记住"), trailing = { sw(chat.memSensitive) { chatVm.setMemPref("includeSensitive", !chat.memSensitive) } })
            GroupRow(tr("导入记忆"), subtitle = tr("粘贴文字，每行一条"), onClick = { importText = ""; dialog = "import" })
            GroupRow(tr("导出记忆"), subtitle = tr("打包成 zip"), onClick = {
                account.exportData(true) { b -> app.lunaris.ui.shareBytes(context, "lunaris-memories.zip", "application/zip", b) }
            })
        }
        GroupCard {
            GroupRow(
                tr("工具执行模式"),
                icon = Icons.Outlined.FastForward,
                subtitle = when (chat.toolApproval) { "turbo" -> tr("Turbo（非高危放行）"); "auto" -> tr("自动放行"); else -> tr("手动询问") },
                onClick = { dialog = "approval" },
            )
            GroupRow(tr("默认思考强度"), icon = Icons.Outlined.Tune, subtitle = effortLabel(chat.effort), onClick = { dialog = "effort" })
        }
        SectionLabel(tr("默认模型"))
        GroupCard {
            kinds.forEach { (k, label) ->
                val d = chat.defaults[k]
                val name = chat.models.firstOrNull { it.id == d?.model }?.displayName ?: d?.model?.takeIf { it.isNotBlank() } ?: tr("自动")
                GroupRow(label, subtitle = name + (d?.source?.let { sourceName[it] }?.let { " · $it" } ?: ""), onClick = { dialog = "model:$k" })
            }
        }
    }
    val d = dialog
    when {
        d == "approval" -> ChoiceDialog(
            tr("工具执行模式"),
            listOf("ask" to tr("手动询问")) + (if (boot.allowAutoApproval) listOf("auto" to tr("自动放行"), "turbo" to tr("Turbo（非高危放行）")) else emptyList()),
            chat.toolApproval, { chatVm.setToolApproval(it); dialog = null },
        ) { dialog = null }
        d == "search" -> ChoiceDialog(tr("联网搜索"), listOf("auto" to tr("自动"), "on" to tr("始终开启"), "off" to tr("关闭")), chat.searchMode, { chatVm.setSearchMode(it); dialog = null }) { dialog = null }
        d == "effort" -> ChoiceDialog(tr("默认思考强度"), listOf("low" to tr("低"), "medium" to tr("中等"), "high" to tr("高")), chat.effort, { chatVm.setEffort(it); dialog = null }) { dialog = null }
        d != null && d.startsWith("model:") -> {
            val kind = d.removePrefix("model:")
            ChoiceDialog(
                tr("默认模型"), listOf("" to tr("自动")) + chat.models.map { it.id to it.displayName },
                chat.defaults[kind]?.takeIf { it.source == "user" }?.model.orEmpty(), { chatVm.setDefaultModel(kind, it); dialog = null },
            ) { dialog = null }
        }
        d == "import" -> AlertDialog(
            onDismissRequest = { dialog = null },
            title = { Text(tr("导入记忆")) },
            text = { Field(importText, { importText = it }, tr("每行一条，会自动去重"), Modifier.fillMaxWidth(), singleLine = false) },
            confirmButton = { TextButton({ dialog = null; chatVm.importMemories(importText) }, enabled = importText.isNotBlank()) { Text(tr("导入"), color = c.accent) } },
            dismissButton = { TextButton({ dialog = null }) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface, shape = RoundedCornerShape(28.dp),
        )
    }
}

@Composable
private fun ChoiceDialog(title: String, options: List<Pair<String, String>>, current: String, onPick: (String) -> Unit, onDismiss: () -> Unit) {
    val c = LunarisTheme.colors
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(title) },
        text = {
            Column(Modifier.heightIn(max = 460.dp).verticalScroll(rememberScrollState())) {
                options.forEach { (key, label) ->
                    Row(
                        Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).clickable { onPick(key) }.padding(vertical = 11.dp, horizontal = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(label, Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge, color = c.text)
                        if (key == current) Icon(Icons.Outlined.Check, tr("当前"), tint = c.accent)
                    }
                }
            }
        },
        confirmButton = {},
        dismissButton = { TextButton(onDismiss) { Text(tr("关闭"), color = c.text) } },
        containerColor = c.surface,
        shape = RoundedCornerShape(28.dp),
    )
}

@Composable
fun UsageScreen(session: Phase.SignedIn, vm: AccountViewModel, onBack: () -> Unit) {
    val c = LunarisTheme.colors
    ResultToast(vm)
    LaunchedEffect(Unit) { vm.load() }
    Page(tr("使用情况"), onBack) {
        val pl = app.lunaris.ui.LocalPlan.current
        val regionLabel = if (pl.usageRegion.isBlank() || pl.usageRegion == "global") tr("全球节点 · 全端通用") else tr("{0} 区域 · 全端通用", pl.usageRegion)
        val cardBorder = if (c.isDark) c.line else androidx.compose.ui.graphics.Color(0x14141413)
        Column(
            Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(14.dp))
                .background(c.surface)
                .border(1.dp, cardBorder, RoundedCornerShape(14.dp))
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
                Text(
                    pl.name.ifBlank { tr("当前配额") },
                    style = MaterialTheme.typography.titleLarge.copy(
                        fontSize = 20.sp,
                        fontWeight = androidx.compose.ui.text.font.FontWeight.SemiBold,
                    ),
                    color = c.text,
                )
                if (pl.slug.isNotBlank()) {
                    Text(
                        pl.slug.uppercase(),
                        style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.sp, fontWeight = androidx.compose.ui.text.font.FontWeight.Medium),
                        color = c.text2,
                        modifier = Modifier
                            .clip(RoundedCornerShape(6.dp))
                            .background(c.subtle)
                            .border(0.5.dp, cardBorder, RoundedCornerShape(6.dp))
                            .padding(horizontal = 7.dp, vertical = 2.dp),
                    )
                }
            }
            WindowBar(tr("5 小时配额"), pl.windows.fiveHour)
            WindowBar(tr("7 天配额（1W）"), pl.windows.sevenDay)
            Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(tr("使用区域：{0}（Web / 桌面 / 手机 / CLI）", regionLabel), style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.5.sp), color = c.text3)
                if (pl.limitsResetAt != null) {
                    Text(
                        tr("上次人工重置：{0}", whenText(pl.limitsResetAt)),
                        style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.5.sp, fontFeatureSettings = "tnum"),
                        color = c.text3,
                    )
                }
            }
        }
        val imgRows = listOf(
            Triple(tr("基础图片 · 每天"), pl.images.basic.perDay, 0), Triple(tr("基础图片 · 每 7 天"), pl.images.basic.per7d, 0),
            Triple(tr("高级图片 · 每天"), pl.images.advanced.perDay, 0), Triple(tr("高级图片 · 每 7 天"), pl.images.advanced.per7d, 0),
        ).filter { (_, q, _) -> !q.unlimited || q.unavailable }
        if (imgRows.isNotEmpty()) {
            SectionLabel(tr("图片额度"))
            GroupCard {
                imgRows.forEach { (label, q, _) ->
                    val rem = q.remaining ?: (q.limit - q.used).coerceAtLeast(0)
                    GroupRow(label, value = if (q.unavailable) tr("不含") else tr("剩余 {0} / {1} 张", rem, q.limit))
                }
            }
        }
        if (app.lunaris.ui.LocalBillingOn.current) {
            SectionLabel(tr("额外用量保护"))
            GroupCard {
                GroupRow(
                    tr("允许使用额外用量"), icon = Icons.Outlined.Bolt,
                    subtitle = tr("仅在 5 小时或 7 天窗口用完时无缝衔接，窗口内正常使用不消耗"),
                    trailing = { ClaudeSwitch(pl.extraUsage.enabled, { vm.setAllowExtraUsage(it) }) },
                )
            }
        }
    }
}

/** 套餐窗口配额：严格 3 行精简布局（标题+细徽章+剩余% / 5dp 双胶囊同色系进度条 / 单行极简时间提示），全部 tabular-nums。 */
@Composable
internal fun WindowBar(label: String, w: app.lunaris.net.PlanWindow) {
    val c = LunarisTheme.colors
    val ratio = if (w.unlimited) 0f else w.percent.toFloat().coerceIn(0f, 1f)
    val usedPct = if (w.exceeded) 100 else (ratio * 100f).toInt().coerceIn(0, 99)
    val remPct = (100 - usedPct).coerceIn(0, 100)
    val base = (w.limitAmount - w.bonusAmount).coerceAtLeast(0.0)
    val inferredBoost = if (w.bonusAmount > 0 && base > 0) kotlin.math.round((w.bonusAmount / base) * 100).toInt() else 0
    val boostPct = if (w.boostPercent > 0) w.boostPercent else inferredBoost
    val hasBoost = !w.unlimited && boostPct > 0
    val baseShare = if (hasBoost) 100f / (100f + boostPct) else 1f
    val bonusShare = if (hasBoost) 1f - baseShare else 0f
    val usedInBase = ratio.coerceAtMost(baseShare)
    val usedInBonus = (ratio - baseShare).coerceAtLeast(0f)
    val baseRemRatio = if (baseShare > 0f) ((baseShare - usedInBase) / baseShare).coerceIn(0f, 1f) else 0f
    val bonusRemRatio = if (bonusShare > 0f) ((bonusShare - usedInBonus) / bonusShare).coerceIn(0f, 1f) else 0f

    val trackBg = if (c.isDark) androidx.compose.ui.graphics.Color(0x14FFFFFF) else androidx.compose.ui.graphics.Color(0x0F141413)
    val baseFill = when {
        w.exceeded || ratio >= 0.92f -> c.danger
        ratio >= 0.78f -> c.warning
        else -> if (c.isDark) androidx.compose.ui.graphics.Color(0xFFE8E6E1) else androidx.compose.ui.graphics.Color(0xFF141413)
    }
    val boostTrack = if (c.isDark) androidx.compose.ui.graphics.Color(0x24E08A6A) else androidx.compose.ui.graphics.Color(0xFFF4EFEA)
    val boostFill = if (c.isDark) androidx.compose.ui.graphics.Color(0xB8E08A6A) else androidx.compose.ui.graphics.Color(0xFFE5A894)
    val badgeBg = if (c.isDark) androidx.compose.ui.graphics.Color(0x24E08A6A) else androidx.compose.ui.graphics.Color(0xFFF4EFEA)
    val badgeFg = if (c.isDark) androidx.compose.ui.graphics.Color(0xFFE8A890) else androidx.compose.ui.graphics.Color(0xFF9A4D33)
    val badgeBorder = if (c.isDark) androidx.compose.ui.graphics.Color(0x38E08A6A) else androidx.compose.ui.graphics.Color(0x2E9A4D33)
    val multStr = if (boostPct % 100 == 0) "${(100 + boostPct) / 100}" else "%.1f".format(java.util.Locale.US, (100 + boostPct) / 100.0)

    fun shortDate(iso: String?): String = whenText(iso).removePrefix("2026-").removePrefix("2027-")

    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        // 第 1 行：标题 + 细描边小徽章，右侧剩余百分比（tabular-nums）
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(
                    label,
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = androidx.compose.ui.text.font.FontWeight.Medium),
                    color = c.text,
                )
                if (hasBoost) {
                    Box(
                        Modifier
                            .height(20.dp)
                            .clip(RoundedCornerShape(999.dp))
                            .background(badgeBg)
                            .border(0.5.dp, badgeBorder, RoundedCornerShape(999.dp))
                            .padding(horizontal = 6.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            if (boostPct == 100) tr("2× 限时翻倍") else tr("{0}× 加成", multStr),
                            style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.sp, lineHeight = 14.sp, fontWeight = androidx.compose.ui.text.font.FontWeight.Medium),
                            color = badgeFg,
                            maxLines = 1,
                        )
                    }
                }
            }
            Text(
                if (w.unlimited) tr("不限") else if (w.exceeded) tr("剩余 0%") else tr("剩余 {0}%", remPct),
                style = MaterialTheme.typography.bodySmall.copy(
                    fontSize = 12.sp,
                    fontWeight = androidx.compose.ui.text.font.FontWeight.Medium,
                    fontFeatureSettings = "tnum",
                ),
                color = if (w.exceeded) c.danger else c.text,
            )
        }
        // 第 2 行：纤细 5dp 双胶囊进度条（无红绿硬撞）
        if (!w.unlimited) {
            Row(
                Modifier.fillMaxWidth().height(5.dp),
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Box(Modifier.weight(baseShare.coerceAtLeast(0.05f)).fillMaxHeight().clip(RoundedCornerShape(999.dp)).background(trackBg)) {
                    Box(Modifier.fillMaxHeight().fillMaxWidth(baseRemRatio).clip(RoundedCornerShape(999.dp)).background(baseFill))
                }
                if (hasBoost) {
                    Box(Modifier.weight(bonusShare.coerceAtLeast(0.05f)).fillMaxHeight().clip(RoundedCornerShape(999.dp)).background(boostTrack)) {
                        Box(Modifier.fillMaxHeight().fillMaxWidth(bonusRemRatio).clip(RoundedCornerShape(999.dp)).background(boostFill))
                    }
                }
            }
            // 第 3 行：单行极简小字（合并翻倍到期与重置时间）
            val metaParts = buildList {
                if (hasBoost && w.bonusUntil != null) {
                    add(tr("翻倍加成至 {0}", shortDate(w.bonusUntil)))
                } else if (w.exceeded) {
                    add(tr("已用完"))
                } else {
                    add(tr("已用 {0}%", usedPct))
                }
                if (w.resetAt != null) {
                    add(tr("{0} 重置", shortDate(w.resetAt)))
                } else {
                    add(tr("当前窗口满额可用"))
                }
            }
            Text(
                metaParts.joinToString(" · "),
                style = MaterialTheme.typography.labelSmall.copy(
                    fontSize = 11.5.sp,
                    fontFeatureSettings = "tnum",
                ),
                color = if (w.exceeded) c.danger else c.text3,
                maxLines = 1,
            )
        }
    }
}
