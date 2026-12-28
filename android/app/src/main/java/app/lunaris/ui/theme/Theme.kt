package app.lunaris.ui.theme

import androidx.compose.animation.core.SpringSpec
import androidx.compose.animation.core.spring
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.ReadOnlyComposable
import androidx.compose.runtime.remember
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.compositeOver
import androidx.compose.ui.text.ExperimentalTextApi
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontVariation
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import app.lunaris.R
import kotlin.math.PI
import kotlin.math.pow

/**
 * 扁平配色，参照 Claude / ChatGPT 的手机端：近白底、白色卡片、浅灰填充、细分割线、黑色主按钮。
 * accent 来自后台品牌色（默认取设计令牌），只用于发送键、选中态和链接。
 */
@Immutable
data class LunarisColors(
    val accent: Color,
    val onAccent: Color,
    val bg: Color,
    val surface: Color,
    val sidebar: Color,
    val card: Color,
    val subtle: Color,
    val selected: Color,
    val line: Color,
    val lineStrong: Color,
    val text: Color,
    val text2: Color,
    val text3: Color,
    val bubble: Color,
    val ink: Color,
    val onInk: Color,
    val success: Color,
    val warning: Color,
    val danger: Color,
    val isDark: Boolean,
)

/** 全部取自共享设计令牌（design-tokens/tokens.json → Tokens.kt），与 Web / Windows 保持一致。 */
private fun lightColors(accent: Color?) = LunarisColors(
    accent = accent ?: LightTokens.accent, onAccent = LightTokens.accentFg,
    bg = LightTokens.bg, surface = LightTokens.surface, sidebar = LightTokens.sidebar, card = LightTokens.card,
    subtle = LightTokens.hover.compositeOver(LightTokens.bg),
    selected = LightTokens.selected.compositeOver(LightTokens.bg),
    line = LightTokens.border, lineStrong = LightTokens.borderStrong,
    text = LightTokens.text, text2 = LightTokens.text2, text3 = LightTokens.text3,
    bubble = LightTokens.bubble, ink = LightTokens.text, onInk = LightTokens.bg,
    success = LightTokens.success, warning = LightTokens.warning, danger = LightTokens.danger, isDark = false,
)

private fun darkColors(accent: Color?) = LunarisColors(
    accent = accent ?: DarkTokens.accent, onAccent = DarkTokens.accentFg,
    bg = DarkTokens.bg, surface = DarkTokens.surface, sidebar = DarkTokens.sidebar, card = DarkTokens.card,
    subtle = DarkTokens.hover.compositeOver(DarkTokens.bg),
    selected = DarkTokens.selected.compositeOver(DarkTokens.bg),
    line = DarkTokens.border, lineStrong = DarkTokens.borderStrong,
    text = DarkTokens.text, text2 = DarkTokens.text2, text3 = DarkTokens.text3,
    bubble = DarkTokens.bubble, ink = DarkTokens.text, onInk = DarkTokens.bg,
    success = DarkTokens.success, warning = DarkTokens.warning, danger = DarkTokens.danger, isDark = true,
)

/** 间距（与 design-tokens/tokens.json 的 space 一致）。 */
object Space {
    val s1 = 4.dp
    val s2 = 8.dp
    val s3 = 12.dp
    val s4 = 16.dp
    val s6 = 24.dp
    val s8 = 32.dp
    val s12 = 48.dp

    /** 移动端最小触控尺寸（Material / WCAG 48dp 标准） */
    val touch = 48.dp
}

/** 苹果式弹簧参数（duration + bounce）换算为 Compose spring。 */
object Springs {
    fun <T> of(duration: Float, bounce: Float): SpringSpec<T> {
        val stiffness = (2 * PI / duration).pow(2).toFloat()
        val damping = if (bounce >= 0) 1f - bounce else 1f / (bounce + 1f)
        return spring(dampingRatio = damping, stiffness = stiffness)
    }

    fun <T> default(): SpringSpec<T> = of(Motion.defaultDuration, Motion.defaultBounce)
    fun <T> press(): SpringSpec<T> = of(0.12f, 0f)
    fun <T> gesture(): SpringSpec<T> = of(Motion.gestureDuration, Motion.gestureBounce)
}

/**
 * 字体与 design-tokens/fonts 同源：无衬线 Inter、衬线 Newsreader（可变字体，OFL，许可在 assets/licenses）。
 * 中文自动回退系统字体。令牌里 font.weight 的 body 是 440；Android 的中文走系统字体，
 * 手机上偏细，所以正文用 500，其余各档相应往上取。
 */
@OptIn(ExperimentalTextApi::class)
private fun variable(res: Int, vararg weights: Int) = FontFamily(
    weights.map { w -> Font(res, FontWeight(w), variationSettings = FontVariation.Settings(FontVariation.weight(w))) },
)

private val Sans = variable(R.font.inter_variable, 400, 450, 500, 540, 560, 600, 650, 700)
val Serif = variable(R.font.newsreader_variable, 400, 450, 500, 540, 600, 700)
val Mono = FontFamily.Monospace

