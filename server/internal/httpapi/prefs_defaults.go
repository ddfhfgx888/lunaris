package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

// 用户默认模型：preferences.defaultModels = {chat,title,summary,research,transcribe,speech}。
// 生效顺序：用户设置 -> 平台默认（settings 表 defaults 键）-> 第一个可用模型。

// usableModelFor 检查模型存在、已启用、能力适合该用途、有可用路由且套餐 / 组织允许；msg 为空表示可用。
func (s *Server) usableModelFor(ctx context.Context, uid, slug, kind string) (msg string) {
	var caps []string
	if s.DB.QueryRow(ctx, `SELECT capabilities FROM models WHERE slug=$1 AND enabled`, slug).Scan(&caps) != nil {
		return "defaultModels." + kind + "：模型 " + slug + " 不存在或未启用"
	}
	if !modelFitsKind(caps, kind) {
		if need := kindCapability(kind); need != "" {
			return "defaultModels." + kind + "：模型 " + slug + " 不具备 " + need + " 能力"
		}
		return "defaultModels." + kind + "：不能使用听写或朗读专用模型"
	}
	if !s.modelUsable(ctx, slug, kind, uid, ctxOrgID(ctx)) {
		return "defaultModels." + kind + "：模型 " + slug + " 当前不可用或套餐不包含"
	}
	return ""
}

func ctxOrgID(ctx context.Context) string {
	if c, _ := ctx.Value(ctxKey{}).(*auth.Claims); c != nil {
		return c.OrgID
	}
	return ""
}

func (s *Server) userDefaultModels(ctx context.Context, uid string) map[string]string {
	var raw json.RawMessage
	_ = s.DB.QueryRow(ctx, `SELECT preferences->'defaultModels' FROM users WHERE id=$1`, uid).Scan(&raw)
	m := map[string]string{}
	_ = json.Unmarshal(raw, &m)
	return m
}

// validateExtPrefs 在 extPrefsIn.validate 之外校验 defaultModels（需要查库），合并后一并返回要写入的键值。
func (s *Server) validateExtPrefs(ctx context.Context, uid string, p extPrefsIn) (map[string]any, string) {
	set, msg := p.validate()
	if msg != "" {
		return set, msg
	}
	if p.ModelLines != nil {
		ml, m := s.validateModelLines(ctx, uid, *p.ModelLines)
		if m != "" {
			return nil, m
		}
		if len(ml) == 0 {
			set["modelLines"] = nil
		} else {
			set["modelLines"] = ml
		}
	}
	if p.DefaultModels == nil {
		return set, ""
	}
	merged := s.userDefaultModels(ctx, uid)
	for k, v := range *p.DefaultModels {
		if !slices.Contains(defaultModelKinds, k) || (k == "video" && !s.videoEnabled(ctx)) {
			return nil, "defaultModels 不支持的键：" + k
		}
		if v == "" {
			delete(merged, k)
			continue
		}
		if m := s.usableModelFor(ctx, uid, v, k); m != "" {
			return nil, m
		}
		merged[k] = v
	}
	if len(merged) == 0 {
		set["defaultModels"] = nil
	} else {
		set["defaultModels"] = merged
	}
	return set, ""
}

// resolveDefaultModelSource 返回该用途实际使用的模型与来源（user | platform | fallback）。
func (s *Server) resolveDefaultModelSource(ctx context.Context, uid, kind string) (string, string) {
	org := ctxOrgID(ctx)
	if v := s.userDefaultModels(ctx, uid)[kind]; v != "" && s.modelUsable(ctx, v, kind, uid, org) {
		return v, "user"
	}
	if v := s.planDefaults(ctx, s.planIDFor(ctx, uid, org))[kind]; v != "" && s.modelUsable(ctx, v, kind, uid, org) {
		return v, "plan"
	}
	if v := s.platformDefaults(ctx)[kind]; v != "" && s.modelUsable(ctx, v, kind, uid, org) {
		return v, "platform"
	}
	return s.resolveDefaultModel(ctx, uid, kind), "fallback"
}

// pickReflectModel：指定了 model 就用它；否则用“摘要”默认模型，失效时退回第一个可用模型。
func (s *Server) pickReflectModel(ctx context.Context, uid, want string) *reflectModel {
	if want == "" {
		if slug := s.resolveDefaultModel(ctx, uid, "summary"); slug != "" {
			if m := s.pickReflectModelBy(ctx, uid, slug); m != nil {
				return m
			}
		}
	}
	return s.pickReflectModelBy(ctx, uid, want)
}

func (s *Server) getDefaultModels(w http.ResponseWriter, r *http.Request) {
	uid := claimsOf(r).UserID
	out := map[string]any{}
	for _, k := range defaultModelKinds {
		if k == "video" && !s.videoEnabled(r.Context()) {
			continue
		}
		m, src := s.resolveDefaultModelSource(r.Context(), uid, k)
		item := map[string]any{"model": m, "source": src}
		if k == "title" { // 标题只有明确配置了模型（user / plan / platform）才调用模型；fallback 时是首句截取
			item["aiTitle"] = src != "fallback" && m != ""
		}
		out[k] = item
	}
	writeJSON(w, http.StatusOK, out)
}
