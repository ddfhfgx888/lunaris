package app.lunaris.ui.chat

import app.lunaris.i18n.tr
import java.time.DayOfWeek
import java.time.LocalDateTime

/**
 * 首页空状态问候语语料库（与 Web / 桌面端 packages/ui/src/lib/greetings.ts 保持一致，参考 Claude.ai 问候风格）：
 * 6 个自然时段 + 星期/周末感知 + 通用常青开场 + 编程模式专属语料。
 */
object Greetings {
    private val slotCorpus: Map<String, List<String>> = mapOf(
        "lateNight" to listOf(
            tr("夜深了"),
            tr("夜深了，{name}"),
            tr("夜猫子上线了，{name}"),
            tr("这么晚了，还在忙什么？"),
            tr("深夜的灵感，值得记下来"),
            tr("还没睡呀，{name}"),
            tr("万籁俱寂，正好静心思考"),
            tr("熬夜赶工中？我陪你"),
            tr("夜色正浓，有什么想聊的？"),
            tr("深夜开工，先从哪里切入？"),
            tr("凌晨的思路往往最清澈"),
            tr("夜深人静，慢慢想就好"),
            tr("灯还亮着，今晚想推进什么？"),
            tr("深夜模式，随时待命"),
        ),
        "earlyMorning" to listOf(
            tr("早安，{name}"),
            tr("起得真早，{name}"),
            tr("清晨好，今天从哪件事开始？"),
            tr("早起的人，今天有什么计划？"),
            tr("新的一天，一切就绪"),
            tr("晨光正好，想先处理什么？"),
            tr("早安，先理一理今天的思路？"),
            tr("刚泡好咖啡？我们随时开始"),
            tr("早上好，今天想推进点什么？"),
            tr("清晨的头脑最清爽"),
            tr("新一天开始了，从哪里入手？"),
        ),
        "morning" to listOf(
            tr("早上好，{name}"),
            tr("上午好，今天有什么安排？"),
            tr("又见面了，{name}"),
            tr("精力正充沛，先攻克哪一项？"),
            tr("{weekday}上午，想做点什么？"),
            tr("一切就绪，随时可以开始"),
            tr("上午好，有什么想法想聊聊？"),
            tr("开新坑，还是接着上次继续？"),
            tr("早上好，今天要解决什么问题？"),
            tr("把今天最重要的事拆一拆吧"),
            tr("上午状态不错，从哪儿切入？"),
        ),
        "noon" to listOf(
            tr("中午好，{name}"),
            tr("午休间隙，想到什么新点子了吗？"),
            tr("半天过去了，进展还顺利吗？"),
            tr("午间小憩后，下午打算做什么？"),
            tr("中午好，需要我帮着整理一下吗？"),
            tr("趁着午后，把灵感落下来吧"),
            tr("午间好，有什么我可以搭把手的？"),
        ),
        "afternoon" to listOf(
            tr("下午好，{name}"),
            tr("下午好，今天进展如何？"),
            tr("午后时光，想一起打磨什么？"),
            tr("回来继续了，{name}"),
            tr("有什么卡壳的地方，我们一起看"),
            tr("下午的专注时刻，从哪里开始？"),
            tr("{weekday}下午，有什么新念头？"),
            tr("手头的事情，需要搭把手吗？"),
            tr("下午好，继续推进还是换个思路？"),
            tr("随时待命，想聊点什么？"),
            tr("喝口水，我们接着往下走"),
        ),
        "evening" to listOf(
            tr("晚上好，{name}"),
            tr("今晚想聊点什么？"),
            tr("忙碌了一天，晚上好，{name}"),
            tr("晚间时刻，有灵感来了吗？"),
            tr("夜幕降临，适合静心写点东西"),
            tr("晚上好，是收尾还是开个新思路？"),
            tr("今晚有什么想探索的？"),
            tr("{weekday}的夜晚，慢慢聊"),
            tr("晚上好，随时可以开始"),
            tr("一天快结束了，还有什么想梳理的？"),
            tr("晚风正好，今天想聊什么？"),
        ),
    )

    private val dayCorpus: Map<DayOfWeek, List<String>> = mapOf(
        DayOfWeek.SUNDAY to listOf(
            tr("周日愉快，{name}"),
            tr("周日时光，适合慢下来想想新点子"),
            tr("周末还没结束，想聊点轻松的吗？"),
            tr("周日好，为下周做点准备还是随心探索？"),
        ),
        DayOfWeek.MONDAY to listOf(
            tr("周一好，{name}"),
            tr("新的一周开始了，先定个重点？"),
            tr("周一开工，需要帮忙梳理待办吗？"),
            tr("稳住节奏，周一我们一步步来"),
            tr("新一周的起点，今天先搞定什么？"),
        ),
        DayOfWeek.WEDNESDAY to listOf(
            tr("周三了，这周已经过半"),
            tr("周中好，{name}，进展还顺利吗？"),
            tr("周三正好复盘一下，接下来先做什么？"),
        ),
        DayOfWeek.FRIDAY to listOf(
            tr("周五快乐，{name}"),
            tr("终于到周五了，今天先收哪份尾？"),
            tr("周五好，把这周最后几件事漂亮收官"),
            tr("周末在望，有什么收尾工作交给我？"),
        ),
        DayOfWeek.SATURDAY to listOf(
            tr("周末愉快，{name}"),
            tr("周末好，是放松一下，还是折腾点有趣的项目？"),
            tr("难得的周末，想聊点轻松的还是深度思考？"),
            tr("自由的周末，有什么突发奇想吗？"),
        ),
    )

