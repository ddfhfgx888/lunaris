package app.lunaris.net

import app.lunaris.i18n.tr

/** 项目设置里关掉 Code 环境：请求体必须带上 code: null。 */
internal fun withoutCode(body: kotlinx.serialization.json.JsonObject) =
    kotlinx.serialization.json.JsonObject(body + ("code" to kotlinx.serialization.json.JsonNull))

/** 手机本地出的问题（相册、文件），文案可以直接给用户看。 */
class LocalException(message: String) : Exception(message)

class ApiException(val status: Int, val code: String, message: String) : Exception(message)

/** 给界面显示的错误文案。 */
fun Throwable.userMessage(): String = when (this) {
    is ApiException -> when {
        code == "auth.invalid_password" -> tr("旧密码不正确")
        code == "auth.rate_limited" -> (message ?: tr("尝试次数太多")) + tr("，请稍后再试")
        code == "plan.limit_reached" -> (message ?: tr("已达到套餐上限")) + tr("，升级套餐或清理后再试")
        code == "plan.concurrency" -> tr("同时进行的生成数已达套餐上限，等进行中的回复结束后再试")
        code == "auth.turnstile_failed" -> tr("人机校验未通过，请重试")
        code == "auth.code_too_frequent" -> tr("获取验证码太频繁，请稍后再试")
        code == "auth.code_attempts_exceeded" -> tr("验证码错误次数过多，请重新获取")
        code == "rate.limited" -> tr("请求太频繁，请稍后再试")
        else -> message ?: tr("请求失败")
    }
    is LocalException -> message ?: tr("请求失败")
    is kotlinx.serialization.SerializationException -> tr("服务器返回的数据格式和客户端不一致（{0}）", (message ?: "").lineSequence().first().take(100))
    is java.net.UnknownHostException -> tr("无法连接服务器，请检查地址或网络")
    is java.net.ConnectException -> tr("无法连接服务器")
    is java.net.SocketTimeoutException -> tr("连接超时")
    else -> tr("网络错误")
}