/** 大标题字体：纯西文用衬线（Claude 的品牌感），含中文时用系统无衬线（避免回退成宋体）。 */
fun displayFont(text: String): FontFamily = if (text.all { it.code < 128 }) Serif else Sans

/**
 * 参照 Claude 移动端的平衡排版层级：
 * 保持舒适易读的字号与留白比例，同时采用轻盈克制的字重（正文 Regular 400、标题 Medium/SemiBold 520–600），
 * 既不显得“老大粗”，也不显局促过小。
 */
private fun typography(body: FontFamily) = Typography(
    displaySmall = TextStyle(fontFamily = body, fontSize = 28.sp, lineHeight = 36.sp, fontWeight = FontWeight(400), letterSpacing = (-0.015).em),
    headlineLarge = TextStyle(fontFamily = body, fontSize = 25.sp, lineHeight = 32.sp, fontWeight = FontWeight(600), letterSpacing = (-0.02).em),
    headlineMedium = TextStyle(fontFamily = body, fontSize = 21.sp, lineHeight = 27.sp, fontWeight = FontWeight(600), letterSpacing = (-0.015).em),
    headlineSmall = TextStyle(fontFamily = body, fontSize = 19.sp, lineHeight = 25.sp, fontWeight = FontWeight(600), letterSpacing = (-0.01).em),
    titleLarge = TextStyle(fontFamily = body, fontSize = 18.5.sp, lineHeight = 24.sp, fontWeight = FontWeight(560), letterSpacing = (-0.01).em),
    titleMedium = TextStyle(fontFamily = body, fontSize = 16.5.sp, lineHeight = 22.sp, fontWeight = FontWeight(520)),
    titleSmall = TextStyle(fontFamily = body, fontSize = 15.sp, lineHeight = 20.sp, fontWeight = FontWeight(500)),
    bodyLarge = TextStyle(fontFamily = body, fontSize = 15.5.sp, lineHeight = 24.sp, fontWeight = FontWeight(400)),
    bodyMedium = TextStyle(fontFamily = body, fontSize = 14.sp, lineHeight = 20.sp, fontWeight = FontWeight(400)),
    bodySmall = TextStyle(fontFamily = body, fontSize = 12.5.sp, lineHeight = 17.sp, fontWeight = FontWeight(400), letterSpacing = 0.01.em),
    labelLarge = TextStyle(fontFamily = body, fontSize = 15.sp, lineHeight = 20.sp, fontWeight = FontWeight(520)),
    labelMedium = TextStyle(fontFamily = body, fontSize = 13.5.sp, lineHeight = 18.sp, fontWeight = FontWeight(480)),
    labelSmall = TextStyle(fontFamily = body, fontSize = 12.sp, lineHeight = 16.sp, fontWeight = FontWeight(450), letterSpacing = 0.01.em),
)

val LocalLunarisColors = staticCompositionLocalOf { lightColors(null) }

object LunarisTheme {
    val colors: LunarisColors
        @Composable @ReadOnlyComposable get() = LocalLunarisColors.current
}

/** 解析后台配置的品牌色（#RRGGBB）；格式不对时用令牌默认值。 */
fun parseAccent(hex: String?): Color? {
    if (hex == null || !Regex("^#[0-9a-fA-F]{6}$").matches(hex)) return null
    return Color(0xFF000000 or hex.substring(1).toLong(16))
}

@Composable
fun LunarisTheme(accent: Color? = null, dark: Boolean = isSystemInDarkTheme(), serifBody: Boolean = false, content: @Composable () -> Unit) {
    val colors = remember(accent, dark) { if (dark) darkColors(accent) else lightColors(accent) }
    val scheme = if (dark) {
        darkColorScheme(
            primary = colors.accent, onPrimary = colors.onAccent, background = colors.bg, onBackground = colors.text,
            surface = colors.surface, onSurface = colors.text, onSurfaceVariant = colors.text2, error = colors.danger,
            surfaceContainerLowest = colors.bg, surfaceContainerLow = colors.sidebar, surfaceContainer = colors.card,
            surfaceContainerHigh = colors.subtle, surfaceContainerHighest = colors.selected,
            surfaceVariant = colors.subtle, outline = colors.lineStrong, outlineVariant = colors.line,
        )
    } else {
        lightColorScheme(
            primary = colors.accent, onPrimary = colors.onAccent, background = colors.bg, onBackground = colors.text,
            surface = colors.surface, onSurface = colors.text, onSurfaceVariant = colors.text2, error = colors.danger,
            surfaceContainerLowest = colors.bg, surfaceContainerLow = colors.sidebar, surfaceContainer = colors.card,
            surfaceContainerHigh = colors.subtle, surfaceContainerHighest = colors.selected,
            surfaceVariant = colors.subtle, outline = colors.lineStrong, outlineVariant = colors.line,
        )
    }
    CompositionLocalProvider(LocalLunarisColors provides colors) {
        MaterialTheme(colorScheme = scheme, typography = remember(serifBody) { typography(if (serifBody) Serif else Sans) }, content = content)
    }
}
