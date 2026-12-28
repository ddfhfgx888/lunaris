package app.lunaris.ui.components

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.runtime.remember
import androidx.compose.runtime.getValue
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Motion
import app.lunaris.ui.theme.Space

/** 主按钮：黑底白字的全圆角药丸（深色模式反色），登录、确认类操作使用。 */
@Composable
fun PrimaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    loading: Boolean = false,
) {
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current
    val alpha by animateFloatAsState(if (enabled) 1f else 0.35f, tween(if (reduce) 0 else Motion.durFast, easing = Motion.easeOut), label = "primaryAlpha")
    Box(
        modifier
            .defaultMinSize(minWidth = 120.dp)
            .height(48.dp)
            .pressable(enabled = enabled && !loading, onClick = onClick)
            .alpha(alpha)
            .clip(CircleShape)
            .background(c.ink)
            .padding(horizontal = 22.dp)
            .semantics { role = Role.Button },
        contentAlignment = Alignment.Center,
    ) {
        AnimatedContent(
            targetState = loading,
            transitionSpec = { fadeIn(tween(if (reduce) 0 else 130)) togetherWith fadeOut(tween(if (reduce) 0 else 100)) },
            label = "primaryLoad",
        ) { isLoading ->
            if (isLoading) {
                CircularProgressIndicator(Modifier.size(20.dp), color = c.onInk, strokeWidth = 2.dp)
            } else {
                Text(text, color = c.onInk, style = MaterialTheme.typography.labelLarge)
            }
        }
    }
}

/** 次级按钮：浅灰药丸，支持 loading 状态。 */
@Composable
fun SecondaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    danger: Boolean = false,
    loading: Boolean = false,
) {
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current
    val alpha by animateFloatAsState(if (enabled) 1f else 0.35f, tween(if (reduce) 0 else Motion.durFast, easing = Motion.easeOut), label = "secondaryAlpha")
    Box(
        modifier
            .defaultMinSize(minWidth = 120.dp)
            .height(48.dp)
            .pressable(enabled = enabled && !loading, onClick = onClick)
            .alpha(alpha)
            .clip(CircleShape)
            .background(c.subtle)
            .padding(horizontal = 22.dp)
            .semantics { role = Role.Button },
        contentAlignment = Alignment.Center,
    ) {
        AnimatedContent(
            targetState = loading,
            transitionSpec = { fadeIn(tween(if (reduce) 0 else 130)) togetherWith fadeOut(tween(if (reduce) 0 else 100)) },
            label = "secondaryLoad",
        ) { isLoading ->
            if (isLoading) {
                CircularProgressIndicator(Modifier.size(20.dp), color = if (danger) c.danger else c.text, strokeWidth = 2.dp)
            } else {
                Text(text, color = if (danger) c.danger else c.text, style = MaterialTheme.typography.labelLarge)
            }
        }
    }
}

/** 主色药丸（侧栏底部“新对话”）。 */
@Composable
fun AccentButton(text: String, icon: ImageVector?, onClick: () -> Unit, modifier: Modifier = Modifier) {
    val c = LunarisTheme.colors
    Row(
        modifier
            .height(44.dp)
            .pressable(onClick = onClick)
            .clip(CircleShape)
            .background(c.accent)
            .padding(horizontal = 20.dp)
            .semantics { role = Role.Button },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (icon != null) Icon(icon, null, Modifier.size(19.dp), tint = c.onAccent)
        Text(text, color = c.onAccent, style = MaterialTheme.typography.labelLarge)
    }
}

