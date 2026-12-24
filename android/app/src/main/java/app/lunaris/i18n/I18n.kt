package app.lunaris.i18n

import android.content.Context
import android.content.Intent
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import java.util.Locale

/**
 * 界面语言。代码里写中文，resources/i18n_en.json 以中文原文为键；占位符写 {0}、{1}。
 * 没有调用 [init]（单元测试）时保持中文。
 */
object I18n {
    private const val PREFS = "lunaris_i18n"
    private const val KEY = "lang"

    /** "system" | "zh" | "en" */
    var choice: String = "system"
        private set

    /** 实际使用的语言："zh" 或 "en" */
    var lang: String = "zh"
        private set

    val acceptLanguage: String get() = if (lang == "en") "en" else "zh-CN"

    internal val en: Map<String, String> by lazy {
        val text = I18n::class.java.getResourceAsStream("/i18n_en.json")?.bufferedReader()?.use { it.readText() } ?: "{}"
        Json.parseToJsonElement(text).jsonObject.mapValues { it.value.jsonPrimitive.content }
    }

    fun resolve(choice: String, systemLanguage: String): String =
        if (choice == "zh" || choice == "en") choice else if (systemLanguage == "zh") "zh" else "en"

    fun init(context: Context) {
        choice = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getString(KEY, "system") ?: "system"
        lang = resolve(choice, Locale.getDefault().language)
    }

    /** 保存选择并重启应用：很多文案在类加载时就取好了，重启最可靠。 */
    fun setChoice(context: Context, value: String) {
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putString(KEY, value).commit()
        val launch = context.packageManager.getLaunchIntentForPackage(context.packageName)?.component ?: return
        context.startActivity(Intent.makeRestartActivityTask(launch))
        Runtime.getRuntime().exit(0)
    }

    internal fun translate(zh: String, english: Boolean, args: Array<out Any?>): String {
        var s = if (english) en[zh] ?: zh else zh
        args.forEachIndexed { i, a ->
            if (english && a.toString() == "1") s = singular(s, i)
            s = s.replace("{$i}", a.toString())
        }
        return s
    }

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

fun tr(zh: String, vararg args: Any?): String = I18n.translate(zh, I18n.lang == "en", args)
