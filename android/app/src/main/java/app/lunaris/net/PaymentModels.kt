package app.lunaris.net

import kotlinx.serialization.Serializable

/** 购买页的一项商品（`GET /payments/store`）。金额一律显示服务端给的 `pay` / `price`，不自己算。 */
@Serializable
data class StoreItem(
    val id: String,
    val kind: String = "",
    val name: String = "",
    val description: String = "",
    val planName: String = "",
    val planDays: Int = 0,
    val price: String = "",
    val pay: String = "",
    val payCents: Long = 0,
    val priceCents: Long = 0,
    val listPriceCents: Long? = null,
    val firstOrder: Boolean = false,
    val purchased: Int = 0,
    val limitReached: Boolean = false,
    val soldOut: Boolean = false,
    val effect: String = "",
)

@Serializable
data class StoreResp(
    val available: Boolean = false,
    val methods: List<String> = emptyList(),
    val items: List<StoreItem> = emptyList(),
    val notice: String = "",
    val orderExpireMinutes: Int = 30,
)

@Serializable
data class PayOrders(val data: List<PayOrder> = emptyList())

@Serializable
data class OrderReq(val itemId: String, val method: String, val device: String = "mobile")

@Serializable
data class PayOrder(
    val id: String = "",
    val outTradeNo: String = "",
    val status: String = "pending",
    val method: String = "",
    val itemName: String = "",
    val amount: String = "",
    val expiresAt: String = "",
    val payUrl: String? = null,
    val qrcode: String? = null,
    val urlscheme: String? = null,
    val message: String? = null,
    /** 可能已经收到钱，正等管理员核对：停止等待，不要让用户再付 */
    val underReview: Boolean = false,
)
