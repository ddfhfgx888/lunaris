package httpapi

import (
	"context"

	"github.com/go-chi/chi/v5"
)

// 认证扩展（§69）的路由：公开接口与登录后接口。
func (s *Server) authExtraPublicRoutes(r chi.Router) {
	r.Post("/auth/email/code", s.sendEmailCode)
	r.Post("/auth/login/email", s.loginEmail)
	r.Post("/auth/password/forgot", s.forgotPassword)
	r.Post("/auth/password/reset", s.resetPassword)
	r.Get("/auth/oauth/{provider}/start", s.oauthStart)
	r.Get("/auth/oauth/{provider}/callback", s.oauthCallback)
	r.Post("/auth/oauth/exchange", s.oauthExchange)
	r.Get("/auth/turnstile/widget", s.turnstileWidget)
}

func (s *Server) authExtraMeRoutes(r chi.Router) {
	r.Post("/me/email/code", s.meEmailCode)
	r.Post("/me/email/verify", s.meEmailVerify)
	r.Get("/me/identities", s.myIdentities)
	r.Post("/me/identities/{provider}/link", s.linkTicket)
	r.Delete("/me/identities/{provider}", s.unlinkIdentity)
}

// authBootstrap：bootstrap 里与登录方式有关的字段（只含公开信息，不含任何密钥）。
func (s *Server) authBootstrap(ctx context.Context) map[string]any {
	email := s.emailEnabled(ctx)
	_, google := googleProvider{}.config(ctx, s)
	ts := map[string]any{"enabled": false}
	if t, _, ok := s.turnstileCfg(ctx); ok {
		ts = map[string]any{"enabled": true, "siteKey": t.SiteKey} // 只给站点密钥（公开），私钥绝不下发
	}
	return map[string]any{
		"turnstile":                ts,
		"emailEnabled":             email,
		"passwordResetEnabled":     email,
		"requireEmailVerification": s.requireEmailVerification(ctx),
		"oauth":                    map[string]any{"google": map[string]bool{"enabled": google}},
	}
}