/** 胶囊按钮（开关、选择器）。selected 时用主色淡底；pressable 在背景之前，保证整颗胶囊一起缩放。 */
@Composable
fun Pill(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    selected: Boolean = false,
    icon: ImageVector? = null,
    trailing: ImageVector? = null,
) {
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current
    val dur = if (reduce) 0 else Motion.durFast
    val bg by animateColorAsState(if (selected) c.accent.copy(alpha = 0.14f) else c.subtle, tween(dur, easing = Motion.easeOut), label = "pillBg")
    val fg by animateColorAsState(if (selected) c.accent else c.text, tween(dur, easing = Motion.easeOut), label = "pillFg")
    val iconFg by animateColorAsState(if (selected) c.accent else c.text2, tween(dur, easing = Motion.easeOut), label = "pillIcon")
    Row(
        modifier
            .defaultMinSize(minHeight = 36.dp)
            .pressable(onClick = onClick)
            .clip(CircleShape)
            .background(bg)
            .semantics { role = Role.Button }
            .padding(horizontal = 12.dp, vertical = 7.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (icon != null) Icon(icon, null, Modifier.size(16.dp), tint = iconFg)
        Text(text, color = fg, style = MaterialTheme.typography.labelMedium, maxLines = 1)
        if (trailing != null) Icon(trailing, null, Modifier.size(15.dp), tint = if (selected) c.accent.copy(alpha = 0.78f) else c.text3)
    }
}

/** 顶栏圆形按钮：白底、细边框、轻投影（参照 ChatGPT 手机端）。 */
@Composable
fun CircleButton(icon: ImageVector, label: String, onClick: () -> Unit, modifier: Modifier = Modifier, tint: Color? = null) {
    val c = LunarisTheme.colors
    Box(
        modifier
            .size(38.dp)
            .pressable(onClick = onClick)
            .card(CircleShape, elevation = 2.dp)
            .semantics { contentDescription = label; role = Role.Button },
        contentAlignment = Alignment.Center,
    ) {
        Icon(icon, null, Modifier.size(19.dp), tint = tint ?: c.text)
    }
}

/** 无底的图标按钮，触控区域 48dp（Material 最小触控标准）。 */
@Composable
fun IconButton44(icon: ImageVector, label: String, onClick: () -> Unit, modifier: Modifier = Modifier, tint: Color? = null, enabled: Boolean = true) {
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current
    val alpha by animateFloatAsState(if (enabled) 1f else 0.35f, tween(if (reduce) 0 else Motion.durFast, easing = Motion.easeOut), label = "iconAlpha")
    Box(
        modifier
            .size(44.dp)
            .pressable(enabled = enabled, onClick = onClick)
            .clip(CircleShape)
            .alpha(alpha)
            .semantics { contentDescription = label; role = Role.Button },
        contentAlignment = Alignment.Center,
    ) {
        Icon(icon, null, Modifier.size(20.dp), tint = tint ?: c.text2)
    }
}

/** 消息下方的小图标按钮（复制、重新生成），轻盈精巧。 */
@Composable
fun ActionIcon(icon: ImageVector, label: String, onClick: () -> Unit) {
    Box(
        Modifier
            .size(40.dp)
            .pressable(onClick = onClick)
            .clip(CircleShape)
            .semantics { contentDescription = label; role = Role.Button },
        contentAlignment = Alignment.Center,
    ) {
        Icon(icon, null, Modifier.size(18.dp), tint = LunarisTheme.colors.text2)
    }
}

/** 扁平输入框：白底、细边框、圆角 14。 */
@Composable
fun Field(
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    modifier: Modifier = Modifier,
    password: Boolean = false,
    keyboardType: KeyboardType = KeyboardType.Text,
    singleLine: Boolean = true,
) {
    val c = LunarisTheme.colors
    BasicTextField(
        value = value,
        onValueChange = onValueChange,
        singleLine = singleLine,
        textStyle = MaterialTheme.typography.bodyLarge.copy(color = c.text),
        cursorBrush = SolidColor(c.accent),
        visualTransformation = if (password) PasswordVisualTransformation() else VisualTransformation.None,
        keyboardOptions = KeyboardOptions(keyboardType = if (password) KeyboardType.Password else keyboardType),
        modifier = modifier.semantics { contentDescription = placeholder },
        decorationBox = { inner ->
            Box(
                Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = 48.dp)
                    .card(RoundedCornerShape(13.dp))
                    .padding(horizontal = 14.dp, vertical = 11.dp),
                contentAlignment = Alignment.CenterStart,
            ) {
                if (value.isEmpty()) Text(placeholder, color = c.text3, style = MaterialTheme.typography.bodyLarge)
                inner()
            }
        },
    )
}

@Composable
fun SectionLabel(text: String, modifier: Modifier = Modifier) {
    Text(text, modifier.padding(horizontal = Space.s2, vertical = Space.s1), color = LunarisTheme.colors.text3, style = MaterialTheme.typography.labelSmall)
}

/** 设置页分组：白底卡片 + 细描边 + 细腻分割线（克制精巧）。 */
@Composable
fun GroupCard(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    val c = LunarisTheme.colors
    Column(
        modifier
            .fillMaxWidth()
            .card(RoundedCornerShape(16.dp))
            .background(c.line),
        verticalArrangement = Arrangement.spacedBy(0.5.dp),
        content = content,
    )
}

/** 分组里的自由内容块（如输入框 + 按钮），外观与 GroupRow 一致。 */
@Composable
fun GroupBlock(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    Column(modifier.fillMaxWidth().background(LunarisTheme.colors.surface).padding(14.dp), content = content)
}

@Composable
fun GroupRow(
    label: String,
    modifier: Modifier = Modifier,
    icon: ImageVector? = null,
    subtitle: String? = null,
    value: String? = null,
    onClick: (() -> Unit)? = null,
    danger: Boolean = false,
    @Suppress("UNUSED_PARAMETER") divider: Boolean = true,
    trailing: (@Composable () -> Unit)? = null,
) {
    val c = LunarisTheme.colors
    val tint = if (danger) c.danger else c.text
    val iconTint = if (danger) c.danger else c.text2
    val src = remember { androidx.compose.foundation.interaction.MutableInteractionSource() }
    val pressed by src.collectIsPressedAsState()
    val reduce = LocalReduceMotion.current
    val haptic = androidx.compose.ui.platform.LocalHapticFeedback.current
    val hapticsOn = LocalHaptics.current
    val bg by androidx.compose.animation.animateColorAsState(
        if (pressed && onClick != null) c.subtle else c.surface,
        androidx.compose.animation.core.tween(if (reduce) 0 else if (pressed) 60 else 180, easing = app.lunaris.ui.theme.Motion.easeOut),
        label = "rowPress",
    )
    Row(
        modifier
            .fillMaxWidth()
            .background(bg)
            .then(
                if (onClick != null) Modifier.clickable(interactionSource = src, indication = null) {
                    if (hapticsOn) haptic.performHapticFeedback(androidx.compose.ui.hapticfeedback.HapticFeedbackType.TextHandleMove)
                    onClick()
                } else Modifier
            )
            .defaultMinSize(minHeight = 54.dp)
            .padding(horizontal = 15.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(13.dp),
    ) {
        if (icon != null) Icon(icon, null, Modifier.size(20.dp), tint = iconTint)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(label, color = tint, style = MaterialTheme.typography.bodyLarge, maxLines = 2)
            if (subtitle != null) Text(subtitle, color = c.text3, style = MaterialTheme.typography.bodySmall, maxLines = 2)
        }
        if (value != null) Text(
            value, Modifier.widthIn(max = 180.dp), color = c.text2, style = MaterialTheme.typography.bodyMedium,
            maxLines = 1, overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis, textAlign = androidx.compose.ui.text.style.TextAlign.End,
        )
        trailing?.invoke()
    }
}
