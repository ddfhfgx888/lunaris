package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.clickable
import app.lunaris.ui.components.SecondaryButton
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import app.lunaris.net.Bootstrap
import app.lunaris.ui.components.Backdrop
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.displayFont
import app.lunaris.ui.theme.Space

/** 登录前的页面骨架：大标题居中，表单直接铺在底色上（参照 ChatGPT / Claude 的登录页）。 */
@Composable
private fun AuthFrame(title: String, subtitle: String?, content: @Composable () -> Unit) {
    val c = LunarisTheme.colors
    Backdrop(Modifier.fillMaxSize()) {
        Column(
            Modifier
                .fillMaxSize()
                .safeDrawingPadding()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = Space.s6, vertical = Space.s6),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.Center,
        ) {
            Text(title, style = MaterialTheme.typography.displaySmall.copy(fontFamily = displayFont(title)), color = c.text, textAlign = TextAlign.Center)
            if (subtitle != null) {
                Spacer(Modifier.height(Space.s2))
                Text(subtitle, style = MaterialTheme.typography.bodyMedium, color = c.text2, textAlign = TextAlign.Center)
            }
            Spacer(Modifier.height(Space.s8))
            Column(
                Modifier.widthIn(max = 420.dp).fillMaxWidth(),
                verticalArrangement = Arrangement.spacedBy(Space.s3),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) { content() }
        }
    }
}

@Composable
private fun TextAction(text: String, onClick: () -> Unit) {
    Text(
        text,
        style = MaterialTheme.typography.labelMedium,
        color = LunarisTheme.colors.text,
        modifier = Modifier.clip(CircleShape).clickable(onClick = onClick).padding(horizontal = Space.s4, vertical = Space.s3),
    )
}

@Composable
fun ServerScreen(error: String?, busy: Boolean, onConnect: (String) -> Unit, failedUrl: String? = null) {
    var url by rememberSaveable { mutableStateOf(failedUrl ?: app.lunaris.BuildConfig.DEFAULT_SERVER) }
    AuthFrame(tr("连接服务器"), tr("填写管理员提供的服务器地址")) {
        Field(url, { url = it }, tr("例如 chat.example.com"), Modifier.fillMaxWidth(), keyboardType = KeyboardType.Uri)
        if (error != null) Text(error, color = LunarisTheme.colors.danger, style = MaterialTheme.typography.bodyMedium)
        PrimaryButton(tr("连接"), { onConnect(url) }, Modifier.fillMaxWidth(), enabled = url.isNotBlank(), loading = busy)
    }
}

private enum class AuthMode { Login, Code, Register, Forgot }
private enum class AuthStep { Email, Challenge }