    private val universalCorpus: List<String> = listOf(
        tr("今天想一起做点什么？"),
        tr("脑海里有什么想法？"),
        tr("很高兴再见到你，{name}"),
        tr("我们从哪里开始？"),
        tr("有什么我可以帮你的？"),
        tr("准备好了，{name}"),
        tr("想探索点什么新鲜事？"),
        tr("说说你的想法，我们一起推演"),
        tr("遇到什么有趣的问题了吗？"),
        tr("起草、分析，还是随便聊聊？"),
        tr("有新灵感了，还是继续上次的？"),
        tr("想好下一步了吗？随时告诉我"),
        tr("把复杂的问题交给我一起拆解"),
        tr("我在，今天聊点什么？"),
    )

    private val codeCorpus: List<String> = listOf(
        tr("今天想构建什么？"),
        tr("准备写点什么，{name}？"),
        tr("开个新项目，还是修个棘手的 Bug？"),
        tr("工作区已就绪，从哪个文件开始？"),
        tr("说说需求，我们一起把它落地"),
        tr("重构、调试，还是从零搭原型？"),
        tr("代码上下文已就位，随时开工"),
        tr("把想法变成可运行的代码"),
        tr("遇到报错了吗？贴过来一起看"),
        tr("想先写计划，还是直接动手改？"),
    )

    private val weekdayName = mapOf(
        DayOfWeek.MONDAY to tr("周一"),
        DayOfWeek.TUESDAY to tr("周二"),
        DayOfWeek.WEDNESDAY to tr("周三"),
        DayOfWeek.THURSDAY to tr("周四"),
        DayOfWeek.FRIDAY to tr("周五"),
        DayOfWeek.SATURDAY to tr("周六"),
        DayOfWeek.SUNDAY to tr("周日"),
    )

    private fun friendlyName(displayName: String?, email: String?): String {
        val dn = displayName?.trim().orEmpty()
        if (dn.isNotEmpty() && dn.length <= 16 && !dn.all { it.isDigit() }) return dn
        val local = email?.substringBefore('@')?.trim().orEmpty()
        if (local.length in 2..12 && !local.all { it.isDigit() } && local.matches(Regex("^[a-zA-Z\\u4e00-\\u9fa5][a-zA-Z0-9_\\u4e00-\\u9fa5-]*$"))) {
            return local
        }
        return ""
    }

    /**
     * 解析首页问候语使用的称呼（与 Web / 桌面端 packages/ui/src/lib/greetings.ts 保持一致）：
     * 1. 若用户关闭了「首页显示称呼」，返回空串（只显示不带称呼的问候语）；
     * 2. 优先使用专门配置的「首页显示称呼」；
     * 3. 其次使用个性化里的「日常称呼」；
     * 4. 最后回落到账号昵称或邮箱前缀。
     */
    fun resolveGreetingName(
        greetingName: String? = null,
        nickname: String? = null,
        showGreetingName: Boolean = true,
        displayName: String? = null,
        email: String? = null,
    ): String {
        if (!showGreetingName) return ""
        val gn = greetingName?.trim().orEmpty()
        if (gn.isNotEmpty() && gn.length <= 30) return gn
        val nn = nickname?.trim().orEmpty()
        if (nn.isNotEmpty() && nn.length <= 30) return nn
        return friendlyName(displayName, email)
    }

    /** 供「设置 → 个性化」展示首页问候实时预览。 */
    fun preview(
        greetingName: String? = null,
        nickname: String? = null,
        showGreetingName: Boolean = true,
        displayName: String? = null,
        email: String? = null,
    ): String {
        val name = resolveGreetingName(greetingName, nickname, showGreetingName, displayName, email)
        return if (name.isNotEmpty()) tr("很高兴再见到你，{0}", name) else tr("今天想一起做点什么？")
    }

    fun pick(
        code: Boolean = false,
        temporary: Boolean = false,
        greetingName: String? = null,
        nickname: String? = null,
        showGreetingName: Boolean = true,
        displayName: String? = null,
        email: String? = null,
        now: LocalDateTime = LocalDateTime.now(),
    ): String {
        if (temporary) return tr("临时对话")
        val h = now.hour
        val dow = now.dayOfWeek
        val wd = weekdayName[dow].orEmpty()
        val name = resolveGreetingName(greetingName, nickname, showGreetingName, displayName, email)

        val raw = mutableListOf<String>()
        if (code) {
            raw += codeCorpus
            if (h < 5) raw += listOf(tr("深夜还在写代码？我陪你"), tr("夜深了，先解完这个 Bug 就休息吧"))
            else if (h < 9) raw += tr("早起写代码，思路最清晰")
        } else {
            val slot = when {
                h < 5 -> "lateNight"
                h < 9 -> "earlyMorning"
                h < 12 -> "morning"
                h < 14 -> "noon"
                h < 18 -> "afternoon"
                else -> "evening"
            }
            val lines = slotCorpus[slot].orEmpty()
            raw += lines
            raw += lines
            dayCorpus[dow]?.let { raw += it }
            raw += universalCorpus
        }

        val candidates = raw.mapNotNull { tpl ->
            if (tpl.contains("{name}") && name.isEmpty()) null
            else tpl.replace("{name}", name).replace("{weekday}", wd)
        }
        return if (candidates.isEmpty()) tr("有什么我可以帮你的？") else candidates.random()
    }
}
