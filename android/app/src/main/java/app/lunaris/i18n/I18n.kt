package app.lunaris.i18n

import android.content.Context
import android.content.Intent
import android.content.res.Configuration
import android.os.Build
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import java.util.Locale

/**
 * 界面多语言。代码里写中文，resources/i18n_<code_lower>.json 以中文原文为键；占位符写 {0}、{1}。
 * 支持 8 种语言（zh-CN、zh-TW、en、ja、ko、fr、de、es）与“跟随系统”自动检测。
 * 没有调用 [init]（单元测试）时保持简体中文。
 */
object I18n {
    private const val PREFS = "lunaris_i18n"
    private const val KEY = "lang"

    data class LangInfo(val id: String, val label: String, val acceptLanguage: String, val resource: String?)

    val supported: List<LangInfo> = listOf(
        LangInfo("zh-CN", "简体中文", "zh-CN", null),
        LangInfo("zh-TW", "繁體中文", "zh-TW", "/i18n_zh_tw.json"),
        LangInfo("en", "English", "en-US", "/i18n_en.json"),
        LangInfo("ja", "日本語", "ja-JP", "/i18n_ja.json"),
        LangInfo("ko", "한국어", "ko-KR", "/i18n_ko.json"),
        LangInfo("fr", "Français", "fr-FR", "/i18n_fr.json"),
        LangInfo("de", "Deutsch", "de-DE", "/i18n_de.json"),
        LangInfo("es", "Español", "es-ES", "/i18n_es.json"),
    )

    private val byId: Map<String, LangInfo> = supported.associateBy { it.id }

    /** "system" | "zh-CN" | "zh-TW" | "en" | "ja" | "ko" | "fr" | "de" | "es" */
    var choice: String by mutableStateOf("system")
        private set

    /** 实际生效的语言代码（受支持的 LangInfo.id 之一） */
    var lang: String by mutableStateOf("zh-CN")
        private set

    /** 当前检测到的系统语言代码 */
    var detectedSystemLang: String by mutableStateOf("zh-CN")
        private set

    val acceptLanguage: String get() = byId[lang]?.acceptLanguage ?: "en-US"

    fun labelOf(id: String): String = byId[id]?.label ?: id

    private val cache = java.util.concurrent.ConcurrentHashMap<String, Map<String, String>>()

    internal fun loadDict(langId: String): Map<String, String> {
        val res = byId[langId]?.resource ?: return emptyMap()
        return cache.getOrPut(langId) {
            val text = I18n::class.java.getResourceAsStream(res)?.bufferedReader()?.use { it.readText() } ?: "{}"
            Json.parseToJsonElement(text).jsonObject.mapValues { it.value.jsonPrimitive.content }
        }
    }

    internal val en: Map<String, String> get() = loadDict("en")

    /** 将 BCP-47 标签或旧代码（如 "zh", "zh-Hant-TW", "zh_HK", "ja-JP"）映射为受支持的语言 ID。 */
    fun matchLocaleTag(raw: String?): String? {
        if (raw.isNullOrBlank()) return null
        val tag = raw.trim().lowercase(Locale.ROOT).replace('_', '-')
        if (tag == "zh-tw" || tag == "zh-hk" || tag == "zh-mo" || tag.startsWith("zh-hant") ||
            (tag.startsWith("zh-") && (tag.contains("-tw") || tag.contains("-hk") || tag.contains("-mo")))) {
            return "zh-TW"
        }
        if (tag == "zh" || tag.startsWith("zh-")) return "zh-CN"
        if (tag == "ja" || tag.startsWith("ja-")) return "ja"
        if (tag == "ko" || tag.startsWith("ko-")) return "ko"
        if (tag == "fr" || tag.startsWith("fr-")) return "fr"
        if (tag == "de" || tag.startsWith("de-")) return "de"
        if (tag == "es" || tag.startsWith("es-")) return "es"
        if (tag == "en" || tag.startsWith("en-")) return "en"
        return null
    }