@Composable
fun AuthScreen(
    boot: Bootstrap,
    notice: String?,
    error: String?,
    busy: Boolean,
    onLogin: (String, String, String?) -> Unit,
    onRegister: (String, String, String?, String?, String?) -> Unit,
    onCodeLogin: (String, String) -> Unit,
    onSendCode: (String, String, String?, (String?) -> Unit) -> Unit,
    onReset: (String, String, String, (String?) -> Unit) -> Unit,
    onGoogle: (String) -> Unit,
    widgetUrl: String,
    onChangeServer: () -> Unit,
    onClearError: () -> Unit = {},
    inviteCode: String? = null,
    onCancelAdd: (() -> Unit)? = null,
    totpRequired: Boolean = false,
    onSubmitTotp: (String) -> Unit = {},
    onCancelTotp: () -> Unit = {},
) {
    val c = LunarisTheme.colors
    val canRegister = boot.registration != "closed"
    var step by rememberSaveable { mutableStateOf(if (boot.needsSetup || !inviteCode.isNullOrBlank()) AuthStep.Challenge else AuthStep.Email) }
    var mode by rememberSaveable { mutableStateOf(if (boot.needsSetup) AuthMode.Register else AuthMode.Login) }
    var email by rememberSaveable { mutableStateOf("") }
    var password by rememberSaveable { mutableStateOf("") }
    var invite by rememberSaveable { mutableStateOf("") }
    var code by rememberSaveable { mutableStateOf("") }
    var local by remember { mutableStateOf<String?>(null) }       // 本页自己的提示（发送成功 / 失败 / 重置成功）
    var localIsError by remember { mutableStateOf(false) }
    var cooldown by remember { mutableIntStateOf(0) }
    var sending by remember { mutableStateOf(false) }
    var gate by remember { mutableStateOf<((String) -> Unit)?>(null) }
    androidx.compose.runtime.LaunchedEffect(inviteCode) { if (!inviteCode.isNullOrBlank()) { invite = inviteCode; if (canRegister) { mode = AuthMode.Register; step = AuthStep.Challenge } } }
    androidx.compose.runtime.LaunchedEffect(cooldown) { if (cooldown > 0) { kotlinx.coroutines.delay(1000); cooldown-- } }

    fun withToken(action: (String?) -> Unit) { if (boot.turnstile.enabled) gate = { t -> action(t) } else action(null) }
    fun switchTo(m: AuthMode) { onClearError(); mode = m; step = AuthStep.Challenge; local = null; code = ""; if (m != AuthMode.Forgot) password = "" }
    androidx.activity.compose.BackHandler(enabled = !boot.needsSetup && (step == AuthStep.Challenge || mode != AuthMode.Login)) {
        if (mode != AuthMode.Login) switchTo(AuthMode.Login) else { step = AuthStep.Email; onClearError(); local = null }
    }
    fun sendCode(purpose: String, protectedByTurnstile: Boolean) {
        val go = { t: String? ->
            sending = true; local = null
            onSendCode(email, purpose, t) { err ->
                sending = false
                if (err == null) { cooldown = 60; local = tr("验证码已发送，请查收邮件（10 分钟内有效）"); localIsError = false } else { local = err; localIsError = true }
            }
        }
        if (protectedByTurnstile) withToken(go) else go(null)
    }

    val register = mode == AuthMode.Register
    val needRegCode = register && boot.requireEmailVerification
    val subtitle = when {
        boot.needsSetup -> tr("首个注册的账号将成为平台管理员")
        register && boot.registration == "approval" -> tr("注册后需要管理员审核")
        register && boot.registration == "invite_only" -> tr("目前仅限受邀注册，请填写邀请码")
        mode == AuthMode.Forgot -> tr("用邮箱验证码重置密码")
        else -> null
    }
    val codeRow: @Composable (String) -> Unit = { purpose ->
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.s2), verticalAlignment = Alignment.CenterVertically) {
            Field(code, { code = it.filter(Char::isDigit).take(6) }, tr("6 位验证码"), Modifier.weight(1f), keyboardType = KeyboardType.Number)
            SecondaryButton(if (cooldown > 0) tr("{0} 秒", cooldown) else tr("获取验证码"), { sendCode(purpose, true) }, enabled = email.contains("@") && cooldown == 0 && !sending)
        }
    }
    AuthFrame(boot.brand.name, subtitle ?: if (step == AuthStep.Email) tr("输入邮箱以继续") else null) {
        if (step == AuthStep.Email) {
            Field(email, { email = it }, tr("邮箱"), Modifier.fillMaxWidth(), keyboardType = KeyboardType.Email)
            if (notice != null) Text(notice, color = c.text2, style = MaterialTheme.typography.bodyMedium)
            if (local != null) Text(local!!, color = if (localIsError) c.danger else c.text2, style = MaterialTheme.typography.bodyMedium, textAlign = TextAlign.Center)
            if (error != null) Text(error, color = c.danger, style = MaterialTheme.typography.bodyMedium)
            PrimaryButton(tr("继续"), {
                onClearError(); local = null
                step = AuthStep.Challenge
            }, Modifier.fillMaxWidth(), enabled = email.trim().contains("@"), loading = busy)
            if (boot.oauth.google.enabled) SecondaryButton(tr("使用 {0} 登录", "Google"), { onGoogle("google") }, Modifier.fillMaxWidth())
            if (boot.oauth.github.enabled) SecondaryButton(tr("使用 {0} 登录", "GitHub"), { onGoogle("github") }, Modifier.fillMaxWidth())
            if (boot.oauth.wechat.enabled) SecondaryButton(tr("使用 {0} 登录", "WeChat"), { onGoogle("wechat") }, Modifier.fillMaxWidth())
            if (boot.oauth.qq.enabled) SecondaryButton(tr("使用 {0} 登录", "QQ"), { onGoogle("qq") }, Modifier.fillMaxWidth())
        } else {
            Row(
                Modifier.fillMaxWidth().clip(androidx.compose.foundation.shape.RoundedCornerShape(14.dp)).background(c.surface).padding(horizontal = Space.s3, vertical = Space.s2),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(email, style = MaterialTheme.typography.bodyMedium, color = c.text, modifier = Modifier.weight(1f))
                if (!boot.needsSetup) {
                    Text(tr("更改"), style = MaterialTheme.typography.labelMedium, color = c.accent, modifier = Modifier.clickable { step = AuthStep.Email; onClearError(); local = null }.padding(Space.s1))
                }
            }
            if (boot.needsSetup) Field(email, { email = it }, tr("邮箱"), Modifier.fillMaxWidth(), keyboardType = KeyboardType.Email)
            when (mode) {
                AuthMode.Code -> codeRow("login")
                AuthMode.Forgot -> {
                    codeRow("reset")
                    Field(password, { password = it }, tr("新密码（至少 8 位）"), Modifier.fillMaxWidth(), password = true)
                }
                else -> Field(password, { password = it }, if (register) tr("密码（至少 8 位）") else tr("密码"), Modifier.fillMaxWidth(), password = true)
            }
            if (needRegCode) codeRow("register")
            val reduceMotion = app.lunaris.ui.components.LocalReduceMotion.current
            AnimatedVisibility(
                visible = register,
                enter = if (reduceMotion) androidx.compose.animation.fadeIn(androidx.compose.animation.core.tween(120)) else androidx.compose.animation.expandVertically(androidx.compose.animation.core.tween(app.lunaris.ui.theme.Motion.durNormal, easing = app.lunaris.ui.theme.Motion.easeOut)) + androidx.compose.animation.fadeIn(androidx.compose.animation.core.tween(app.lunaris.ui.theme.Motion.durFast)),
                exit = if (reduceMotion) androidx.compose.animation.fadeOut(androidx.compose.animation.core.tween(100)) else androidx.compose.animation.shrinkVertically(androidx.compose.animation.core.tween(app.lunaris.ui.theme.Motion.durFast, easing = app.lunaris.ui.theme.Motion.easeOut)) + androidx.compose.animation.fadeOut(androidx.compose.animation.core.tween(app.lunaris.ui.theme.Motion.durFast)),
            ) {
                Field(invite, { invite = it }, if (boot.registration == "invite_only") tr("邀请码（必填）") else tr("邀请码（可选）"), Modifier.fillMaxWidth())
            }
            if (notice != null) Text(notice, color = c.text2, style = MaterialTheme.typography.bodyMedium)
            if (local != null) Text(local!!, color = if (localIsError) c.danger else c.text2, style = MaterialTheme.typography.bodyMedium, textAlign = TextAlign.Center)
            if (error != null) Text(error, color = c.danger, style = MaterialTheme.typography.bodyMedium)
            val enabled = when (mode) {
                AuthMode.Code -> email.isNotBlank() && code.length == 6
                AuthMode.Forgot -> email.isNotBlank() && code.length == 6 && password.length >= 8
                AuthMode.Register -> email.isNotBlank() && password.isNotEmpty() && (!needRegCode || code.length == 6) && (boot.registration != "invite_only" || invite.isNotBlank())
                else -> email.isNotBlank() && password.isNotEmpty()
            }
            PrimaryButton(
                when (mode) { AuthMode.Register -> tr("注册"); AuthMode.Forgot -> tr("重置密码"); else -> tr("登录") },
                {
                    when (mode) {
                        AuthMode.Login -> withToken { t -> onLogin(email, password, t) }
                        AuthMode.Code -> onCodeLogin(email, code)
                        AuthMode.Register -> withToken { t -> onRegister(email, password, invite, if (needRegCode) code else null, t) }
                        AuthMode.Forgot -> onReset(email, code, password) { err ->
                            if (err == null) { switchTo(AuthMode.Login); local = tr("密码已重置，所有设备已退出登录，请用新密码登录"); localIsError = false } else { local = err; localIsError = true }
                        }
                    }
                },
                Modifier.fillMaxWidth(), enabled = enabled, loading = busy,
            )
            if (mode == AuthMode.Login || mode == AuthMode.Code) {
                if (boot.emailEnabled) TextAction(if (mode == AuthMode.Login) tr("用邮箱验证码登录") else tr("用密码登录")) { switchTo(if (mode == AuthMode.Login) AuthMode.Code else AuthMode.Login) }
            }
            if (mode == AuthMode.Register || mode == AuthMode.Forgot) TextAction(tr("已有账号？登录")) { switchTo(AuthMode.Login) }
            else if (canRegister) TextAction(tr("没有账号？注册")) { switchTo(AuthMode.Register) }
            if (mode == AuthMode.Login) {
                if (boot.passwordResetEnabled) TextAction(tr("忘记密码？")) { switchTo(AuthMode.Forgot) }
                else Text(tr("忘记密码？请联系管理员重置"), style = MaterialTheme.typography.bodySmall, color = c.text3, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth())
            }
        }
        val links = androidx.compose.ui.platform.LocalUriHandler.current
        val root = widgetUrl.substringBefore("/api/v1/")
        androidx.compose.foundation.layout.Row {
            TextAction(tr("用户协议")) { runCatching { links.openUri("$root/terms/") } }
            TextAction(tr("隐私政策")) { runCatching { links.openUri("$root/privacy/") } }
            TextAction(tr("帮助")) { runCatching { links.openUri(boot.brand.helpUrl?.takeIf { it.startsWith("https://") } ?: "$root/help/") } }
        }
        if (onCancelAdd != null) TextAction(tr("取消，回到原来的账号"), onCancelAdd) else TextAction(tr("更换服务器"), onChangeServer)
    }
    gate?.let { g -> TurnstileDialog(widgetUrl, onToken = { t -> gate = null; g(t) }, onDismiss = { gate = null }) }
    if (totpRequired) {
        var totp by remember { mutableStateOf("") }
        androidx.compose.ui.window.Dialog(onDismissRequest = onCancelTotp) {
            Column(
                Modifier.clip(androidx.compose.foundation.shape.RoundedCornerShape(20.dp)).background(LunarisTheme.colors.surface).padding(Space.s4),
                verticalArrangement = Arrangement.spacedBy(Space.s3),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Text(tr("两步验证"), style = MaterialTheme.typography.titleMedium, color = c.text)
                Text(tr("请输入身份验证器中的 6 位动态验证码，或一次性备用恢复码"), style = MaterialTheme.typography.bodySmall, color = c.text2, textAlign = TextAlign.Center)
                Field(totp, { totp = it.take(16) }, tr("6 位验证码或备用码"), Modifier.fillMaxWidth())
                if (error != null) Text(error, color = c.danger, style = MaterialTheme.typography.bodySmall, textAlign = TextAlign.Center)
                PrimaryButton(tr("验证并登录"), { onSubmitTotp(totp) }, Modifier.fillMaxWidth(), enabled = totp.trim().length >= 6, loading = busy)
                TextAction(tr("取消"), onCancelTotp)
            }
        }
    }
}

