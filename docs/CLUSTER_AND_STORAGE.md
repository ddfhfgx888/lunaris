# Lunaris 多集群部署、负载均衡、异步处理与对象存储指南

本文档说明如何将 Lunaris 从单机部署平滑扩展至**多节点 / 多集群高可用架构**，并配置 **Amazon S3、Cloudflare R2、阿里云 OSS、腾讯云 COS、MinIO、Backblaze B2** 等主流对象存储以及完整**视频生成**能力。

---

## 1. 对象存储配置（S3 / Cloudflare R2 / OSS / COS / MinIO）

Lunaris 内置原生 Go AWS Signature Version 4 (`server/internal/storage`)，**无第三方重依赖**，同时支持**管理后台热配置（加密落库 + 全集群自动热重载）**与**环境变量配置**。

### 支持的厂商与默认行为

| `provider` | 厂商 | 默认 Region | 寻址模式 | Endpoint 格式 |
| --- | --- | --- | --- | --- |
| `local` | 本地磁盘（默认） | — | — | `LUNARIS_MEDIA_DIR` / `LUNARIS_STORAGE_DIR` |
| `aws_s3` | Amazon S3 | `us-east-1` | Virtual-Hosted | `https://s3.<region>.amazonaws.com` |
| `cloudflare_r2` | Cloudflare R2 | `auto` | Path-Style | 填写 `accountId` 自动拼装 `https://<account_id>.r2.cloudflarestorage.com` |
| `aliyun_oss` | 阿里云 OSS (S3 兼容) | `cn-hangzhou` | Virtual-Hosted | `https://oss-<region>.aliyuncs.com` |
| `tencent_cos` | 腾讯云 COS (S3 兼容) | `ap-guangzhou` | Virtual-Hosted | `https://cos.<region>.myqcloud.com` |
| `minio` | MinIO / 自建 S3 | `us-east-1` | Path-Style | `https://minio.example.com` |
| `b2` | Backblaze B2 | `us-west-004` | Path-Style | `https://s3.<region>.backblazeb2.com` |
| `s3_custom` | 华为 OBS / Spaces / Wasabi 等 | `us-east-1` | 可选 | 自定义 S3v4 Endpoint |

### 推荐配置方式

1. **管理后台在线配置（推荐）**：进入 `管理后台 → 系统 → 对象存储`，选择厂商、填写 Bucket / Key（Cloudflare R2 可直接填 Account ID），点击 **「测试连接与读写权限」** 验证 Put/Head/Delete 探针通过后保存，集群内所有节点会通过 PostgreSQL `NOTIFY` 毫秒级热重载。
2. **环境变量配置**（适合 Docker / Kubernetes）：
   ```env
   LUNARIS_STORAGE_PROVIDER=cloudflare_r2
   LUNARIS_STORAGE_BUCKET=lunaris-media
   LUNARIS_STORAGE_REGION=auto
   LUNARIS_STORAGE_ACCOUNT_ID=your_cloudflare_account_id
   LUNARIS_STORAGE_ACCESS_KEY=your_r2_access_key_id
   LUNARIS_STORAGE_SECRET_KEY=your_r2_secret_access_key
   LUNARIS_STORAGE_PREFIX=prod
   LUNARIS_STORAGE_PUBLIC_URL=https://cdn.example.com
   LUNARIS_STORAGE_FORCE_PATH_STYLE=true
   LUNARIS_STORAGE_PRESIGN_REDIRECT=true
   LUNARIS_STORAGE_LOCAL_FALLBACK=true
   ```
   - `LUNARIS_STORAGE_PRESIGN_REDIRECT=true`：视频播放与安装包下载直接 302 分流至预签名 URL 或 Cloudflare R2 自定义 CDN，显著节省源站带宽。
   - `LUNARIS_STORAGE_LOCAL_FALLBACK=true`：从本地迁移至对象存储期间，历史本地文件自动兜底可读，零停机迁移。

---

## 2. 多集群部署、负载均衡与分布式异步处理

### 节点角色拆分 (`LUNARIS_NODE_ROLE`)
- `all`（默认）：单机或小型集群，同时承载 HTTP/SSE API 与异步后台任务。
- `api`：纯无状态 API 节点（`cmd/backend`），只负责处理用户请求、流式输出与入队任务，适合配合负载均衡与 Kubernetes HPA 弹性扩缩。
- `worker`：独立异步 Worker 节点（`cmd/worker`，二进制 `lunaris-worker`），专门消费 `async_jobs`、轮询长耗时视频生成任务与执行集群级维护。

### 分布式协同机制（零强制 Redis 依赖）
- **分布式异步队列 (`async_jobs`)**：基于 PostgreSQL `SELECT ... FOR UPDATE SKIP LOCKED` 原子认领，支持优先级、幂等键、租约过期自动回收、指数退避重试与死信队列；可在 `管理后台 → 系统 → 集群与队列` 实时查看节点拓扑、队列积压并一键重试死信任务。
- **Leader 选主**：使用 PostgreSQL Advisory Lock（`pg_try_advisory_lock`）保证多副本下支付对账、定时任务、上游价格同步、续费提醒等单例巡检永远只由 1 个节点执行，Leader 宕机后秒级自动切换。
- **跨节点实时事件总线**：基于 PostgreSQL `LISTEN / NOTIFY`（`lunaris_cluster_events`），支持跨节点即时唤醒异步任务、跨节点取消进行中的视频生成以及存储配置全集群热重载。
- **负载均衡健康探针与零中断摘流**：
  - Liveness：`GET /api/v1/healthz`
  - Readiness：`GET /api/v1/readyz`（收到 `SIGTERM` 时立即进入 `draining` 状态返回 `503`，配合 `LUNARIS_DRAIN_DELAY=5s` 等待 Nginx/K8s 摘除流量后再优雅停机）

### 部署模板
- Docker Compose 高可用集群：[deploy/cluster/docker-compose.ha.yml](../deploy/cluster/docker-compose.ha.yml)
- Nginx 七层负载均衡配置（含 SSE 零缓冲与 WebSocket 升级）：[deploy/cluster/nginx-lb.conf](../deploy/cluster/nginx-lb.conf)
- Kubernetes Deployment + HPA：[deploy/cluster/k8s/deployment.yaml](../deploy/cluster/k8s/deployment.yaml)

---

## 3. 视频生成能力启用指南

1. 进入 `管理后台 → 模型 → 图片与视频`，打开 **「让用户生成视频」** 总开关。
2. 在 `管理后台 → 模型 → 渠道与模型` 中添加或编辑视频模型，支持 5 种主流上游适配器：
   - `openai_videos`（OpenAI Sora / 兼容 `/v1/videos` 网关）
   - `ark_tasks`（火山方舟 Seedance）
   - `gemini_veo`（Google Gemini Veo `:predictLongRunning`）
   - `kling_videos`（可灵文生视频 / 图生视频）
   - `runway_videos`（Runway Gen-3 / Gen-4）
3. 在套餐权限中勾选 `videoGen` 后，用户在聊天框左侧 `+` 菜单即可直接开启 **「生成视频」**，支持选择模型、画幅比例、分辨率、时长，并自动将上传的图片作为首/尾帧参考图；生成结果自动持久化到配置的对象存储并在聊天与图库中支持 Range 拖动播放。