    /** 兼容旧版存储的 "zh" 值并规范化 choice。 */
    fun normalizeChoice(raw: String?): String {
        if (raw.isNullOrBlank() || raw == "system") return "system"
        return matchLocaleTag(raw) ?: "system"
    }

    fun resolve(choice: String, systemLocales: List<String>): String {
        val norm = normalizeChoice(choice)
        if (norm != "system") return norm
        for (tag in systemLocales) {
            matchLocaleTag(tag)?.let { return it }
        }
        return "en"
    }

    /** 兼容单字符串重载（供单测与简单调用）。 */
    fun resolve(choice: String, systemLanguage: String): String = resolve(choice, listOf(systemLanguage))

    private fun readSystemLocales(config: Configuration?): List<String> {
        val out = mutableListOf<String>()
        if (config != null) {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
                val list = config.locales
                for (i in 0 until list.size()) {
                    val loc = list[i]
                    if (loc != null) out += loc.toLanguageTag()
                }
            } else {
                @Suppress("DEPRECATION")
                config.locale?.let { out += it.toLanguageTag() }
            }
        }
        out += Locale.getDefault().toLanguageTag()
        return out
    }

    fun init(context: Context) {
        val saved = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getString(KEY, "system")
        choice = normalizeChoice(saved)
        val sys = readSystemLocales(context.resources?.configuration)
        detectedSystemLang = resolve("system", sys)
        lang = resolve(choice, sys)
    }

    /** 系统语言切换（onConfigurationChanged）时刷新自动检测结果；若实际语言变了则更新。 */
    fun onSystemConfigChanged(config: Configuration) {
        val sys = readSystemLocales(config)
        detectedSystemLang = resolve("system", sys)
        if (choice == "system") {
            lang = detectedSystemLang
        }
    }

    /** 保存选择：若实际生效语言不变（例如中文系统下从 简体中文 切到 跟随系统）则直接更新选中态，不强杀重启。 */
    fun setChoice(context: Context, value: String) {
        val norm = normalizeChoice(value)
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putString(KEY, norm).commit()
        val sys = readSystemLocales(context.resources?.configuration)
        detectedSystemLang = resolve("system", sys)
        val nextLang = resolve(norm, sys)
        choice = norm
        if (nextLang == lang) return
        lang = nextLang
        val launch = context.packageManager.getLaunchIntentForPackage(context.packageName)?.component ?: return
        context.startActivity(Intent.makeRestartActivityTask(launch))
        Runtime.getRuntime().exit(0)
    }

    internal fun translateFor(zh: String, langId: String, args: Array<out Any?>): String {
        var s = when (langId) {
            "zh-CN" -> zh
            else -> loadDict(langId)[zh] ?: if (langId != "zh-TW") loadDict("en")[zh] ?: zh else zh
        }
        val english = langId == "en"
        args.forEachIndexed { i, a ->
            if (english && a.toString() == "1") s = singular(s, i)
            s = s.replace("{$i}", a.toString())
        }
        return s
    }

    internal fun translate(zh: String, english: Boolean, args: Array<out Any?>): String =
        translateFor(zh, if (english) "en" else "zh-CN", args)

    private val notPlural = setOf("is", "has", "was", "does", "this", "plus", "less", "as")

    /** 数量为 1 时把占位符后面的名词改成单数：{0} people → {0} person，{0} linked chats → {0} linked chat。 */
    private fun singular(s: String, i: Int): String =
        Regex("(\\{$i\\}(?: [a-z]+)?? )(people|[a-z]+s)\\b").replace(s) { m ->
            val w = m.groupValues[2]
            m.groupValues[1] + when {
                w in notPlural -> w
                w == "people" -> "person"
                w.endsWith("ies") -> w.dropLast(3) + "y"
                w.endsWith("ches") || w.endsWith("shes") || w.endsWith("sses") || w.endsWith("xes") -> w.dropLast(2)
                else -> w.dropLast(1)
            }
        }
}

fun tr(zh: String, vararg args: Any?): String = I18n.translateFor(zh, I18n.lang, args)
