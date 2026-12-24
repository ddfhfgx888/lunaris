package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import android.widget.Toast
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.ExpandMore
import androidx.compose.material.icons.outlined.Tune
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lunaris.net.LunarisApi
import app.lunaris.net.PersonaBody
import app.lunaris.net.PersonaItem
import app.lunaris.net.Personalization
import app.lunaris.net.PersonalizationPut
import app.lunaris.net.userMessage
import app.lunaris.ui.chat.Greetings
import app.lunaris.ui.chat.LunarisSheet
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.GroupCard
import app.lunaris.ui.components.GroupRow
import app.lunaris.ui.components.IconButton44
import app.lunaris.ui.components.Pill
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import org.koin.compose.koinInject

private data class PrefOption(val value: String, val label: String, val hint: String)

private val styleOptions = listOf(
    PrefOption("default", tr("默认"), tr("均衡自然，不额外偏移")),
    PrefOption("professional", tr("专业"), tr("术语准确，条理清晰")),
    PrefOption("friendly", tr("亲和"), tr("温和耐心，贴近对话")),
    PrefOption("candid", tr("坦率直接"), tr("客观直白，不过度包装")),
    PrefOption("quirky", tr("灵动俏皮"), tr("机智轻快，带点创意")),
    PrefOption("concise", tr("高效简洁"), tr("直奔结论，少铺垫客套")),
    PrefOption("nerdy", tr("极客钻研"), tr("偏爱原理与技术细节")),
    PrefOption("detailed", tr("详尽展开"), tr("充分解释并给出例子")),
    PrefOption("humorous", tr("幽默风趣"), tr("轻松调侃，不失准确")),
    PrefOption("casual", tr("日常口语"), tr("像熟人聊天一样自然")),
    PrefOption("formal", tr("正式书面"), tr("措辞严谨、规范正式")),
    PrefOption("academic", tr("严谨学术"), tr("注重论证、依据与边界")),
)

private val warmthOptions = listOf(
    PrefOption("more", tr("更温暖"), tr("语气更亲切体贴、适时鼓励")),
    PrefOption("default", tr("默认"), tr("按对话语境自然拿捏")),
    PrefOption("less", tr("更克制"), tr("更冷静中性，减少客套")),
)

private val enthusiasmOptions = listOf(
    PrefOption("more", tr("更热情"), tr("更有活力与积极参与感")),
    PrefOption("default", tr("默认"), tr("按话题自然调节起伏")),
    PrefOption("less", tr("更沉稳"), tr("平实克制，少用感叹")),
)

private val emojiOptions = listOf(
    PrefOption("frequent", tr("较多"), tr("适当多用表情增添活力")),
    PrefOption("normal", tr("默认"), tr("按场合自然点缀")),
    PrefOption("minimal", tr("较少"), tr("仅在确有必要时使用")),
    PrefOption("none", tr("不使用"), tr("回复中尽量不出现表情")),
)

private val visualOptions = listOf(
    PrefOption("more", tr("更多图表"), tr("优先用表格、结构图或直观示例")),
    PrefOption("default", tr("默认"), tr("按内容需要自动决定")),
    PrefOption("less", tr("偏纯文字"), tr("保持标准文字，少额外图表")),
)

private val headersOptions = listOf(
    PrefOption("more", tr("更多分点"), tr("多用小标题与清单方便扫读")),
    PrefOption("default", tr("默认"), tr("按篇幅自动组织结构")),
    PrefOption("less", tr("自然段落"), tr("偏向连贯段落，少层级标题")),
)

private fun List<PrefOption>.labelOf(value: String): String =
    firstOrNull { it.value == value }?.label ?: firstOrNull { it.value == "default" || it.value == "normal" }?.label ?: value

private val personaCategoryNames = mapOf(
    "gentle" to tr("温柔治愈"), "lively" to tr("元气活泼"), "tsundere" to tr("傲娇高冷"), "gentleman" to tr("绅士优雅"), "creature" to tr("猫猫与幻想生物"),
    "curious" to tr("好奇探索"), "humor" to tr("幽默搞怪"), "wise" to tr("沉稳智慧"), "world" to tr("世界观人格"), "language" to tr("语言风格"), "companion" to tr("情绪陪伴"),
)
private val assistantCategoryNames = mapOf(
    "general" to tr("通用"), "writing" to tr("写作助手"), "learning" to tr("学习"), "coding" to tr("编程"), "life" to tr("生活"), "roleplay" to tr("模拟练习"), "professional" to tr("专业领域"),
)

