# API 变更说明 / API changes

完整契约见 [openapi.yaml](openapi.yaml)，WebSocket 见 [ws.md](ws.md)。
代码注释里的“api/CHANGES.md 第 N 节”和部分 `docs/*.md` 指向开源前的内部开发记录，没有随仓库发布。
Section numbers in code comments refer to an internal development log that is not published.

## 首个开源版本 / First open-source release

* 新增官网（首页、功能、套餐、下载、团队，中英文），随网页一起构建，由后端放在站点根路径。`GET /site/plans` 是公开的官网套餐接口；`GET / PATCH /platform/plans` 新增 `site`，`PUT /platform/plans/site-order` 调整顺序；设置 `website = {"enabled": false}` 关闭官网，根路径直接进入应用。升级后预置的六档套餐默认出现在官网上（含已填写的参考月价），自建套餐默认不出现。
* `GET /site/plans` 带上团队套餐：`audience=team`、`perSeat`、`seatMin`、`seatMax`，价格来自每席位价格与付款周期（`month` / `year`）；没有设置价格时为 `contact`。预置的团队套餐默认出现在官网上。
* `GET /bootstrap` 的 `billing` 新增 `enabled`。为 `false` 时客户端不显示套餐、升级、购买与配额入口；服务端不列出付款方式、不接受新订单（503 `pay.unavailable`），已付款的旧订单照常入账。
* **行为变更：短用量窗口统一为 5 小时**（此前服务端按 7 小时判断）；长窗口仍为 7 天。两者都是滚动窗口，判断、统计与提示取自同一组常量。升级后 5 小时额度恢复得更快。
* **行为变更：内网地址保护覆盖模型调用**。对话、`/v1`、标题、向量化、朗读与听写访问内网、本机或 Docker 地址时会被拒绝，除非设置 `LUNARIS_ALLOW_PRIVATE_NET=1`。用局域网模型服务的部署，升级前请先加上它。
* 网关退款结果不明（超时、断线）时订单停在 `refunding` 并标为未确认，不会自动或直接重发；管理员核对后用 `resolution`（`done` / `resend`）收尾。
* 模型调用最多跟随 3 次重定向，跳到其他主机时不再携带密钥头。
* `/v1` 遇到上游 401 / 402 / 403 时返回通用提示，不再转述上游原文。
* 自部署时 `/login`、`/invite/…`、`/share/…` 等地址跳转到 `/app/…` 并保留查询参数。
* 没有启用计费时，OpenRouter 渠道导入的模型直接启用，不再要求先定价。
* 沙箱 agent 新增环境变量 `LUNARIS_SANDBOX_DNS`（公网 IP，逗号分隔）与 `LUNARIS_SANDBOX_DNS_TCP=1`（用 TCP 查询），安装脚本会自动实测并写入。
