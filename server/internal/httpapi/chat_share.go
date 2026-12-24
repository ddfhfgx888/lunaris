package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// 对话分享：支持自由勾选特定消息、AI 一键去除敏感信息（正则预扫 + 模型语义脱敏双层保护）、匿名/实名、有效期与公开只读快照页。

type chatPathMsg struct {
	ID        string    `json:"id"`
	Role      string    `json:"role"`
	Text      string    `json:"text"`
	Model     string    `json:"model,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// loadChatActivePath 读取属于 uid 的对话标题、当前分支叶节点，以及从根到当前叶节点的有序消息列表（过滤空消息与未完成消息）。
func (s *Server) loadChatActivePath(ctx context.Context, chatID, uid string) (title string, leafID string, msgs []chatPathMsg, ok bool) {
	if !uuidRe.MatchString(chatID) {
		return "", "", nil, false
	}
	var leaf *string
	if err := s.DB.QueryRow(ctx, `SELECT title, current_leaf_id::text FROM chats ch WHERE id=$1 AND user_id=$2`+ownTeamChatOK, chatID, uid).Scan(&title, &leaf); err != nil {
		return "", "", nil, false
	}
	rows, err := s.DB.Query(ctx,
		`SELECT id::text, parent_id::text, role, content, COALESCE(model_slug,''), status, created_at
		 FROM messages WHERE chat_id=$1 ORDER BY created_at`, chatID)
	if err != nil {
		return "", "", nil, false
	}
	defer rows.Close()
	type node struct {
		id, parent, role, text, model, status string
		at                                    time.Time
	}
	byID := map[string]node{}
	var all []node
	for rows.Next() {
		var n node
		var parent *string
		var raw json.RawMessage
		if rows.Scan(&n.id, &parent, &n.role, &raw, &n.model, &n.status, &n.at) != nil {
			continue
		}
		if parent != nil {
			n.parent = *parent
		}
		var c struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(raw, &c)
		n.text = strings.TrimSpace(c.Text)
		byID[n.id] = n
		all = append(all, n)
	}
	if len(all) == 0 {
		return title, "", nil, true
	}
	if leaf != nil && *leaf != "" {
		leafID = *leaf
	} else {
		leafID = all[len(all)-1].id
	}
	var chain []node
	seen := map[string]bool{}
	cur := leafID
	for cur != "" && !seen[cur] {
		seen[cur] = true
		n, exists := byID[cur]
		if !exists {
			break
		}
		chain = append(chain, n)
		cur = n.parent
	}
	slices.Reverse(chain)
	// 若 leaf 不在链中（极少数异常数据），回退全部消息按时间序
	if len(chain) == 0 {
		chain = all
	}
	for _, n := range chain {
		if n.role != "user" && n.role != "assistant" {
			continue
		}
		if n.status != "done" && n.status != "stopped" && n.role == "assistant" {
			continue
		}
		if n.text == "" {
			continue
		}
		msgs = append(msgs, chatPathMsg{ID: n.id, Role: n.role, Text: n.text, Model: n.model, CreatedAt: n.at})
	}
	return title, leafID, msgs, true
}

// ---------- 敏感信息规则预扫（双层脱敏的第一道硬防线） ----------

type redactRule struct {
	category string
	re       *regexp.Regexp
	replace  string
}

var redactRules = []redactRule{
	{
		category: "私钥证书",
		re:       regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
		replace:  "[私钥已隐藏]",
	},
	{
		category: "密钥/令牌",
		re:       regexp.MustCompile(`\b(?:sk-(?:proj-|ant-|or-v1-)?[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{22,}|AIza[0-9A-Za-z_-]{30,}|AKIA[0-9A-Z]{16}|xox[baprs]-[0-9A-Za-z-]{10,})\b`),
		replace:  "[密钥已隐藏]",
	},
	{
		category: "认证令牌",
		re:       regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
		replace:  "[令牌已隐藏]",
	},
	{
		category: "密码/密钥配置",
		re:       regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|api[_-]?key|access[_-]?token|refresh[_-]?token|private[_-]?key|client[_-]?secret)\b(\s*[:=]\s*["']?)([^\s"',;，。；、（）\n\r]{6,})(["']?)`),
		replace:  "${1}${2}[已隐藏]${4}",
	},
	{
		category: "邮箱地址",
		re:       regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`),
		replace:  "[邮箱已脱敏]",
	},
	{
		category: "手机号",
		re:       regexp.MustCompile(`(?:\+?86[-\s]?)?1[3-9]\d{9}\b`),
		replace:  "[手机号已脱敏]",
	},
	{
		category: "身份证号",
		re:       regexp.MustCompile(`\b[1-9]\d{5}(?:19|20)\d{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])\d{3}[\dXx]\b`),
		replace:  "[证件号已脱敏]",
	},
	{
		category: "内网地址",
		re:       regexp.MustCompile(`\b(?:10\.\d{1,3}\.\d{1,3}\.\d{1,3}|192\.168\.\d{1,3}\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])\.\d{1,3}\.\d{1,3})\b`),
		replace:  "[内网IP]",
	},
}

func redactDeterministic(text string) (string, map[string]int) {
	counts := map[string]int{}
	out := text
	for _, r := range redactRules {
		matches := r.re.FindAllStringIndex(out, -1)
		if len(matches) == 0 {
			continue
		}
		counts[r.category] += len(matches)
		out = r.re.ReplaceAllString(out, r.replace)
	}
	return out, counts
}

type shareMsgItem struct {
	ID        string `json:"id,omitempty"`
	Role      string `json:"role"`
	Text      string `json:"text"`
	Model     string `json:"model,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
	Changed   bool   `json:"changed,omitempty"`
}

