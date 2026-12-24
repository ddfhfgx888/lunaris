package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import android.content.Intent
import android.net.Uri
import android.widget.Toast
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.size
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.Mail
import androidx.compose.material.icons.outlined.Person
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import app.lunaris.net.IdentitiesInfo
import app.lunaris.net.InviteInfo
import app.lunaris.net.LunarisApi
import app.lunaris.net.userMessage
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.GroupCard
import app.lunaris.ui.components.GroupRow
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.SecondaryButton
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.launch
import org.koin.compose.koinInject

/** 登录与安全：邮箱验证、Google 绑定 / 解绑、设置或修改密码。 */
@Composable
fun SecurityScreen(onBack: () -> Unit, onPassword: (hasPassword: Boolean) -> Unit, serverUrl: (String) -> String) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var info by remember { mutableStateOf<IdentitiesInfo?>(null) }
    var failed by remember { mutableStateOf<String?>(null) }
    var verifying by remember { mutableStateOf(false) }
    var unlinking by remember { mutableStateOf(false) }
    var reload by remember { mutableIntStateOf(0) }
    fun toast(t: String) = Toast.makeText(context, t, Toast.LENGTH_SHORT).show()

    // 协程被取消（页面离开、重新加载）不算失败；已有旧数据时静默刷新，失败也不盖掉旧数据
    LaunchedEffect(reload) {
        try {
            info = api.identities(); failed = null
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Exception) {
            if (info == null) failed = e.userMessage()
        }
    }
    // 从系统浏览器绑定完 Google 回来时刷新一次（第一次进入页面不重复请求）
    var firstResume by remember { mutableStateOf(true) }
    androidx.lifecycle.compose.LifecycleResumeEffect(Unit) {
        if (firstResume) firstResume = false else reload++
        onPauseOrDispose { }
    }

    Page(tr("登录与安全"), onBack) {
        val i = info
        if (i == null) {
            if (failed == null) androidx.compose.material3.CircularProgressIndicator(Modifier.size(24.dp), color = c.text3, strokeWidth = 2.dp)
            else {
                Text(tr("加载失败：{0}", failed), color = c.danger, style = MaterialTheme.typography.bodyMedium)
                SecondaryButton(tr("重试"), { failed = null; reload++ })
            }
            return@Page
        }
        SectionLabel(tr("邮箱"))
        GroupCard {
            GroupRow(tr("邮箱"), icon = Icons.Outlined.Mail, value = i.email, subtitle = if (i.emailVerified) tr("已验证") else tr("未验证"))
            if (!i.emailVerified && i.emailEnabled) GroupRow(tr("验证邮箱"), icon = Icons.Outlined.Mail, onClick = { verifying = true })
        }
        if (!i.emailVerified) Text(
            if (i.emailEnabled) tr("验证邮箱后才能用验证码登录，也能被同邮箱的 Google 账号关联。") else tr("服务器尚未开启邮件服务，暂时不能验证邮箱。"),
            color = c.text3, style = MaterialTheme.typography.bodySmall,
        )
        if (!(i.providers["google"] == true || i.identities.any { it.provider == "google" })) {
            SectionLabel(tr("第三方登录"))
            GroupCard { GroupRow("Google", icon = Icons.Outlined.Person, subtitle = tr("未开放：管理员尚未开启")) }
        } else {
            SectionLabel(tr("第三方登录"))
            GroupCard {
                val g = i.identities.firstOrNull { it.provider == "google" }
                if (g != null) {
                    GroupRow("Google", icon = Icons.Outlined.Person, value = g.email ?: tr("已绑定"), onClick = { unlinking = true })
                } else {
                    GroupRow(tr("绑定 Google"), icon = Icons.Outlined.Person, subtitle = tr("用系统浏览器完成授权，回来后自动刷新"), onClick = {
                        scope.launch {
                            runCatching { api.linkGoogle() }
                                .onSuccess { t ->
                                    val url = serverUrl("/auth/oauth/google/start") + "?link=" + Uri.encode(t.ticket) + "&return=" + Uri.encode("/")
                                    runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url))) }
                                }
                                .onFailure { toast(it.userMessage()) }
                        }
                    })
                }
            }
        }
        SectionLabel(tr("密码"))
        GroupCard {
            GroupRow(
                if (i.hasPassword) tr("修改密码") else tr("设置密码"), icon = Icons.Outlined.Lock,
                subtitle = if (i.hasPassword) null else tr("这个账号还没有密码，设置后也能用密码登录"),
                onClick = { onPassword(i.hasPassword) },
            )
        }
        if (verifying) VerifyEmailDialog(api, i.email, onDone = { verifying = false; reload++ })
        if (unlinking) AlertDialog(
            onDismissRequest = { unlinking = false },
            title = { Text(tr("解除 Google 绑定？")) },
            text = { Text(if (!i.hasPassword && i.identities.size <= 1) tr("这是你唯一的登录方式，需要先设置密码才能解绑。") else tr("解绑后不能再用这个 Google 账号登录。")) },
            confirmButton = {
                TextButton({
                    unlinking = false
                    scope.launch {
                        runCatching { api.unlinkGoogle() }
                            .onSuccess { toast(tr("已解绑")); reload++ }
                            .onFailure { e -> toast(if ((e as? app.lunaris.net.ApiException)?.code == "auth.last_login_method") tr("请先设置密码，再解绑") else e.userMessage()) }
                    }
                }) { Text(tr("解绑"), color = c.danger) }
            },
            dismissButton = { TextButton({ unlinking = false }) { Text(tr("取消"), color = c.text2) } },
            containerColor = c.surface,
            shape = androidx.compose.foundation.shape.RoundedCornerShape(28.dp),
        )
    }
}

