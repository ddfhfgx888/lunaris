package httpapi

import (
	"context"
	"net/http"
	"strings"
)

// 用量的“客户端来源”与“场景”（迁移 00037，见 api/CHANGES.md 第 68 节）。
//
// 客户端 client：web | windows | android | api | agent | unknown。
//   - 推断顺序：请求头 X-Lunaris-Client（客户端自报的名称，如 "Lunaris-Android/1.4"、"windows"、"web"）→ 已有的 X-Lunaris-Platform
//     → User-Agent（Electron → windows；okhttp / Dalvik → android；其它浏览器 → web）；都认不出为 unknown。
//   - /v1 开放 API 记 api，代理令牌（或 X-Lunaris-Source: agent）记 agent（由 upRef.Source 决定，优先于请求头）。
//   - 后台任务没有请求：沿用该对话创建时记下的 chats.client，仍没有则为 unknown。
//
// 场景 scene：chat | code | project_thread | research | image | audio | background | title_summary | api | agent，各扣费点写入。

const (
	clientWeb     = "web"
	clientWindows = "windows"
	clientAndroid = "android"
	clientCLI     = "cli"
	clientAPI     = "api"
	clientAgent   = "agent"
	clientUnknown = "unknown"
)

var opsClients = []string{clientWeb, clientWindows, clientAndroid, clientCLI, clientAPI, clientAgent, clientUnknown}

var opsScenes = []string{"chat", "code", "project_thread", "research", "image", "audio", "background", "title_summary", "api", "agent"}

type clientCtxKey struct{}

// normClient 把客户端自报的名称归一成固定取值；认不出返回空串。
func normClient(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return ""
	}
	switch {
	case strings.Contains(v, "android"):
		return clientAndroid
	case strings.Contains(v, "windows"), strings.Contains(v, "desktop"), strings.Contains(v, "electron"), v == "win", strings.HasPrefix(v, "win/"), strings.HasPrefix(v, "win-"):
		return clientWindows
	case strings.Contains(v, "cli"):
		return clientCLI
	case strings.Contains(v, "agent"), v == "pi", strings.HasPrefix(v, "pi/"):
		return clientAgent
	case v == "api", strings.HasPrefix(v, "api/"):
		return clientAPI
	case strings.Contains(v, "web"), strings.Contains(v, "browser"):
		return clientWeb
	case v == clientUnknown:
		return clientUnknown
	}
	return ""
}

// inferClient 从请求头推断客户端。
func inferClient(r *http.Request) string {
	if c := normClient(r.Header.Get("X-Lunaris-Client")); c != "" {
		return c
	}
	if c := normClient(r.Header.Get("X-Lunaris-Platform")); c != "" {
		return c
	}
	ua := strings.ToLower(r.UserAgent())
	switch {
	case ua == "":
		return clientUnknown
	case strings.Contains(ua, "electron") || strings.Contains(ua, "lunaris-windows") || strings.Contains(ua, "lunarisdesktop"):
		return clientWindows
	case strings.Contains(ua, "okhttp") || strings.Contains(ua, "dalvik") || strings.Contains(ua, "lunaris-android"):
		return clientAndroid
	case strings.HasPrefix(ua, "mozilla/"):
		return clientWeb
	}
	return clientUnknown
}

// withClient 中间件：把推断出的客户端放进请求上下文（之后的扣费点从 context 读取）。
func withClient(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientCtxKey{}, inferClient(r))))
	})
}

// clientFrom 读请求上下文里的客户端；没有（后台任务）返回空串。
func clientFrom(ctx context.Context) string {
	v, _ := ctx.Value(clientCtxKey{}).(string)
	return v
}

// usageClient：一条用量记录的客户端。api / agent 来源优先；否则用请求上下文；都没有返回空串（由 SQL 回退到对话的 client 或 unknown）。
func usageClient(ctx context.Context, ref upRef) string {
	if ref.Client != "" {
		return ref.Client
	}
	switch ref.Source {
	case "api":
		return clientAPI
	case "agent":
		return clientAgent
	}
	return clientFrom(ctx)
}

// usageScene：一条用量记录的场景；没写时按来源推断（api / agent），仍没有记 chat。
func usageScene(ref upRef) string {
	if ref.Scene != "" {
		return ref.Scene
	}
	switch ref.Source {
	case "api":
		return "api"
	case "agent":
		return "agent"
	}
	return "chat"
}

// chatScene：一次对话回复的场景。
func chatScene(mode, kind string, background, research bool) string {
	switch {
	case kind == "thread":
		return "project_thread"
	case mode == "code":
		return "code"
	case background:
		return "background"
	case research:
		return "research"
	}
	return "chat"
}

// rejectionCodes：在开始生成前被拒绝、算作“超限”的错误码（套餐限额、窗口用完、余额不足、图片额度）。
func isLimitRejection(code string) bool {
	return strings.HasPrefix(code, "plan.limit") || strings.HasPrefix(code, "billing.") || code == "plan.image_quota" || code == "quota.exceeded"
}

// recordRejection 记一次“超限”拒绝（任务质量统计用；失败忽略）。
func (s *Server) recordRejection(ctx context.Context, userID, model, scene, client, code string) {
	if userID == "" || !isLimitRejection(code) {
		return
	}
	if client == "" {
		client = clientUnknown
	}
	_, _ = s.DB.Exec(context.WithoutCancel(ctx), `INSERT INTO ops_rejections (user_id, model_slug, scene, client, code) VALUES ($1,$2,$3,$4,$5)`,
		userID, model, nullIfEmpty(scene), client, code)
}
