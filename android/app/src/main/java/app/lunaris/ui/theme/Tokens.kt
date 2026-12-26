// 自动生成，请勿手改：运行 `task tokens`
package app.lunaris.ui.theme

import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.ui.graphics.Color

object LightTokens {
    val accent = Color(0xFFD97757)
    val accentFg = Color(0xFFFFFFFF)
    val team = Color(0xFF2F6690)
    val bg = Color(0xFFFFFFFF)
    val surface = Color(0xFFFFFFFF)
    val sidebar = Color(0xFFF8F8F8)
    val border = Color(0x14000000)
    val hover = Color(0x0A000000)
    val bubble = Color(0xFFF4F4F4)
    val text = Color(0xFF1F1E1D)
    val text2 = Color(0xFF5F5D59)
    val text3 = Color(0xFF7A7772)
    val success = Color(0xFF2E7D32)
    val warning = Color(0xFFB45309)
    val danger = Color(0xFFC62828)
    val glassThick = Color(0xFFF8F8F8)
    val glassMid = Color(0xFFFFFFFF)
    val glassThin = Color(0xFFFFFFFF)
    val glassEdge = Color(0x14000000)
    val borderStrong = Color(0x26000000)
    val selected = Color(0x0F000000)
    val card = Color(0xFFF8F8F8)
    val linkBg = Color(0xFFEBF2FA)
    val link = Color(0xFF1757AC)
    val black = Color(0xFF1F1E1D)
}

object DarkTokens {
    val accent = Color(0xFFE08A6A)
    val accentFg = Color(0xFF1A1A1A)
    val team = Color(0xFF86B6D9)
    val bg = Color(0xFF262624)
    val surface = Color(0xFF30302E)
    val sidebar = Color(0xFF1F1E1D)
    val border = Color(0x1CFFFFFF)
    val hover = Color(0x11FFFFFF)
    val bubble = Color(0xFF383733)
    val text = Color(0xFFECEBE6)
    val text2 = Color(0xFFA8A6A0)
    val text3 = Color(0xFF807E78)
    val success = Color(0xFF4CAF50)
    val warning = Color(0xFFF59E0B)
    val danger = Color(0xFFF04438)
    val glassThick = Color(0xFF1F1E1D)
    val glassMid = Color(0xFF30302E)
    val glassThin = Color(0xFF30302E)
    val glassEdge = Color(0x1CFFFFFF)
    val borderStrong = Color(0x2EFFFFFF)
    val selected = Color(0x1CFFFFFF)
    val card = Color(0xFF2B2B29)
    val linkBg = Color(0xFF243447)
    val link = Color(0xFF7FB3F0)
    val black = Color(0xFFECEBE6)
}

object Radius {
    const val button = 999
    const val card = 12
    const val input = 20
    const val panel = 16
    const val dialog = 16
    const val pill = 999
}

object Motion {
    const val defaultDuration = 0.2f
    const val defaultBounce = 0f
    const val gestureDuration = 0.3f
    const val gestureBounce = 0.12f
    const val pressScale = 0.97f
    const val durPress = 100
    const val durFast = 150
    const val durNormal = 200
    const val durSlow = 280
    const val durDrawer = 360
    const val durToast = 320
    val easeOut = CubicBezierEasing(0.23f, 1f, 0.32f, 1f)
    val easeInOut = CubicBezierEasing(0.77f, 0f, 0.175f, 1f)
    val easeDrawer = CubicBezierEasing(0.32f, 0.72f, 0f, 1f)
    val easePage = CubicBezierEasing(0.2f, 0f, 0f, 1f)
}
