package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.compose.LifecycleResumeEffect
import app.lunaris.data.awaitingPay
import app.lunaris.data.cancelPayOrder
import app.lunaris.data.unpaid
import app.lunaris.net.LunarisApi
import app.lunaris.net.PayOrder
import app.lunaris.net.StoreItem
import app.lunaris.net.StoreResp
import app.lunaris.net.userMessage
import app.lunaris.ui.components.GroupCard
import app.lunaris.ui.components.GroupRow
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.SecondaryButton
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.koin.compose.koinInject

private val methodNames = mapOf("alipay" to tr("支付宝"), "wxpay" to tr("微信支付"))
private val kindNames = mapOf("plan_subscription" to tr("套餐订阅"), "credits_pack" to tr("额外用量积分包"), "reset_card" to tr("用量重置卡"))

/**
 * 购买套餐 / 额外用量 / 重置卡（§71）：价目与须知只显示服务端给的内容；点商品后选支付宝或微信，
 * 拉起对应 App（没装就退回系统浏览器打开支付页），回到前台后每 2 秒查一次订单，到账后刷新套餐与余额。
 */
@Composable
fun StoreScreen(onBack: () -> Unit, onPaid: () -> Unit) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var store by remember { mutableStateOf<StoreResp?>(null) }
    var failed by remember { mutableStateOf<String?>(null) }
    var picked by remember { mutableStateOf<StoreItem?>(null) }
    var order by remember { mutableStateOf<PayOrder?>(null) }
    var waiting by remember { mutableStateOf<PayOrder?>(null) } // 离开付款页但还没付完的订单，继续查
    var busy by remember { mutableStateOf(false) }
    var msg by remember { mutableStateOf<String?>(null) }
    var resumed by remember { mutableStateOf(0) }

    LaunchedEffect(Unit) { runCatching { api.store() }.onSuccess { store = it }.onFailure { failed = it.userMessage() } }
    LifecycleResumeEffect(Unit) { resumed++; onPauseOrDispose { } }

    // 打开商店或回到前台时，找回还没付完的订单；离开期间已经到账的，刷新套餐与余额
    LaunchedEffect(resumed) {
        runCatching { api.payOrders() }.onSuccess { list ->
            if (order == null) waiting = list.unpaid()
            if (list.firstOrNull()?.status == "paid") onPaid()
        }
    }

    // 有待支付订单时，每 2 秒查一次（回到前台后立即查）；到账、关闭或过期就停。人工核对中的订单只在回到前台时查
    val watched = (order ?: waiting)?.takeIf { it.status == "pending" || it.underReview }?.id
    LaunchedEffect(watched, resumed) {
        val id = watched ?: return@LaunchedEffect
        while (true) {
            val n = runCatching { api.payOrder(id) }.getOrNull()
            if (n != null && !n.awaitingPay) {
                msg = null
                if (order?.id == id || n.status == "paid" || n.underReview) order = n
                waiting = null
                if (n.status == "paid") onPaid()
                break
            }
            delay(2000)
        }
    }

    fun open(o: PayOrder) {
        val scheme = o.urlscheme?.takeIf { it.isNotBlank() }
        val http = o.payUrl?.takeIf { it.startsWith("https://") || it.startsWith("http://") }
        fun browse() = http?.let { runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(it))) } } ?: run { msg = tr("没有可用的支付链接") }
        if (scheme != null && (scheme.startsWith("alipays://") || scheme.startsWith("weixin://") || scheme.startsWith("alipay://"))) {
            try { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(scheme))) }
            catch (_: ActivityNotFoundException) { msg = tr("没有安装对应的支付 App，改用浏览器打开"); browse() }
        } else browse()
    }

    fun buy(item: StoreItem, method: String) {
        busy = true; msg = null
        scope.launch {
            runCatching { api.createOrder(item.id, method) }
                .onSuccess { o -> order = o; picked = null; open(o) }
                .onFailure { msg = payError(it) }
            busy = false
        }
    }

    val handleBack = {
        when {
            order != null -> { waiting = order?.takeIf { it.awaitingPay }; order = null; msg = null }
            picked != null -> { picked = null; msg = null }
            else -> onBack()
        }
    }
    Page(tr("购买"), handleBack) {
        val o = order
        if (o != null) {
            OrderPane(o, onReopen = { open(o) }, onCancel = {
                if (!busy) {
                    busy = true; msg = null
                    scope.launch {
                        val r = cancelPayOrder(o, { api.cancelOrder(o.id) }, { api.payOrder(o.id) })
                        order = r.order; waiting = null
                        msg = r.error?.let { tr("取消没有成功：{0}", it.userMessage()) }
                        if (r.order?.status == "paid") onPaid()
                        busy = false
                    }
                }
            }, onDone = { order = null })
            msg?.let { Text(it, color = c.danger, style = MaterialTheme.typography.bodyMedium) }
            return@Page
        }
        val s = store
        if (s == null) { Text(failed ?: tr("加载中…"), color = if (failed != null) c.danger else c.text3); return@Page }
        if (!s.available) {
            Text(tr("暂时不能在线购买"), color = c.text, style = MaterialTheme.typography.titleMedium)
            Text(if (s.items.isEmpty()) tr("管理员还没有上架商品。") else tr("管理员还没有开通在线支付。"), color = c.text2, style = MaterialTheme.typography.bodyMedium)
            if (s.notice.n().isNotBlank()) Text(s.notice.n(), color = c.text3, style = MaterialTheme.typography.bodySmall)
            return@Page
        }
        val p = picked
        if (p != null) {
            SectionLabel(tr("确认商品"))
            GroupCard {
                GroupRow(p.name, subtitle = listOf(p.effect, p.description).filter { it.isNotBlank() }.joinToString("\n").ifBlank { null }, value = "¥" + p.pay.removePrefix("¥"))
            }
            SectionLabel(tr("选择支付方式"))
            s.methods.filter { it in methodNames }.forEach { m ->
                PrimaryButton(tr("用{0}支付 ¥", methodNames[m]) + p.pay.removePrefix("¥"), { buy(p, m) }, Modifier.fillMaxWidth(), loading = busy)
            }
            SecondaryButton(tr("返回"), { picked = null; msg = null }, Modifier.fillMaxWidth())
            msg?.let { Text(it, color = c.danger, style = MaterialTheme.typography.bodyMedium) }
            if (s.notice.n().isNotBlank()) Text(s.notice.n(), color = c.text3, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = Space.s2))
            return@Page
        }
        waiting?.let { w ->
            SectionLabel(tr("还没付款的订单"))
            GroupCard { GroupRow(w.itemName, subtitle = tr("点这里继续付款或取消"), value = "¥" + w.amount.removePrefix("¥"), onClick = { order = w; waiting = null; msg = null }) }
        }
        s.items.groupBy { it.kind }.forEach { (kind, list) ->
            SectionLabel(kindNames[kind] ?: tr("其它"))
            GroupCard {
                list.forEach { it0 ->
                    val unavailable = it0.limitReached || it0.soldOut
                    GroupRow(
                        it0.name,
                        subtitle = listOf(
                            it0.effect.takeIf { e -> e.isNotBlank() },
                            if (it0.firstOrder) tr("首单优惠") else null,
                            if (it0.limitReached) tr("已达限购") else if (it0.soldOut) tr("已售罄") else null,
                        ).filterNotNull().joinToString(" · ").ifBlank { null },
                        value = "¥" + it0.pay.removePrefix("¥"),
                        onClick = if (unavailable) null else ({ picked = it0; msg = null }),
                    )
                }
            }
        }
        if (s.notice.n().isNotBlank()) {
            SectionLabel(tr("购买须知"))
            Text(s.notice.n(), color = c.text2, style = MaterialTheme.typography.bodySmall)
        }
    }
}