/** 人机校验对话框（兼容 Turnstile / 腾讯云 / 阿里云弹出式验证码）：限制来源白名单、禁止本地文件访问并及时销毁 WebView。 */
@Composable
private fun TurnstileDialog(widgetUrl: String, onToken: (String) -> Unit, onDismiss: () -> Unit) {
    val latest by androidx.compose.runtime.rememberUpdatedState(onToken)
    val allowedHost = remember(widgetUrl) { runCatching { android.net.Uri.parse(widgetUrl).host.orEmpty() }.getOrDefault("") }
    androidx.compose.ui.window.Dialog(onDismissRequest = onDismiss) {
        Column(
            Modifier.clip(androidx.compose.foundation.shape.RoundedCornerShape(20.dp)).background(LunarisTheme.colors.surface).padding(Space.s4),
            verticalArrangement = Arrangement.spacedBy(Space.s2), horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Text(tr("正在进行安全验证"), style = MaterialTheme.typography.titleMedium, color = LunarisTheme.colors.text)
            androidx.compose.ui.viewinterop.AndroidView(
                factory = { ctx ->
                    android.webkit.WebView(ctx).apply {
                        layoutParams = android.view.ViewGroup.LayoutParams(
                            android.view.ViewGroup.LayoutParams.MATCH_PARENT,
                            android.view.ViewGroup.LayoutParams.MATCH_PARENT,
                        )
                        settings.javaScriptEnabled = true
                        settings.domStorageEnabled = true
                        settings.allowFileAccess = false
                        settings.allowContentAccess = false
                        @Suppress("DEPRECATION")
                        settings.allowFileAccessFromFileURLs = false
                        @Suppress("DEPRECATION")
                        settings.allowUniversalAccessFromFileURLs = false
                        setBackgroundColor(android.graphics.Color.WHITE)
                        val main = android.os.Handler(android.os.Looper.getMainLooper())
                        webViewClient = object : android.webkit.WebViewClient() {
                            override fun shouldOverrideUrlLoading(view: android.webkit.WebView, req: android.webkit.WebResourceRequest): Boolean {
                                val u = req.url
                                if (u.scheme == "lunaris" && u.host == "turnstile") {
                                    val frag = u.fragment.orEmpty()
                                    val tok = frag.substringAfter("token=", "").substringBefore("&")
                                    if (tok.isNotBlank()) main.post { latest(android.net.Uri.decode(tok)) }
                                    return true
                                }
                                val host = u.host.orEmpty().lowercase()
                                val trusted = u.scheme.equals("https", true) && (
                                    host == allowedHost.lowercase() ||
                                        host.endsWith(".cloudflare.com") ||
                                        host.endsWith(".qq.com") ||
                                        host.endsWith(".captcha.qcloud.com") ||
                                        host.endsWith(".alicdn.com") ||
                                        host.endsWith(".aliyuncs.com") ||
                                        host.endsWith(".hcaptcha.com") ||
                                        host.endsWith(".google.com") ||
                                        host.endsWith(".gstatic.com")
                                )
                                return !trusted
                            }
                        }
                        addJavascriptInterface(object {
                            @android.webkit.JavascriptInterface
                            fun onTurnstileToken(token: String) { main.post { latest(token) } }
                        }, "LunarisBridge")
                        loadUrl(widgetUrl)
                    }
                },
                onRelease = {
                    runCatching { it.stopLoading() }
                    runCatching { it.destroy() }
                },
                modifier = Modifier.fillMaxWidth().height(380.dp),
            )
            TextAction(tr("取消"), onDismiss)
        }
    }
}

