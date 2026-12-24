package app.lunaris.net

/** 平台是否启用套餐与计费（bootstrap.billing.enabled），读取 bootstrap 时更新；给拿不到 Compose 环境的文案用。 */
object Billing {
    @Volatile var on: Boolean = true
}

/** 功能没开放时的提示：没启用计费的平台上不提“套餐”。 */
fun planText(withPlan: String, withoutPlan: String, billingOn: Boolean = Billing.on): String = if (billingOn) withPlan else withoutPlan