const (
	maxShareItems = 200   // 一次脱敏 / 分享的消息条数
	maxShareRunes = 32000 // 单条消息长度
)

type redactFinding struct {
	Category string `json:"category"`
	Count    int    `json:"count"`
}

// extractJSONObject 从模型输出中稳健截取最外层 JSON 对象（兼容 ```json 代码块包裹）。
func extractJSONObject(raw string) string {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "```"); i >= 0 {
		rest := s[i+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if end := strings.Index(rest, "```"); end >= 0 {
			s = strings.TrimSpace(rest[:end])
		}
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}

// redactChatForShare：对用户勾选的对话内容做「规则预扫 + AI 语义脱敏」双层脱敏预览，不直接落库，方便用户核对与微调。
func (s *Server) redactChatForShare(w http.ResponseWriter, r *http.Request) {
	var in struct {
		MessageIDs []string       `json:"messageIds"`
		Items      []shareMsgItem `json:"items"`
	}
	if !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	chatID := chi.URLParam(r, "id")
	_, _, pathMsgs, ok := s.loadChatActivePath(ctx, chatID, c.UserID)
	if !ok {
		writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
		return
	}
	var targets []shareMsgItem
	if len(in.Items) > 0 {
		for i, it := range in.Items {
			if i >= maxShareItems {
				break
			}
			role := it.Role
			if role != "user" && role != "assistant" {
				continue
			}
			txt := strings.TrimSpace(it.Text)
			if txt == "" {
				continue
			}
			if utf8.RuneCountInString(txt) > maxShareRunes { // 与创建分享时的上限一致，否则脱敏会悄悄截短内容
				txt = truncate(txt, maxShareRunes)
			}
			targets = append(targets, shareMsgItem{ID: it.ID, Role: role, Text: txt, Model: it.Model, CreatedAt: it.CreatedAt})
		}
	} else {
		want := map[string]bool{}
		for _, id := range in.MessageIDs {
			want[id] = true
		}
		for _, pm := range pathMsgs {
			if len(want) > 0 && !want[pm.ID] {
				continue
			}
			targets = append(targets, shareMsgItem{ID: pm.ID, Role: pm.Role, Text: pm.Text, Model: pm.Model, CreatedAt: pm.CreatedAt.Format(time.RFC3339)})
		}
	}
	if len(targets) == 0 {
		writeErr(w, http.StatusBadRequest, "share.empty", "请先选择至少一条要脱敏的对话消息")
		return
	}
	if len(targets) > maxShareItems {
		targets = targets[:maxShareItems]
	}

	// 第 1 层：确定性正则预脱敏（强兜底私钥、API Key、JWT、手机号、邮箱、证件号、内网 IP 等）
	totalFindings := map[string]int{}
	preItems := make([]shareMsgItem, len(targets))
	for i, it := range targets {
		cleaned, fc := redactDeterministic(it.Text)
		for k, v := range fc {
			totalFindings[k] += v
		}
		preItems[i] = shareMsgItem{
			ID:        it.ID,
			Role:      it.Role,
			Text:      cleaned,
			Model:     it.Model,
			CreatedAt: it.CreatedAt,
			Changed:   cleaned != it.Text,
		}
	}

	method := "rules"
	finalItems := preItems

	// 第 2 层：AI 语义脱敏（识别自然语言里的人名、真实公司/项目名、家庭住址、账号/订单号、内部域名与隐私细节）
	m := s.pickReflectModel(ctx, c.UserID, "")
	if m != nil {
		if okLim, retry := s.limiter.allow(spaceKeyOf(c.UserID, c.OrgID), s.planRPM(ctx, c.UserID, c.OrgID)); !okLim {
			w.Header().Set("Retry-After", strconv.Itoa(retry))
			writeErr(w, http.StatusTooManyRequests, "rate.limited", "请求过于频繁，请稍后再试")
			return
		}
		if m.Price.free() || !s.gateWrite(w, ctx, c.UserID, c.OrgID, 0) {
			type aiInItem struct {
				Idx  int    `json:"idx"`
				Role string `json:"role"`
				Text string `json:"text"`
			}
			payload := make([]aiInItem, len(preItems))
			totalRunes := 0
			for i, it := range preItems {
				payload[i] = aiInItem{Idx: i, Role: it.Role, Text: it.Text}
				totalRunes += utf8.RuneCountInString(it.Text)
			}
			// 超长对话避免超过模型输出上限，仅在合理体积内跑语义脱敏
			if totalRunes <= 24000 {
				inJSON, _ := json.Marshal(payload)
				sysPrompt := `你是严谨的隐私脱敏助手。请对用户即将公开分享的对话消息做语义脱敏，严格遵守以下规则：
1. 识别并替换所有敏感与隐私信息：真实人名（用 [姓名A]、[姓名B]）、真实公司/组织/学校名（用 [公司A]、[机构A]）、详细住址与隐私地点（用 [地址已脱敏]）、真实账号/工号/订单号/微信号/QQ号（用 [账号已脱敏]）、内部域名/私有服务器地址（用 [内部域名]）、遗漏的邮箱/手机号/密码/密钥/财务金额隐私。
2. 保留原本已经出现的脱敏占位符（如 [密钥已隐藏]、[邮箱已脱敏]），不要破坏 Markdown 格式、代码块结构、技术术语、公开开源项目名与公开常见品牌名（如 OpenAI、Google、React、PostgreSQL 等非用户隐私内容不要误伤）。
3. 保持每条消息的 idx 与语义通顺，不要改写非隐私内容，不要删减技术要点。
4. 仅输出一个合法 JSON 对象，不要附加任何解释或 Markdown 围栏，格式严格为：
{"items":[{"idx":0,"text":"脱敏后的文本"}],"findings":[{"category":"人名/机构","count":2}]}`
				msgs := []gateway.Message{
					{Role: "system", Content: sysPrompt},
					{Role: "user", Content: string(inJSON)},
				}
				gctx, cancel := context.WithTimeout(ctx, 90*time.Second)
				defer cancel()
				events := make(chan gateway.Event, 16)
				started := time.Now()
				routes, lineID := s.auxRoutes(ctx, m.Cands, m.Slug, c.UserID, c.OrgID, purposeInput{Internal: "share_redact"})
				go s.streamRouted(gctx, routes, func(rc routeCand, apiKey string) gateway.Request {
					return gateway.Request{BaseURL: rc.BaseURL, APIKey: apiKey, Model: rc.Upstream, Messages: msgs}
				}, events)
				var sb strings.Builder
				inTok, outTok, cachedTok, cacheWriteTok := 0, 0, 0, 0
				usageSeen := false
				var genErr error
				var upc upCollector
				for e := range events {
					upc.add(e)
					if e.Err != nil {
						genErr = e.Err
					}
					if e.Usage != nil {
						usageSeen = true
						inTok += e.Usage.Input
						outTok += e.Usage.Output
						cachedTok += e.Usage.CachedInput
						cacheWriteTok += e.Usage.CacheWrite
					}
					sb.WriteString(e.Text)
				}
				rawOut := strings.TrimSpace(sb.String())
				if genErr == nil && rawOut != "" {
					var parsed struct {
						Items []struct {
							Idx  int    `json:"idx"`
							Text string `json:"text"`
						} `json:"items"`
						Findings []redactFinding `json:"findings"`
					}
					if json.Unmarshal([]byte(extractJSONObject(rawOut)), &parsed) == nil && len(parsed.Items) > 0 {
						byIdx := map[int]string{}
						for _, pi := range parsed.Items {
							byIdx[pi.Idx] = pi.Text
						}
						merged := make([]shareMsgItem, len(preItems))
						for i, base := range preItems {
							txt := base.Text
							if v, ok := byIdx[i]; ok && strings.TrimSpace(v) != "" {
								// 二次硬校验，确保模型输出里没有回吐敏感模式
								v2, fc2 := redactDeterministic(v)
								for k, cnt := range fc2 {
									totalFindings[k] += cnt
								}
								txt = v2
							}
							merged[i] = shareMsgItem{
								ID:        base.ID,
								Role:      base.Role,
								Text:      txt,
								Model:     base.Model,
								CreatedAt: base.CreatedAt,
								Changed:   txt != targets[i].Text,
							}
						}
						for _, f := range parsed.Findings {
							cat := strings.TrimSpace(f.Category)
							if cat != "" && f.Count > 0 {
								totalFindings[cat] += f.Count
							}
						}
						finalItems = merged
						method = "ai"
					}
					bg := context.WithoutCancel(ctx)
					if !usageSeen {
						inTok = len([]rune(string(inJSON))) / 4
						outTok = len([]rune(rawOut)) / 4
					}
					u := usageCounts{In: inTok, Out: outTok, Cached: cachedTok, CacheWrite: cacheWriteTok}
					ref := withLine(upc.ref(), lineID)
					ref.Purpose, ref.PurposeReason = s.purposeOf(ctx, purposeInput{Internal: "share_redact"})
					ref.Scene = "title_summary"
					s.settleUp(bg, c.OrgID, c.UserID, chatID, m.Slug, u, costMicro(u, m.Price), time.Since(started), "done", ref)
				}
			}
		} else {
			return // gateWrite 已写错误响应
		}
	}

	findings := make([]redactFinding, 0, len(totalFindings))
	for k, v := range totalFindings {
		if v > 0 {
			findings = append(findings, redactFinding{Category: i18n.For(w, k), Count: v})
		}
	}
	slices.SortFunc(findings, func(a, b redactFinding) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return strings.Compare(a.Category, b.Category)
	})
	changedCount := 0
	for _, it := range finalItems {
		if it.Changed {
			changedCount++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":        finalItems,
		"findings":     findings,
		"changedCount": changedCount,
		"method":       method,
	})
}

func randomShareToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// createChatShare：把用户勾选（及可选脱敏/微调后）的对话消息保存为不可变的公开分享快照，返回分享令牌与相对路径。
func (s *Server) createChatShare(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title         string         `json:"title"`
		MessageIDs    []string       `json:"messageIds"`
		Items         []shareMsgItem `json:"items"`
		Redacted      bool           `json:"redacted"`
		Anonymous     *bool          `json:"anonymous"`
		ExpiresInDays *int           `json:"expiresInDays"`
	}
	if !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	chatID := chi.URLParam(r, "id")
	chatTitle, _, pathMsgs, ok := s.loadChatActivePath(ctx, chatID, c.UserID)
	if !ok {
		writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
		return
	}
	// 团队对话里同事说过话的，不能由一个人发布到公网
	var others bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE chat_id=$1 AND author_id<>$2)`, chatID, c.UserID).Scan(&others); err != nil || others {
		writeErr(w, http.StatusForbidden, "share.has_teammates", "对话里有团队成员的发言，不能生成公开链接")
		return
	}
	byID := map[string]chatPathMsg{}
	for _, pm := range pathMsgs {
		byID[pm.ID] = pm
	}
	var snap []shareMsgItem
	if len(in.Items) > 0 {
		for i, it := range in.Items {
			if i >= maxShareItems {
				break
			}
			role := it.Role
			if role != "user" && role != "assistant" {
				continue
			}
			txt := strings.TrimSpace(it.Text)
			if txt == "" {
				continue
			}
			if utf8.RuneCountInString(txt) > maxShareRunes {
				txt = truncate(txt, maxShareRunes)
			}
			if in.Redacted { // 标为“已脱敏”的分享再过一遍固定规则：客户端漏掉的密钥、手机号等不会公开（对已处理过的内容没有影响）
				txt, _ = redactDeterministic(txt)
			}
			model := it.Model
			createdAt := it.CreatedAt
			if orig, exists := byID[it.ID]; exists {
				if model == "" {
					model = orig.Model
				}
				if createdAt == "" {
					createdAt = orig.CreatedAt.Format(time.RFC3339)
				}
			}
			snap = append(snap, shareMsgItem{Role: role, Text: txt, Model: model, CreatedAt: createdAt})
		}
	} else {
		want := map[string]bool{}
		for _, id := range in.MessageIDs {
			want[id] = true
		}
		for _, pm := range pathMsgs {
			if len(want) > 0 && !want[pm.ID] {
				continue
			}
			snap = append(snap, shareMsgItem{Role: pm.Role, Text: pm.Text, Model: pm.Model, CreatedAt: pm.CreatedAt.Format(time.RFC3339)})
		}
	}
	if len(snap) == 0 {
		writeErr(w, http.StatusBadRequest, "share.empty", "请至少选择一条要分享的消息")
		return
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = strings.TrimSpace(chatTitle)
	}
	if in.Redacted { // 标题通常取自第一句话，同样可能带有敏感信息
		title, _ = redactDeterministic(title)
	}
	if title == "" {
		title = "分享的对话"
	}
	if utf8.RuneCountInString(title) > 120 {
		title = truncate(title, 120)
	}
	anon := true
	if in.Anonymous != nil {
		anon = *in.Anonymous
	}
	authorName := ""
	if !anon {
		var dn, em string
		_ = s.DB.QueryRow(ctx, `SELECT COALESCE(display_name,''), email FROM users WHERE id=$1`, c.UserID).Scan(&dn, &em)
		authorName = strings.TrimSpace(dn)
		if authorName == "" && em != "" {
			authorName, _, _ = strings.Cut(em, "@")
		}
	}
	var expiresAt *time.Time
	if in.ExpiresInDays != nil && *in.ExpiresInDays > 0 {
		days := min(*in.ExpiresInDays, 365)
		t := time.Now().Add(time.Duration(days) * 24 * time.Hour)
		expiresAt = &t
	}
	token, err := randomShareToken()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	msgsJSON, _ := json.Marshal(snap)
	var id string
	var createdAt time.Time
	err = s.DB.QueryRow(ctx,
		`INSERT INTO chat_shares (token, chat_id, org_id, user_id, title, messages, redacted, anonymous, author_name, expires_at)
		 VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10)
		 RETURNING id::text, created_at`,
		token, chatID, c.OrgID, c.UserID, title, msgsJSON, in.Redacted, anon, authorName, expiresAt).Scan(&id, &createdAt)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "创建分享失败")
		return
	}
	s.audit(r, "chat.share", "chat_share", id, map[string]any{"chatId": chatID, "count": len(snap), "redacted": in.Redacted, "anonymous": anon})
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":           id,
		"token":        token,
		"path":         "/app/share/" + token,
		"title":        title,
		"messageCount": len(snap),
		"redacted":     in.Redacted,
		"anonymous":    anon,
		"authorName":   authorName,
		"expiresAt":    expiresAt,
		"createdAt":    createdAt,
	})
}

func (s *Server) listMyChatShares(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	chatID := strings.TrimSpace(r.URL.Query().Get("chatId"))
	rows, err := s.DB.Query(r.Context(),
		`SELECT id::text, token, chat_id::text, title, jsonb_array_length(messages), redacted, anonymous, author_name, view_count, expires_at, created_at
		 FROM chat_shares
		 WHERE user_id=$1 AND ($2='' OR chat_id::text=$2)
		 ORDER BY created_at DESC LIMIT 60`, c.UserID, chatID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, token, title, author string
		var cid *string
		var cnt, views int
		var redacted, anon bool
		var exp *time.Time
		var created time.Time
		if rows.Scan(&id, &token, &cid, &title, &cnt, &redacted, &anon, &author, &views, &exp, &created) != nil {
			continue
		}
		expired := exp != nil && time.Now().After(*exp)
		out = append(out, map[string]any{
			"id": id, "token": token, "path": "/app/share/" + token, "chatId": cid, "title": title,
			"messageCount": cnt, "redacted": redacted, "anonymous": anon, "authorName": author,
			"viewCount": views, "expiresAt": exp, "expired": expired, "createdAt": created,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) deleteChatShare(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	tag, err := s.DB.Exec(r.Context(), `DELETE FROM chat_shares WHERE id::text=$1 AND user_id=$2`, chi.URLParam(r, "id"), c.UserID)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "share.not_found", "分享链接不存在")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var shareTokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// getPublicChatShare：公开只读接口，根据分享 token 返回对话快照。
func (s *Server) getPublicChatShare(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(chi.URLParam(r, "token"))
	if !shareTokenRe.MatchString(token) {
		writeErr(w, http.StatusNotFound, "share.not_found", "分享链接不存在或已失效")
		return
	}
	var title, author string
	var msgs json.RawMessage
	var redacted, anon bool
	var views int
	var exp *time.Time
	var created time.Time
	err := s.DB.QueryRow(r.Context(),
		`UPDATE chat_shares SET view_count = view_count + 1
		 WHERE token=$1 AND (expires_at IS NULL OR expires_at > now())
		   AND (org_id IS NULL OR EXISTS(SELECT 1 FROM organizations o WHERE o.id=chat_shares.org_id AND (o.type<>'team' OR (o.status='active' AND
		        EXISTS(SELECT 1 FROM org_members m WHERE m.org_id=o.id AND m.user_id=chat_shares.user_id AND m.status='active')))))
		 RETURNING title, messages, redacted, anonymous, author_name, view_count, expires_at, created_at`,
		token).Scan(&title, &msgs, &redacted, &anon, &author, &views, &exp, &created)
	if err != nil {
		writeErr(w, http.StatusNotFound, "share.not_found", "分享链接不存在或已过期")
		return
	}
	brandName := "Lunaris"
	var brandRaw []byte
	if s.DB.QueryRow(r.Context(), `SELECT value FROM settings WHERE key='brand'`).Scan(&brandRaw) == nil {
		var b struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(brandRaw, &b) == nil && strings.TrimSpace(b.Name) != "" {
			brandName = strings.TrimSpace(b.Name)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":      token,
		"title":      title,
		"messages":   msgs,
		"redacted":   redacted,
		"anonymous":  anon,
		"authorName": author,
		"viewCount":  views,
		"expiresAt":  exp,
		"createdAt":  created,
		"brand":      brandName,
	})
}
