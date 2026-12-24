package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// msgPrivateNet：渠道地址被内网防护拒绝时的说明。
const msgPrivateNet = "渠道地址指向内网或保留地址，已被安全策略拒绝；如果是你自己的内网服务，请在服务器设置 LUNARIS_ALLOW_PRIVATE_NET=1 并重启"

var (
	errURLRe    = regexp.MustCompile(`(?i)https?://[^\s"'<>]+`)
	errSecretRe = regexp.MustCompile(`(?i)(bearer\s+[A-Za-z0-9._~+/=-]{8,}|sk-[A-Za-z0-9_-]{12,})`)
	errIPPortRe = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?\b`)
)

// scrubSecretsForLog 在写入服务端日志 / 管理员审计日志前脱敏意外夹带的密钥或令牌（保留 API 端点地址供管理员排障）。
func scrubSecretsForLog(s string) string {
	return errSecretRe.ReplaceAllString(strings.TrimSpace(s), "[REDACTED]")
}

// containsEndpointOrNetDetail 判断错误文本是否包含 URL、端点地址、IP 或 Go net/http 原始包装，避免透传给普通用户。
func containsEndpointOrNetDetail(s string) bool {
	lo := strings.ToLower(s)
	return errURLRe.MatchString(s) ||
		errIPPortRe.MatchString(s) ||
		strings.Contains(lo, "://") ||
		strings.Contains(lo, "dial tcp") ||
		strings.Contains(lo, "lookup ") ||
		strings.Contains(lo, "tls:") ||
		strings.Contains(lo, "x509:") ||
		strings.Contains(lo, "no such host")
}

// safeErrText 是给普通用户看的报错：网络层和上游的错误里带有完整地址（自建搜索、沙箱节点、渠道），换成说明，原文只写日志；其余报错保持原样。
func safeErrText(err error) string {
	if err == nil {
		return ""
	}
	var up *gateway.UpstreamError
	if errors.As(err, &up) {
		return friendlyUpstreamError(err, "", "")
	}
	var ue *url.Error
	var ne net.Error
	if !errors.As(err, &ue) && !errors.As(err, &ne) && !errors.Is(err, netguard.ErrBlocked) {
		return err.Error()
	}
	log.Printf("[网络] 请求失败：%s", scrubSecretsForLog(err.Error()))
	switch {
	case errors.Is(err, netguard.ErrBlocked):
		return msgPrivateNet
	case errors.Is(err, context.Canceled):
		return "已停止"
	case errors.Is(err, context.DeadlineExceeded), ne != nil && ne.Timeout(), ue != nil && ue.Timeout():
		return "请求超时，请稍后重试"
	}
	return "网络连接失败，请稍后重试"
}

// friendlyUpstreamError 把上游错误换成给用户看的中文提示：
// 不返回 API 端点 URL、域名、IP 或上游原始 JSON（里面可能有上游账号、user_id、地址等信息）；
// 原文只进服务端日志与管理员审计日志（不含密钥）。
func friendlyUpstreamError(err error, model, channel string) string {
	if err == nil {
		return ""
	}
	var ue *gateway.UpstreamError
	if !errors.As(err, &ue) {
		if errors.Is(err, netguard.ErrBlocked) {
			log.Printf("[上游] 地址被内网防护拒绝 model=%s channel=%s", model, channel)
			return msgPrivateNet
		}
		if errors.Is(err, context.DeadlineExceeded) {
			log.Printf("[上游] 请求超时 model=%s channel=%s：%s", model, channel, scrubSecretsForLog(err.Error()))
			return "请求上游超时，请稍后重试。"
		}
		var uerr *url.Error
		if errors.As(err, &uerr) {
			log.Printf("[上游] 网络请求失败 model=%s channel=%s：%s", model, channel, scrubSecretsForLog(err.Error()))
			if uerr.Timeout() || errors.Is(uerr.Err, context.DeadlineExceeded) {
				return "请求上游超时，请稍后重试。"
			}
			return "连接模型服务失败，请稍后重试。"
		}
		var nerr net.Error
		if errors.As(err, &nerr) {
			log.Printf("[上游] 网络异常 model=%s channel=%s：%s", model, channel, scrubSecretsForLog(err.Error()))
			if nerr.Timeout() {
				return "请求上游超时，请稍后重试。"
			}
			return "连接模型服务失败，请稍后重试。"
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			log.Printf("[上游] 连接中断 model=%s channel=%s：%s", model, channel, scrubSecretsForLog(err.Error()))
			return "连接意外中断，请稍后重试。"
		}
		msg := strings.TrimSpace(err.Error())
		if containsEndpointOrNetDetail(msg) || errSecretRe.MatchString(msg) {
			log.Printf("[上游] 内部错误 model=%s channel=%s：%s", model, channel, scrubSecretsForLog(msg))
			return "模型服务暂时不可用，请稍后重试。"
		}
		return trunc(msg, 300)
	}
	body := scrubSecretsForLog(ue.Body)
	if len(body) > 300 {
		body = body[:300]
	}
	switch ue.Status {
	case http.StatusPaymentRequired:
		log.Printf("[上游告警] 额度不足（402）model=%s channel=%s：%s", model, channel, body)
		return "上游服务额度不足，暂时无法完成这次请求。管理员已收到提醒，请稍后重试或换一个模型。"
	case http.StatusUnauthorized, http.StatusForbidden:
		log.Printf("[上游告警] 认证或权限失败（%d）model=%s channel=%s：%s", ue.Status, model, channel, body)
		return "上游服务认证失败，暂时无法使用这个模型，请联系管理员。"
	case http.StatusNotFound:
		log.Printf("[上游告警] 模型或接口不存在（404）model=%s channel=%s：%s", model, channel, body)
		return "这个模型暂时不可用，请换一个模型或稍后重试。"
	case http.StatusTooManyRequests:
		log.Printf("[上游] 限流（429）model=%s channel=%s", model, channel)
		return "上游服务繁忙（请求过多），请稍后重试。"
	case http.StatusRequestEntityTooLarge:
		return "内容太长，超过了模型的限制，请缩短内容后重试。"
	}
	if ue.Status >= 500 {
		log.Printf("[上游] 服务异常（%d）model=%s channel=%s：%s", ue.Status, model, channel, body)
		return "上游服务暂时不可用，请稍后重试。"
	}
	log.Printf("[上游] 请求被拒绝（%d）model=%s channel=%s：%s", ue.Status, model, channel, body)
	return "上游服务拒绝了这次请求，请换一个模型或稍后重试。"
}

// isSafeAdapterMessage 判断是否为本服务自己构造的安全中文提示（不含上游原始 JSON / URL / 渠道地址细节）。
func isSafeAdapterMessage(body string) bool {
	if body == "" || strings.HasPrefix(body, "{") || strings.HasPrefix(body, "[") || strings.HasPrefix(body, "<") {
		return false
	}
	if containsEndpointOrNetDetail(body) || errSecretRe.MatchString(body) {
		return false
	}
	for _, allow := range []string{
		"上游没有返回图片",
		"该模型的适配器不是",
		"参考图已被删除",
		"生成结果超过",
		"视频生成超时",
		"上游取消了该任务",
		"上游没有返回有效的视频",
	} {
		if strings.Contains(body, allow) {
			return true
		}
	}
	return false
}

// sanitizeGenerationError 把图片/视频生成失败转成对用户友好的中文说明，绝不暴露 API 端点、URL、域名或原始上游报错体。
func sanitizeGenerationError(err error, model, channel string) string {
	if err == nil {
		return ""
	}
	var ue *gateway.UpstreamError
	if errors.As(err, &ue) {
		body := strings.TrimSpace(ue.Body)
		if ue.Status == http.StatusBadRequest && isSafeAdapterMessage(body) {
			return trunc(body, 200)
		}
	}
	return friendlyUpstreamError(err, model, channel)
}

// sanitizeDisplayError 兜底清理历史已落库的报错文本，避免旧记录里的 API 端点或原始上游响应在前端回显。
func sanitizeDisplayError(msg string) string {
	s := strings.TrimSpace(msg)
	if s == "" {
		return ""
	}
	if containsEndpointOrNetDetail(s) || errSecretRe.MatchString(s) || strings.Contains(s, `{"error"`) || strings.HasPrefix(s, "上游返回 ") {
		if strings.Contains(strings.ToLower(s), "timeout") || strings.Contains(strings.ToLower(s), "deadline") || strings.Contains(s, "超时") {
			return "生成请求超时，请稍后重试。"
		}
		return "生成失败，请稍后重试或换一个模型。"
	}
	return s
}

// logAdminUpstreamError 把完整上游失败详情（含 API 端点地址、渠道名、状态码、截断响应体，不含密钥）记入服务端日志与管理员审计日志（audit_logs）。
func (s *Server) logAdminUpstreamError(orgID, userID, action, targetType, targetID, model, channel, endpoint string, err error) {
	if err == nil {
		return
	}
	status := 0
	rawMsg := err.Error()
	var ue *gateway.UpstreamError
	if errors.As(err, &ue) {
		status = ue.Status
		rawMsg = ue.Body
	}
	var uerr *url.Error
	if endpoint == "" && errors.As(err, &uerr) {
		endpoint = uerr.URL
	}
	cleanRaw := trunc(scrubSecretsForLog(rawMsg), 800)
	cleanEndpoint := trunc(scrubSecretsForLog(endpoint), 300)
	log.Printf("[上游故障记录] action=%s target=%s/%s model=%s channel=%s endpoint=%s status=%d err=%s",
		action, targetType, targetID, model, channel, cleanEndpoint, status, cleanRaw)
	if s == nil || s.DB == nil {
		return
	}
	detail, _ := json.Marshal(map[string]any{
		"model":    model,
		"channel":  channel,
		"endpoint": cleanEndpoint,
		"status":   status,
		"error":    cleanRaw,
	})
	_, _ = s.DB.Exec(context.Background(),
		`INSERT INTO audit_logs (actor_id, action, target_type, target_id, detail, ip, org_id) VALUES ($1, $2, $3, $4, $5, '', $6)`,
		nullIfEmpty(userID), action, nullIfEmpty(targetType), nullIfEmpty(targetID), detail, nullIfEmpty(orgID))
}