private data class ActivePicker(
    val title: String,
    val subtitle: String,
    val current: String,
    val options: List<PrefOption>,
    val onSelect: (String) -> Unit,
)

/**
 * 设置 > 个性化（ChatGPT 风格基础预设 + 首页称呼 + 补充说明 + 与个性化市场双向同步）：
 * - 6 项基础表达预设点击右侧胶囊即时保存；
 * - 首页问候称呼独立配置并带实时预览，不再被迫暴露账号用户名；
 * - 底部「高级人格预设」直达个性化市场。
 */
@Composable
fun PersonalizationScreen(
    displayName: String? = null,
    email: String? = null,
    onBack: () -> Unit,
    onChangePersona: () -> Unit,
    onChanged: () -> Unit = {},
) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var cfg by remember { mutableStateOf<Personalization?>(null) }
    var enabled by remember { mutableStateOf(true) }
    var style by remember { mutableStateOf("default") }
    var warmth by remember { mutableStateOf("default") }
    var enthusiasm by remember { mutableStateOf("default") }
    var emoji by remember { mutableStateOf("normal") }
    var visualAnswers by remember { mutableStateOf("default") }
    var headersLists by remember { mutableStateOf("default") }
    var showGreetingName by remember { mutableStateOf(true) }
    var nickname by remember { mutableStateOf("") }
    var greetingName by remember { mutableStateOf("") }
    var occupation by remember { mutableStateOf("") }
    var custom by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var confirmReset by remember { mutableStateOf(false) }
    var editingPersona by remember { mutableStateOf(false) }
    var activePicker by remember { mutableStateOf<ActivePicker?>(null) }

    fun toast(t: String) = Toast.makeText(context, t, Toast.LENGTH_SHORT).show()
    fun apply(p: Personalization, keepDrafts: Boolean = false) {
        val prev = cfg
        cfg = p
        enabled = p.enabled
        style = p.style.ifBlank { "default" }
        warmth = p.warmth.ifBlank { "default" }
        enthusiasm = p.enthusiasm.ifBlank { "default" }
        emoji = p.emoji.ifBlank { "normal" }
        visualAnswers = p.visualAnswers.ifBlank { "default" }
        headersLists = p.headersLists.ifBlank { "default" }
        showGreetingName = p.showGreetingName
        if (!keepDrafts || prev == null) {
            nickname = p.nickname
            greetingName = p.greetingName
            occupation = p.occupation
            custom = p.customInstructions
        } else {
            if (nickname == prev.nickname) nickname = p.nickname
            if (greetingName == prev.greetingName) greetingName = p.greetingName
            if (occupation == prev.occupation) occupation = p.occupation
            if (custom == prev.customInstructions) custom = p.customInstructions
        }
    }

    fun saveInstant(req: PersonalizationPut, okMsg: String? = null) {
        scope.launch {
            runCatching { api.putPersonalization(req) }
                .onSuccess {
                    apply(it, keepDrafts = true)
                    onChanged()
                    if (okMsg != null) toast(okMsg)
                }
                .onFailure {
                    cfg?.let { prev -> apply(prev, keepDrafts = true) }
                    toast(it.userMessage())
                }
        }
    }

    LaunchedEffect(Unit) {
        runCatching { api.personalization() }.onSuccess { apply(it) }.onFailure { toast(it.userMessage()) }
    }

    val lim = cfg?.limits
    val persona = cfg?.persona
    val textDirty = cfg?.let {
        nickname != it.nickname || greetingName != it.greetingName || occupation != it.occupation || custom != it.customInstructions
    } == true
    val previewLine = remember(greetingName, nickname, showGreetingName, displayName, email) {
        Greetings.preview(
            greetingName = greetingName,
            nickname = nickname,
            showGreetingName = showGreetingName,
            displayName = displayName,
            email = email,
        )
    }

    Page(tr("个性化"), onBack) {
        Text(
            tr("自定义回复的语气、排版密度与首页称呼；只影响表达方式，不改变模型身份与安全规则。"),
            color = c.text2,
            style = MaterialTheme.typography.bodyMedium,
            modifier = Modifier.padding(horizontal = Space.s2),
        )
        if (cfg?.platformEnabled == false) {
            Text(
                tr("管理员已暂时关闭平台个性化注入，你的设置会保存，开启后即生效。"),
                color = c.warning,
                style = MaterialTheme.typography.bodyMedium,
                modifier = Modifier.padding(horizontal = Space.s2),
            )
        }

        GroupCard {
            GroupRow(
                tr("启用个性化"),
                subtitle = tr("关闭后回复恢复默认风格，首页称呼仍按下方显示"),
                trailing = {
                    Switch(
                        checked = enabled,
                        onCheckedChange = { v ->
                            enabled = v
                            saveInstant(PersonalizationPut(enabled = v), if (v) tr("已启用个性化") else tr("已暂停个性化"))
                        },
                        colors = SwitchDefaults.colors(checkedTrackColor = c.accent),
                    )
                },
            )
        }

        SectionLabel(tr("基础风格与语气"))
        GroupCard {
            PrefPillRow(
                title = tr("基础风格与语气"),
                subtitle = tr("选择回复的整体表达基调"),
                valueLabel = styleOptions.labelOf(style),
                enabled = enabled,
                onClick = {
                    activePicker = ActivePicker(
                        title = tr("基础风格与语气"),
                        subtitle = tr("选择回复的整体表达基调"),
                        current = style,
                        options = styleOptions,
                        onSelect = { v ->
                            style = v
                            saveInstant(PersonalizationPut(style = v))
                        },
                    )
                },
            )
            PrefPillRow(
                title = tr("温暖度"),
                subtitle = tr("调整回复听起来的亲切程度"),
                valueLabel = warmthOptions.labelOf(warmth),
                enabled = enabled,
                onClick = {
                    activePicker = ActivePicker(
                        title = tr("温暖度"),
                        subtitle = tr("调整回复听起来的亲切程度"),
                        current = warmth,
                        options = warmthOptions,
                        onSelect = { v ->
                            warmth = v
                            saveInstant(PersonalizationPut(warmth = v))
                        },
                    )
                },
            )
            PrefPillRow(
                title = tr("热情度"),
                subtitle = tr("调整回复的活力与情绪起伏"),
                valueLabel = enthusiasmOptions.labelOf(enthusiasm),
                enabled = enabled,
                onClick = {
                    activePicker = ActivePicker(
                        title = tr("热情度"),
                        subtitle = tr("调整回复的活力与情绪起伏"),
                        current = enthusiasm,
                        options = enthusiasmOptions,
                        onSelect = { v ->
                            enthusiasm = v
                            saveInstant(PersonalizationPut(enthusiasm = v))
                        },
                    )
                },
            )
            PrefPillRow(
                title = tr("表情符号"),
                subtitle = tr("控制回复中使用表情符号的频率"),
                valueLabel = emojiOptions.labelOf(emoji),
                enabled = enabled,
                onClick = {
                    activePicker = ActivePicker(
                        title = tr("表情符号"),
                        subtitle = tr("控制回复中使用表情符号的频率"),
                        current = emoji,
                        options = emojiOptions,
                        onSelect = { v ->
                            emoji = v
                            saveInstant(PersonalizationPut(emoji = v))
                        },
                    )
                },
            )
            PrefPillRow(
                title = tr("可视化回答"),
                subtitle = tr("在纯文字与表格、流程图等直观呈现之间平衡"),
                valueLabel = visualOptions.labelOf(visualAnswers),
                enabled = enabled,
                onClick = {
                    activePicker = ActivePicker(
                        title = tr("可视化回答"),
                        subtitle = tr("控制表格、结构图与直观示例的使用倾向"),
                        current = visualAnswers,
                        options = visualOptions,
                        onSelect = { v ->
                            visualAnswers = v
                            saveInstant(PersonalizationPut(visualAnswers = v))
                        },
                    )
                },
            )
            PrefPillRow(
                title = tr("标题与列表"),
                subtitle = tr("控制使用小标题与分点清单的频率"),
                valueLabel = headersOptions.labelOf(headersLists),
                enabled = enabled,
                onClick = {
                    activePicker = ActivePicker(
                        title = tr("标题与列表"),
                        subtitle = tr("控制小标题、项目符号与段落的组织方式"),
                        current = headersLists,
                        options = headersOptions,
                        onSelect = { v ->
                            headersLists = v
                            saveInstant(PersonalizationPut(headersLists = v))
                        },
                    )
                },
            )
        }

        SectionLabel(tr("首页与日常称呼"))
        Column(
            Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(18.dp))
                .background(c.surface)
                .border(1.dp, c.line, RoundedCornerShape(18.dp))
                .padding(horizontal = Space.s4, vertical = Space.s3),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            Text(tr("首页问候预览"), style = MaterialTheme.typography.labelMedium, color = c.text3)
            Text(
                previewLine,
                style = MaterialTheme.typography.titleLarge.copy(
                    fontFamily = app.lunaris.ui.theme.displayFont(previewLine),
                    fontSize = 20.sp,
                    fontWeight = FontWeight(540),
                ),
                color = c.text,
            )
        }

        GroupCard {
            GroupRow(
                tr("首页问候显示称呼"),
                subtitle = tr("关闭后首页仅展示通用问候，不再带称呼或账号名"),
                trailing = {
                    Switch(
                        checked = showGreetingName,
                        onCheckedChange = { v ->
                            showGreetingName = v
                            saveInstant(PersonalizationPut(showGreetingName = v), if (v) tr("首页问候已开启称呼") else tr("首页问候已隐藏称呼"))
                        },
                        colors = SwitchDefaults.colors(checkedTrackColor = c.accent),
                    )
                },
            )
        }

        Field(
            nickname,
            { if (it.length <= (lim?.nickname ?: 30) && '\n' !in it) nickname = it },
            tr("日常称呼（模型在对话中怎么叫你，留空不指定）"),
            Modifier.fillMaxWidth(),
        )
        Field(
            greetingName,
            { if (it.length <= (lim?.greetingName ?: 30) && '\n' !in it) greetingName = it },
            tr("首页显示称呼（留空时优先沿用日常称呼）"),
            Modifier.fillMaxWidth(),
        )
        Field(
            occupation,
            { if (it.length <= (lim?.occupation ?: 60) && '\n' !in it) occupation = it },
            tr("你的职业或身份（可选）"),
            Modifier.fillMaxWidth(),
        )

        SectionLabel(tr("补充说明"))
        Field(
            custom,
            { if (it.length <= (lim?.customInstructions ?: 2000)) custom = it },
            tr("例如：回答先给结论再给理由；遇到不确定之处直接指出"),
            Modifier.fillMaxWidth().heightIn(min = 112.dp),
            singleLine = false,
        )
        Text("${custom.length} / ${lim?.customInstructions ?: 2000}", color = c.text3, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(horizontal = Space.s2))

        PrimaryButton(tr("保存称呼与说明"), {
            busy = true
            scope.launch {
                runCatching {
                    api.putPersonalization(
                        PersonalizationPut(
                            nickname = nickname.trim(),
                            greetingName = greetingName.trim(),
                            occupation = occupation.trim(),
                            customInstructions = custom,
                        ),
                    )
                }.onSuccess {
                    apply(it)
                    onChanged()
                    toast(tr("已保存，首页问候与后续回复立即生效"))
                }.onFailure { toast(it.userMessage()) }
                busy = false
            }
        }, Modifier.fillMaxWidth(), enabled = textDirty, loading = busy)

        SectionLabel(tr("高级人格预设"))
        Column(
            Modifier.fillMaxWidth().clip(RoundedCornerShape(18.dp)).background(c.surface).padding(Space.s4),
            verticalArrangement = Arrangement.spacedBy(Space.s2),
        ) {
            if (persona == null) {
                Text(tr("当前使用基础预设（未叠加高级人格）"), style = MaterialTheme.typography.titleMedium, color = c.text)
                Text(tr("需要更鲜明的角色口吻（温柔学姐、傲娇、英伦管家等）？前往个性化市场一键应用，或自己定制。"), color = c.text2, style = MaterialTheme.typography.bodyMedium)
            } else {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                    Text(persona.name.ifBlank { tr("我的自定义人格") }, style = MaterialTheme.typography.titleMedium, color = c.text, modifier = Modifier.weight(1f, fill = false))
                    Text(
                        if (persona.presetId != null) tr("来自个性化市场") else tr("自定义"),
                        color = c.text2,
                        style = MaterialTheme.typography.labelSmall,
                        modifier = Modifier.clip(RoundedCornerShape(6.dp)).background(c.subtle).padding(horizontal = 6.dp, vertical = 2.dp),
                    )
                }
                if (persona.traits.isNotBlank()) Text(persona.traits, color = c.text2, style = MaterialTheme.typography.bodyMedium, maxLines = 3, overflow = TextOverflow.Ellipsis)
            }
            Row(horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                Pill(if (persona == null) tr("前往个性化市场") else tr("去市场更换"), onChangePersona, selected = true)
                Pill(tr("自定义"), { editingPersona = true })
                if (persona != null) Pill(tr("清除"), {
                    scope.launch {
                        runCatching { api.putPersonalization(PersonalizationPut(persona = JsonObject(emptyMap()))) }
                            .onSuccess { apply(it, keepDrafts = true); onChanged(); toast(tr("已清除高级人格")) }
                            .onFailure { toast(it.userMessage()) }
                    }
                })
            }
        }

        TextButton({ confirmReset = true }, modifier = Modifier.fillMaxWidth()) { Text(tr("恢复全部默认设置"), color = c.text2) }
    }

    activePicker?.let { picker ->
        LunarisSheet(onDismiss = { activePicker = null }) {
            Column(Modifier.fillMaxWidth().padding(horizontal = Space.s4), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text(picker.title, style = MaterialTheme.typography.titleMedium, color = c.text)
                Text(picker.subtitle, style = MaterialTheme.typography.bodySmall, color = c.text2)
                Spacer(Modifier.size(Space.s2))
                Column(Modifier.heightIn(max = 420.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    picker.options.forEach { opt ->
                        val selected = opt.value == picker.current
                        Row(
                            Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(14.dp))
                                .background(if (selected) c.selected else androidx.compose.ui.graphics.Color.Transparent)
                                .clickable {
                                    picker.onSelect(opt.value)
                                    activePicker = null
                                }
                                .padding(horizontal = Space.s3, vertical = 11.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                Text(
                                    opt.label,
                                    style = MaterialTheme.typography.bodyLarge.copy(fontWeight = if (selected) FontWeight.Medium else FontWeight.Normal),
                                    color = c.text,
                                )
                                Text(opt.hint, style = MaterialTheme.typography.bodySmall, color = c.text2)
                            }
                            if (selected) {
                                Spacer(Modifier.width(Space.s2))
                                Icon(Icons.Outlined.Check, contentDescription = tr("已选"), tint = c.accent, modifier = Modifier.size(18.dp))
                            }
                        }
                    }
                }
            }
        }
    }

    if (confirmReset) {
        AlertDialog(
            onDismissRequest = { confirmReset = false },
            title = { Text(tr("恢复默认个性化？")) },
            text = { Text(tr("基础风格、温暖度、热情度、表情、称呼、职业、补充说明及高级人格都会恢复默认。")) },
            confirmButton = {
                TextButton({
                    confirmReset = false
                    scope.launch {
                        runCatching { api.resetPersonalization() }
                            .onSuccess { apply(it); onChanged(); toast(tr("已恢复默认")) }
                            .onFailure { toast(it.userMessage()) }
                    }
                }) { Text(tr("恢复默认"), color = c.danger) }
            },
            dismissButton = { TextButton({ confirmReset = false }) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
        )
    }

    if (editingPersona) {
        val lp = cfg?.personaLimits
        var name by remember { mutableStateOf(persona?.takeIf { it.presetId == null }?.name.orEmpty()) }
        var traits by remember { mutableStateOf(persona?.takeIf { it.presetId == null }?.traits.orEmpty()) }
        var speech by remember { mutableStateOf(persona?.takeIf { it.presetId == null }?.speech.orEmpty()) }
        var address by remember { mutableStateOf(persona?.takeIf { it.presetId == null }?.address.orEmpty()) }
        var emo by remember { mutableStateOf(persona?.takeIf { it.presetId == null }?.emotion.orEmpty()) }
        var bounds by remember { mutableStateOf(persona?.takeIf { it.presetId == null }?.boundaries.orEmpty()) }
        var saving by remember { mutableStateOf(false) }
        var err by remember { mutableStateOf<String?>(null) }
        AlertDialog(
            onDismissRequest = { if (!saving) editingPersona = false },
            title = { Text(tr("自定义高级人格")) },
            text = {
                Column(Modifier.heightIn(max = 460.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                    Field(name, { if (it.length <= (lp?.name ?: 30) && '\n' !in it) name = it }, tr("名字（可选，默认“我的自定义人格”）"), Modifier.fillMaxWidth())
                    Field(traits, { if (it.length <= (lp?.traits ?: 400)) traits = it }, tr("性格（必填）"), Modifier.fillMaxWidth().heightIn(min = 72.dp), singleLine = false)
                    Field(speech, { if (it.length <= (lp?.speech ?: 400)) speech = it }, tr("说话方式与口癖"), Modifier.fillMaxWidth().heightIn(min = 72.dp), singleLine = false)
                    Field(address, { if (it.length <= (lp?.address ?: 120)) address = it }, tr("怎么称呼你（可含 {nickname}）"), Modifier.fillMaxWidth())
                    Field(emo, { if (it.length <= (lp?.emotion ?: 300)) emo = it }, tr("情绪表达"), Modifier.fillMaxWidth().heightIn(min = 72.dp), singleLine = false)
                    Field(bounds, { if (it.length <= (lp?.boundaries ?: 300)) bounds = it }, tr("边界（不做什么，可选）"), Modifier.fillMaxWidth().heightIn(min = 72.dp), singleLine = false)
                    err?.let { Text(it, color = c.danger, style = MaterialTheme.typography.bodySmall) }
                }
            },
            confirmButton = {
                TextButton({
                    saving = true; err = null
                    val body = buildJsonObject {
                        if (name.isNotBlank()) put("name", JsonPrimitive(name.trim()))
                        put("traits", JsonPrimitive(traits.trim()))
                        put("speech", JsonPrimitive(speech.trim()))
                        put("address", JsonPrimitive(address.trim()))
                        put("emotion", JsonPrimitive(emo.trim()))
                        if (bounds.isNotBlank()) put("boundaries", JsonPrimitive(bounds.trim()))
                    }
                    scope.launch {
                        runCatching { api.putPersonalization(PersonalizationPut(persona = body)) }
                            .onSuccess { apply(it, keepDrafts = true); onChanged(); editingPersona = false; toast(tr("已保存人格")) }
                            .onFailure { err = it.userMessage() }
                        saving = false
                    }
                }, enabled = traits.isNotBlank() && !saving) { Text(tr("保存"), color = c.accent) }
            },
            dismissButton = { TextButton({ editingPersona = false }, enabled = !saving) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
        )
    }
}

@Composable
private fun PrefPillRow(
    title: String,
    subtitle: String,
    valueLabel: String,
    enabled: Boolean,
    onClick: () -> Unit,
) {
    val c = LunarisTheme.colors
    GroupRow(
        label = title,
        subtitle = subtitle,
        onClick = if (enabled) onClick else null,
        trailing = {
            Row(
                Modifier
                    .clip(CircleShape)
                    .background(c.surface)
                    .border(BorderStroke(1.dp, c.line), CircleShape)
                    .padding(horizontal = 12.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Text(
                    valueLabel,
                    style = MaterialTheme.typography.labelLarge,
                    color = if (enabled) c.text else c.text3,
                )
                Icon(
                    Icons.Outlined.ExpandMore,
                    contentDescription = null,
                    tint = c.text2,
                    modifier = Modifier.size(16.dp),
                )
            }
        },
    )
}

/** 个性化市场：人格 / 任务助手 / 技能 / 连接器四个标签页，支持一键跳转回「设置 → 个性化」。 */
@Composable
fun PersonalizationMarketScreen(
    initialTab: Int,
    onBack: () -> Unit,
    onOpenSettings: (() -> Unit)? = null,
    onChanged: () -> Unit = {},
) {
    val c = LunarisTheme.colors
    val reduce = app.lunaris.ui.components.LocalReduceMotion.current
    var tab by remember { mutableStateOf(initialTab.coerceIn(0, 3)) }
    Page(
        title = tr("个性化市场"),
        onBack = onBack,
        action = onOpenSettings?.let { goSettings ->
            { IconButton44(Icons.Outlined.Tune, tr("基础风格与称呼设置"), goSettings, tint = c.text) }
        },
    ) {
        Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
            listOf(tr("人格"), tr("任务助手"), tr("技能"), tr("连接器")).forEachIndexed { i, t -> Pill(t, { tab = i }, selected = tab == i) }
        }
        AnimatedVisibility(
            visible = tab == 0 && onOpenSettings != null,
            enter = if (reduce) fadeIn(tween(80)) else expandVertically(tween(180, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeIn(tween(150)),
            exit = if (reduce) fadeOut(tween(60)) else shrinkVertically(tween(140, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeOut(tween(100)),
        ) {
            Row(
                Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(16.dp))
                    .background(c.surface)
                    .border(1.dp, c.line, RoundedCornerShape(16.dp))
                    .clickable(onClick = { onOpenSettings?.invoke() })
                    .padding(horizontal = Space.s3, vertical = 11.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Space.s3),
            ) {
                Icon(Icons.Outlined.Tune, contentDescription = null, tint = c.accent, modifier = Modifier.size(18.dp))
                Column(Modifier.weight(1f)) {
                    Text(tr("基础风格、语气与首页称呼"), style = MaterialTheme.typography.titleSmall, color = c.text)
                    Text(tr("前往「设置 → 个性化」调整，与此处高级人格实时同步"), style = MaterialTheme.typography.bodySmall, color = c.text2)
                }
                Text(tr("前往设置"), style = MaterialTheme.typography.labelMedium, color = c.accent)
            }
        }
        AnimatedContent(
            targetState = tab,
            transitionSpec = {
                if (reduce) fadeIn(tween(90)) togetherWith fadeOut(tween(70))
                else {
                    val dir = if (targetState > initialState) 1 else -1
                    val ease = app.lunaris.ui.theme.Motion.easeOut
                    (slideInHorizontally(tween(190, easing = ease)) { dir * (it * 0.1f).toInt() } + fadeIn(tween(170, easing = ease))) togetherWith
                        (slideOutHorizontally(tween(130, easing = ease)) { -dir * (it * 0.08f).toInt() } + fadeOut(tween(110)))
                }
            },
            label = "marketTab",
        ) { t ->
            Column(verticalArrangement = Arrangement.spacedBy(Space.s3)) {
                when (t) {
                    0 -> PersonaMarketBody("personas", onChanged)
                    1 -> PersonaMarketBody("assistants", onChanged)
                    2 -> MarketBody("skills", onInstalled = {})
                    else -> MarketBody("mcp", onInstalled = {})
                }
            }
        }
    }
}

/**
 * 人格市场（kind=personas）：卡片显示名称、简介、示例口吻，详情看性格 / 说话方式 / 称呼 / 情绪 / 边界，“设为我的人格”。
 * 任务助手市场（kind=assistants）：详情看指令，“创建为我的助手”，之后在“助手”里选用。
 */
@Composable
private fun ColumnScope.PersonaMarketBody(kind: String, onChanged: () -> Unit) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val personas = kind == "personas"
    val items = remember { mutableStateListOf<PersonaItem>() }
    var total by remember { mutableStateOf(0) }
    var page by remember { mutableStateOf(1) }
    var query by remember { mutableStateOf("") }
    var category by remember { mutableStateOf<String?>(null) }
    var categories by remember { mutableStateOf<List<app.lunaris.net.CatalogFacet>>(emptyList()) }
    var loading by remember { mutableStateOf(true) }
    var error by remember { mutableStateOf<String?>(null) }
    var detail by remember { mutableStateOf<PersonaItem?>(null) }
    var applying by remember { mutableStateOf(false) }
    val names = if (personas) personaCategoryNames else assistantCategoryNames

    fun toast(t: String) = Toast.makeText(context, t, Toast.LENGTH_SHORT).show()
    suspend fun load(p: Int) {
        loading = true; error = null
        runCatching { api.personas(query.trim(), category, p, kind) }
            .onSuccess { r -> if (p == 1) items.clear(); items.addAll(r.data); total = r.total; page = r.page; categories = r.facets.categories }
            .onFailure { error = it.userMessage() }
        loading = false
    }
    LaunchedEffect(query, category) { if (query.isNotEmpty()) delay(400); load(1) }

    Field(query, { query = it }, if (personas) tr("搜索人格，比如 猫娘、傲娇、管家") else tr("搜索任务助手，比如 面试、翻译、周报"), Modifier.fillMaxWidth())
    Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
        Pill(tr("全部"), { category = null }, selected = category == null)
        categories.forEach { f -> Pill((names[f.id] ?: f.name.ifBlank { f.id }) + " ${f.count}", { category = if (category == f.id) null else f.id }, selected = category == f.id) }
    }
    error?.let { Text(it, color = c.danger, style = MaterialTheme.typography.bodyMedium) }
    if (!loading && items.isEmpty() && error == null) Text(tr("没有找到符合条件的内容。"), color = c.text2, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(Space.s2))
    items.forEach { item ->
        Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(18.dp)).background(c.surface).padding(Space.s4), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                Text(item.name, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium, color = c.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (personas && item.applied) Text(tr("我的人格"), color = c.success, style = MaterialTheme.typography.labelMedium)
                if (!personas && item.installed) Text(tr("已创建"), color = c.success, style = MaterialTheme.typography.labelMedium)
            }
            Text(item.description, color = c.text2, style = MaterialTheme.typography.bodyMedium, maxLines = 2, overflow = TextOverflow.Ellipsis)
            item.sample.firstOrNull()?.takeIf { personas && it.isNotBlank() }?.let {
                Text("“$it”", color = c.text3, style = MaterialTheme.typography.bodySmall, maxLines = 2, overflow = TextOverflow.Ellipsis)
            }
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
                Text(names[item.category] ?: item.category, color = c.text3, style = MaterialTheme.typography.labelMedium)
                TextButton({ detail = item }) { Text(tr("查看详情"), color = c.accent) }
            }
        }
    }
    if (loading) Text(tr("加载中…"), color = c.text3, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(Space.s2))
    if (!loading && items.size < total) TextButton({ scope.launch { load(page + 1) } }) { Text(tr("加载更多（{0} / {1}）", items.size, total), color = c.accent) }

    detail?.let { item ->
        AlertDialog(
            onDismissRequest = { if (!applying) detail = null },
            title = { Text(item.name) },
            text = {
                Column(Modifier.heightIn(max = 440.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                    Text(item.description, style = MaterialTheme.typography.bodyMedium, color = c.text2)
                    if (personas) {
                        val p: PersonaBody = item.persona ?: PersonaBody()
                        PersonaField(tr("性格"), p.traits); PersonaField(tr("说话方式"), p.speech); PersonaField(tr("称呼"), p.address); PersonaField(tr("情绪表达"), p.emotion)
                        p.boundaries?.takeIf { it.isNotBlank() }?.let { PersonaField(tr("边界"), it) }
                        if (item.sample.isNotEmpty()) PersonaField(tr("示例口吻"), item.sample.joinToString("\n") { "“$it”" })
                    } else {
                        Text(item.assistant?.instructions.orEmpty(), style = MaterialTheme.typography.bodySmall, color = c.text)
                    }
                }
            },
            confirmButton = {
                TextButton({
                    applying = true
                    scope.launch {
                        if (personas) {
                            runCatching { api.installPersona(item.id) }
                                .onSuccess { detail = null; onChanged(); toast(tr("已设为我的人格：{0}", item.name)); load(1) }
                                .onFailure { toast(it.userMessage()) }
                        } else {
                            runCatching { api.installAssistant(item.id) }
                                .onSuccess { r -> detail = null; toast(if (r.existing) tr("你已经有这个助手了，可在侧边栏的“助手”里查看") else tr("已创建，可在侧边栏的“助手”里查看")); load(1) }
                                .onFailure { toast(it.userMessage()) }
                        }
                        applying = false
                    }
                }, enabled = !applying) { Text(if (personas) (if (item.applied) tr("已是我的人格") else tr("设为我的人格")) else (if (item.installed) tr("再创建一份") else tr("创建为我的助手")), color = c.accent) }
            },
            dismissButton = { TextButton({ detail = null }, enabled = !applying) { Text(tr("关闭"), color = c.text) } },
            containerColor = c.surface,
        )
    }
}

@Composable
private fun PersonaField(label: String, text: String) {
    if (text.isBlank()) return
    val c = LunarisTheme.colors
    Column {
        Text(label, style = MaterialTheme.typography.labelMedium, color = c.text3)
        Text(text, style = MaterialTheme.typography.bodySmall, color = c.text)
    }
}