@Composable
private fun OrderPane(o: PayOrder, onReopen: () -> Unit, onCancel: () -> Unit, onDone: () -> Unit) {
    val c = LunarisTheme.colors
    Column(verticalArrangement = Arrangement.spacedBy(Space.s3)) {
        if (o.underReview) {
            Text(tr("付款正在核对"), style = MaterialTheme.typography.titleLarge, color = c.text)
            Text(tr("管理员正在核对这笔付款，请不要再次付款。稍后回到这里可以查看结果。"), color = c.text2, style = MaterialTheme.typography.bodyMedium)
            PrimaryButton(tr("知道了"), onDone, Modifier.fillMaxWidth())
        } else when (o.status) {
            "paid" -> {
                Text(tr("支付成功"), style = MaterialTheme.typography.titleLarge, color = c.text)
                Text(tr("{0} 已到账，套餐和余额已刷新。", o.itemName), color = c.text2, style = MaterialTheme.typography.bodyMedium)
                PrimaryButton(tr("完成"), onDone, Modifier.fillMaxWidth())
            }
            "pending" -> {
                Text(tr("等待支付"), style = MaterialTheme.typography.titleLarge, color = c.text)
                Text("${o.itemName}  ¥${o.amount.removePrefix("¥")}", color = c.text2, style = MaterialTheme.typography.bodyMedium)
                Text(tr("在支付 App 里付完款回到这里，会自动确认到账。"), color = c.text3, style = MaterialTheme.typography.bodySmall)
                PrimaryButton(tr("重新打开支付页"), onReopen, Modifier.fillMaxWidth())
                SecondaryButton(tr("取消订单"), onCancel, Modifier.fillMaxWidth())
            }
            else -> {
                Text(if (o.status == "failed") tr("已收款，发放未完成") else tr("订单已关闭"), style = MaterialTheme.typography.titleLarge, color = c.text)
                Text(o.message ?: if (o.status == "closed") tr("订单已过期或被取消，没有扣款。") else tr("请联系管理员处理。"), color = c.text2, style = MaterialTheme.typography.bodyMedium)
                PrimaryButton(tr("返回"), onDone, Modifier.fillMaxWidth())
            }
        }
        if (o.outTradeNo.isNotBlank()) Text(tr("订单号 {0}", o.outTradeNo), color = c.text3, style = MaterialTheme.typography.bodySmall)
    }
}

private fun payError(e: Throwable): String = when ((e as? app.lunaris.net.ApiException)?.code) {
    "pay.limit_reached" -> tr("这个商品已达限购")
    "pay.sold_out" -> tr("已售罄")
    "pay.too_many_pending" -> tr("还有未支付的订单，请先完成或取消")
    "pay.too_many" -> tr("下单太频繁，请稍后再试")
    "pay.reset_limit" -> tr("重置卡 7 天内购买次数已达上限")
    "pay.unavailable", "pay.gateway_error" -> tr("支付暂时不可用，请稍后再试")
    else -> e.userMessage()
}

/** 服务端的购买须知里换行可能被存成 HTML 实体。 */
private fun String.n(): String = replace("&#10;", "\n")