@Composable
private fun VerifyEmailDialog(api: LunarisApi, email: String, onDone: () -> Unit) {
    val c = LunarisTheme.colors
    val scope = rememberCoroutineScope()
    var sent by remember { mutableStateOf(false) }
    var code by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var msg by remember { mutableStateOf<String?>(null) }
    AlertDialog(
        onDismissRequest = onDone,
        title = { Text(tr("验证邮箱")) },
        text = {
            androidx.compose.foundation.layout.Column(verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                Text(if (sent) tr("验证码已发到 {0}，10 分钟内有效", email) else tr("我们会给 {0} 发一封带 6 位验证码的邮件", email), color = c.text2, style = MaterialTheme.typography.bodyMedium)
                if (sent) Field(code, { code = it.filter(Char::isDigit).take(6) }, tr("6 位验证码"), Modifier.fillMaxWidth(), keyboardType = androidx.compose.ui.text.input.KeyboardType.Number)
                msg?.let { Text(it, color = c.danger, style = MaterialTheme.typography.bodySmall) }
            }
        },
        confirmButton = {
            TextButton(
                {
                    busy = true; msg = null
                    scope.launch {
                        if (!sent) runCatching { api.sendMyEmailCode() }.onSuccess { sent = true }.onFailure { msg = it.userMessage() }
                        else runCatching { api.verifyMyEmail(code) }.onSuccess { onDone() }.onFailure { msg = it.userMessage() }
                        busy = false
                    }
                },
                enabled = !busy && (!sent || code.length == 6),
            ) { Text(if (sent) tr("验证") else tr("发送验证码")) }
        },
        dismissButton = { TextButton(onDone) { Text(tr("取消"), color = c.text2) } },
        containerColor = c.surface,
        shape = androidx.compose.foundation.shape.RoundedCornerShape(28.dp),
    )
}

/** 邀请好友：邀请码与链接（复制 / 系统分享）、规则、统计、最近邀请的人。 */
@Composable
fun InviteScreen(onBack: () -> Unit, siteBase: String) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val context = LocalContext.current
    var info by remember { mutableStateOf<InviteInfo?>(null) }
    var failed by remember { mutableStateOf<String?>(null) }
    val copy = app.lunaris.ui.chat.rememberCopier()
    LaunchedEffect(Unit) { runCatching { api.myInvite() }.onSuccess { info = it }.onFailure { failed = it.userMessage() } }
    Page(tr("邀请好友"), onBack) {
        val i = info
        if (i == null) { Text(failed ?: tr("加载中…"), color = if (failed != null) c.danger else c.text3); return@Page }
        if (!i.enabled || i.code.isNullOrBlank()) { Text(tr("邀请功能暂未开放"), color = c.text2); return@Page }
        val link = siteBase.trimEnd('/') + i.path
        GroupCard {
            GroupRow(tr("我的邀请码"), value = i.code, onClick = { copy(i.code) })
            GroupRow(tr("邀请链接"), subtitle = link, onClick = { copy(link) })
        }
        PrimaryButton(tr("分享邀请链接"), {
            val send = Intent(Intent.ACTION_SEND).apply { type = "text/plain"; putExtra(Intent.EXTRA_TEXT, tr("邀请你加入：{0}（邀请码 {1}）", link, i.code)) }
            runCatching { context.startActivity(Intent.createChooser(send, tr("分享邀请链接"))) }
        }, Modifier.fillMaxWidth())
        val sym = i.currency.let { if (it == "CNY") "¥" else "" }
        val r = i.rules
        SectionLabel(tr("规则"))
        Text(
            buildString {
                if (r.inviteeAmount > 0) append(tr("好友注册即得 {0}{1}。", sym, money(r.inviteeAmount)))
                if (r.inviterAmount > 0) append(tr("好友{0}后你得 {1}{2}", if (r.inviterTrigger == "first_paid") tr("首次付费") else tr("首次使用"), sym, money(r.inviterAmount)))
                if (r.inviterAmount > 0 && r.delayHours > 0) append(tr("（{0} 小时后发放）", r.delayHours))
                if (r.inviterAmount > 0 && r.inviterMaxRewards > 0) append(tr("，每人最多 {0} 次。", r.inviterMaxRewards))
                if (isEmpty()) append(tr("暂无奖励规则。"))
            },
            color = c.text2, style = MaterialTheme.typography.bodyMedium,
        )
        SectionLabel(tr("数据"))
        GroupCard {
            GroupRow(tr("已注册"), value = "${i.stats.registered}")
            GroupRow(tr("已使用"), value = "${i.stats.used}")
            if (app.lunaris.ui.LocalBillingOn.current) {
            GroupRow(tr("已付费"), value = "${i.stats.paid}")
            GroupRow(tr("待发放奖励"), value = "${i.stats.pendingRewards}")
            GroupRow(tr("已获得奖励"), value = "$sym${money(i.stats.rewardAmount)}")
            }
        }
        if (i.invitees.isNotEmpty()) {
            SectionLabel(tr("最近邀请"))
            GroupCard {
                i.invitees.forEach { v ->
                    GroupRow(v.email, subtitle = v.registeredAt.take(10), value = if (v.paid) tr("已付费") else if (v.used) tr("已使用") else tr("已注册"))
                }
            }
        }
    }
}

private fun money(d: Double): String = if (d % 1.0 == 0.0) d.toLong().toString() else "%.2f".format(d)