/** 修改密码：旧密码、新密码、确认；强制改密（管理员重置后）时没有返回键，只能改完或退出登录。 */
@Composable
fun ChangePasswordScreen(
    forced: Boolean,
    setMode: Boolean = false,
    onSubmit: (String, String, (String?) -> Unit) -> Unit,
    onDone: () -> Unit,
    onBack: () -> Unit,
    onLogout: (() -> Unit)? = null,
) {
    val c = LunarisTheme.colors
    val context = androidx.compose.ui.platform.LocalContext.current
    var old by rememberSaveable { mutableStateOf("") }
    var new by rememberSaveable { mutableStateOf("") }
    var again by rememberSaveable { mutableStateOf("") }
    var show by rememberSaveable { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val mismatch = again.isNotEmpty() && new != again
    val valid = (setMode || old.isNotEmpty()) && new.length in 8..128 && new == again && (setMode || new != old)
    Page(
        if (forced) tr("请设置新密码") else if (setMode) tr("设置密码") else tr("修改密码"),
        onBack = onBack,
        action = if (forced && onLogout != null) ({ androidx.compose.material3.TextButton(onLogout) { Text(tr("退出登录"), color = c.text2) } }) else null,
        showBack = !forced,
    ) {
        if (forced) Text(tr("管理员重置了你的密码，需要先设置一个新密码才能继续使用。旧密码一栏填管理员给你的临时密码。"), color = c.text2, style = MaterialTheme.typography.bodyMedium)
        if (!setMode) Field(old, { old = it }, if (forced) tr("临时密码") else tr("旧密码"), Modifier.fillMaxWidth(), password = !show)
        Field(new, { new = it }, tr("新密码（至少 8 位）"), Modifier.fillMaxWidth(), password = !show)
        Field(again, { again = it }, tr("再输入一次新密码"), Modifier.fillMaxWidth(), password = !show)
        androidx.compose.material3.TextButton({ show = !show }) { Text(if (show) tr("隐藏密码") else tr("显示密码"), color = c.text2) }
        if (mismatch) Text(tr("两次输入的新密码不一致"), color = c.danger, style = MaterialTheme.typography.bodySmall)
        else if (new.isNotEmpty() && new.length < 8) Text(tr("新密码至少 8 位"), color = c.danger, style = MaterialTheme.typography.bodySmall)
        else if (!setMode && new.isNotEmpty() && new == old) Text(tr("新密码不能和旧密码相同"), color = c.danger, style = MaterialTheme.typography.bodySmall)
        error?.let { Text(it, color = c.danger, style = MaterialTheme.typography.bodyMedium) }
        PrimaryButton(tr("确认修改"), {
            busy = true; error = null
            onSubmit(old, new) { err ->
                busy = false
                if (err != null) error = err
                else { android.widget.Toast.makeText(context, tr("密码已修改，其他设备已退出登录"), android.widget.Toast.LENGTH_LONG).show(); onDone() }
            }
        }, Modifier.fillMaxWidth(), enabled = valid, loading = busy)
    }
}
