package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import android.widget.Toast
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.History
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import androidx.compose.ui.platform.LocalContext
import app.lunaris.net.LunarisApi
import app.lunaris.net.Reflection
import app.lunaris.net.userMessage
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.ConfirmDelete
import app.lunaris.ui.components.PendingDelete
import app.lunaris.ui.components.SecondaryButton
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import com.mikepenz.markdown.m3.Markdown
import kotlinx.coroutines.launch
import org.koin.compose.koinInject

/** 回顾：让模型根据近 7 / 30 天的对话写一篇回顾（耗时较长、按所选模型扣积分），历史回顾可展开和删除。 */
@Composable
fun ReflectScreen(onBack: () -> Unit) {
    val api: LunarisApi = koinInject()
    val c = LunarisTheme.colors
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var items by remember { mutableStateOf<List<Reflection>?>(null) }
    var busy by remember { mutableStateOf<String?>(null) }
    var open by remember { mutableStateOf<String?>(null) }
    var pending by remember { mutableStateOf<PendingDelete?>(null) }
    ConfirmDelete(pending) { pending = null }
    fun toast(t: String) = Toast.makeText(context, t, Toast.LENGTH_SHORT).show()
    LaunchedEffect(Unit) { items = runCatching { api.reflections() }.getOrElse { toast(it.userMessage()); emptyList() } }

    fun generate(period: String) {
        busy = period
        scope.launch {
            runCatching { api.reflect(period) }
                .onSuccess { r -> items = listOf(r) + items.orEmpty(); open = r.id }
                .onFailure { toast(it.userMessage()) }
            busy = null
        }
    }

    Page(tr("回顾"), onBack) {
        Text(tr("根据你近期的对话，让模型写一篇回顾。会调用所选模型，可能要等几十秒。"), style = MaterialTheme.typography.bodyMedium, color = c.text2)
        PrimaryButton(tr("生成本周回顾"), { generate("week") }, Modifier.fillMaxWidth(), enabled = busy == null, loading = busy == "week")
        SecondaryButton(tr("生成本月回顾"), { generate("month") }, Modifier.fillMaxWidth(), enabled = busy == null, loading = busy == "month")
        val list = items
        val reduce = app.lunaris.ui.components.LocalReduceMotion.current
        if (list == null) Hint(tr("正在加载…"))
        else if (list.isEmpty()) EmptyPane(Icons.Outlined.History, tr("还没有回顾"), tr("生成后会保存在这里。")) {}
        list?.forEach { r ->
            val isOpen = open == r.id
            Column(
                Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(c.surface).padding(Space.s4),
                verticalArrangement = Arrangement.spacedBy(Space.s2),
            ) {
                Row(
                    Modifier.fillMaxWidth().clickable { open = if (isOpen) null else r.id }.padding(vertical = Space.s1),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(Space.s2),
                ) {
                    Text(r.title.ifBlank { tr("回顾") }, Modifier.weight(1f), style = MaterialTheme.typography.titleSmall, color = c.text)
                    Text(r.createdAt.take(10), style = MaterialTheme.typography.labelSmall, color = c.text3)
                }
                androidx.compose.animation.AnimatedVisibility(
                    visible = isOpen,
                    enter = if (reduce) androidx.compose.animation.fadeIn(androidx.compose.animation.core.tween(120)) else androidx.compose.animation.expandVertically(androidx.compose.animation.core.tween(app.lunaris.ui.theme.Motion.durNormal, easing = app.lunaris.ui.theme.Motion.easeOut)) + androidx.compose.animation.fadeIn(androidx.compose.animation.core.tween(app.lunaris.ui.theme.Motion.durFast)),
                    exit = if (reduce) androidx.compose.animation.fadeOut(androidx.compose.animation.core.tween(100)) else androidx.compose.animation.shrinkVertically(androidx.compose.animation.core.tween(app.lunaris.ui.theme.Motion.durFast, easing = app.lunaris.ui.theme.Motion.easeOut)) + androidx.compose.animation.fadeOut(androidx.compose.animation.core.tween(app.lunaris.ui.theme.Motion.durFast)),
                ) {
                    Column(verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                        Markdown(content = r.content, modifier = Modifier.fillMaxWidth())
                        TextButton({
                            pending = PendingDelete(tr("删除这篇回顾？")) {
                                scope.launch {
                                    runCatching { api.deleteReflection(r.id) }.onSuccess { items = items?.filterNot { it.id == r.id } }.onFailure { toast(it.userMessage()) }
                                }
                            }
                        }) { Text(tr("删除"), color = c.danger) }
                    }
                }
            }
        }
    }
}
