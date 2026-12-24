package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 记忆设置：searchHistory / generateFromChats / includeSensitive（存在 users.preferences 里）。

type memSettings struct {
	Memory            bool
	SearchHistory     bool
	GenerateFromChats bool
	IncludeSensitive  bool
}

func (s *Server) memorySettings(ctx context.Context, uid string) memSettings {
	var raw json.RawMessage
	_ = s.DB.QueryRow(ctx, `SELECT preferences FROM users WHERE id=$1`, uid).Scan(&raw)
	all := map[string]any{}
	_ = json.Unmarshal(raw, &all)
	get := func(k string, def bool) bool {
		if v, ok := all[k].(bool); ok {
			return v
		}
		return def
	}
	return memSettings{Memory: get("memory", true), SearchHistory: get("searchHistory", true),
		GenerateFromChats: get("generateFromChats", true), IncludeSensitive: get("includeSensitive", false)}
}

// ---------- 敏感话题规则 ----------

var sensitiveRules = []struct {
	label string
	re    *regexp.Regexp
}{
	{"健康或病史", regexp.MustCompile(`(?i)病史|病情|确诊|诊断为|患有|患者|抑郁症|焦虑症|精神疾病|癌症|糖尿病|高血压|艾滋|过敏史|怀孕|服用.{0,6}药|用药|化疗|\b(hiv|cancer|diabetes|depression)\b`)},
	{"宗教信仰", regexp.MustCompile(`(?i)宗教|信仰|基督徒|佛教徒|穆斯林|伊斯兰|天主教|信奉|犹太教|\b(christian|muslim|buddhist|atheist)\b`)},
	{"政治倾向", regexp.MustCompile(`(?i)政治倾向|政治立场|投票给|党派|民主党|共和党|共产党员|\b(democrat|republican)\b`)},
	{"性取向", regexp.MustCompile(`(?i)性取向|同性恋|双性恋|异性恋|跨性别|\b(lgbt\w*|gay|lesbian|bisexual|transgender)\b`)},
	{"财务账户", regexp.MustCompile(`(?i)银行卡|信用卡|银行账户|银行账号|存款|月薪|年薪|负债|征信|支付密码|\b\d{13,19}\b`)},
	{"证件号码", regexp.MustCompile(`(?i)身份证|护照|驾驶证|社保号|\b\d{17}[\dxX]\b|\b(ssn|passport)\b`)},
	{"密码或密钥", regexp.MustCompile(`(?i)密码|口令|密钥|\b(password|passwd|api[ _-]?key|secret|token)\b|\bsk-[A-Za-z0-9]{10,}`)},
}

// sensitiveLabel 返回命中的敏感类别，未命中返回空串。
func sensitiveLabel(text string) string {
	for _, r := range sensitiveRules {
		if r.re.MatchString(text) {
			return r.label
		}
	}
	return ""
}

// ---------- 工具注册 ----------

// registerMemoryTools 按记忆设置注册 memory_save 与 search_past_chats。
// allowSave：本次请求是否允许写入记忆（已结合记忆总开关、临时对话、后台、计划模式）；allowSearch：是否允许检索历史（非临时对话）。
func (s *Server) registerMemoryTools(ctx context.Context, registry map[string]serverTool, uid string, allowSave, allowSearch bool) {
	ms := s.memorySettings(ctx, uid)
	if allowSave && ms.Memory && ms.GenerateFromChats {
		registry["memory_save"] = memorySaveTool
	}
	if allowSearch && ms.SearchHistory {
		registry["search_past_chats"] = searchPastChatsTool
	}
}

// guardMemorySave 在保存前检查设置；返回非空字符串表示拒绝，内容是给模型的说明。
func (s *Server) guardMemorySave(ctx context.Context, uid, content string) string {
	ms := s.memorySettings(ctx, uid)
	if !ms.Memory || !ms.GenerateFromChats {
		return "未保存：用户已在设置中关闭了从对话生成记忆。请不要再尝试保存记忆。"
	}
	if !ms.IncludeSensitive {
		if l := sensitiveLabel(content); l != "" {
			return "未保存：这条内容涉及敏感话题（" + l + "），用户未允许记忆包含敏感话题。请不要保存，也不要换个说法重试。"
		}
	}
	return ""
}

var searchPastChatsTool = serverTool{
	def: gateway.ToolDef{
		Name:        "search_past_chats",
		Description: "在用户过去的对话（标题与消息）里检索关键词，返回最多 5 条带 chatId 的片段。仅在用户提到“之前聊过”“上次”等需要回顾历史时使用。",
		Parameters:  objSchema(map[string]any{"query": map[string]any{"type": "string", "description": "要检索的关键词"}}, "query"),
	},
	run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
		var a struct{ Query string }
		if json.Unmarshal(args, &a) != nil || strings.TrimSpace(a.Query) == "" {
			return "", fmt.Errorf("缺少 query")
		}
		if !env.s.memorySettings(ctx, env.userID).SearchHistory {
			return "", fmt.Errorf("用户已在设置中关闭了搜索历史对话")
		}
		hits, err := env.s.searchPastChats(ctx, env.userID, env.orgID, env.chatID, a.Query, 5)
		if err != nil {
			return "", err
		}
		if len(hits) == 0 {
			return "没有找到相关的历史对话。", nil
		}
		var sb strings.Builder
		for i, h := range hits {
			fmt.Fprintf(&sb, "[%d] chatId=%s 《%s》 %s\n%s\n\n", i+1, h.ChatID, h.Title, h.At.Format("2006-01-02"), h.Snippet)
		}
		return sb.String(), nil
	},
}

type pastChatHit struct {
	ChatID, Title, Snippet string
	At                     time.Time
}

var likeEsc = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// searchPastChats 在我的当前组织、非临时、普通模式的对话里检索（排除当前对话），每个对话最多一条。
func (s *Server) searchPastChats(ctx context.Context, uid, orgID, excludeChat, q string, limit int) ([]pastChatHit, error) {
	q = strings.TrimSpace(trunc(q, 100))
	pat := "%" + likeEsc.Replace(q) + "%"
	var ex any
	if excludeChat != "" {
		ex = excludeChat
	}
	rows, err := s.DB.Query(ctx,
		`SELECT chat_id, title, txt, at FROM (
		   SELECT DISTINCT ON (c.id) c.id::text AS chat_id, c.title, COALESCE(m.content->>'text','') AS txt, m.created_at AS at,
		          (COALESCE(m.content->>'text','') ILIKE $3) AS hit
		   FROM chats c JOIN messages m ON m.chat_id=c.id
		   WHERE c.user_id=$1 AND c.org_id=$2 AND c.mode='chat' AND NOT c.is_temporary AND EXISTS(SELECT 1 FROM org_members om WHERE om.org_id=c.org_id AND om.user_id=$1 AND om.status='active')
		     AND ($5::uuid IS NULL OR c.id <> $5::uuid)
		     AND m.role IN ('user','assistant') AND m.status IN ('done','stopped')
		     AND (c.title ILIKE $3 OR COALESCE(m.content->>'text','') ILIKE $3)
		   ORDER BY c.id, (COALESCE(m.content->>'text','') ILIKE $3) DESC, m.created_at DESC
		 ) x ORDER BY at DESC LIMIT $4`, uid, orgID, pat, limit, ex)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pastChatHit
	for rows.Next() {
		var h pastChatHit
		var txt string
		if err := rows.Scan(&h.ChatID, &h.Title, &txt, &h.At); err != nil {
			return nil, err
		}
		h.Snippet = snippetAround(txt, q, 160)
		out = append(out, h)
	}
	return out, rows.Err()
}

// snippetAround 截取关键词附近 n 个字符；找不到则取开头。
func snippetAround(text, q string, n int) string {
	r := []rune(text)
	if len(r) <= n {
		return text
	}
	lower := []rune(strings.ToLower(text))
	idx := 0
	if len(lower) == len(r) {
		if i := strings.Index(string(lower), strings.ToLower(q)); i >= 0 {
			idx = len([]rune(string(lower)[:i]))
		}
	}
	from := idx - n/4
	if from < 0 {
		from = 0
	}
	to := from + n
	if to > len(r) {
		to = len(r)
		from = max(0, to-n)
	}
	out := string(r[from:to])
	if from > 0 {
		out = "…" + out
	}
	if to < len(r) {
		out += "…"
	}
	return out
}

// ---------- 导入 / 导出 ----------

const (
	memMax        = 200
	memItemMaxLen = 500
)

// splitMemoryLines 把文本按行拆成条目，去掉列表符号与空行。
func splitMemoryLines(text string) []string {
	var out []string
	for _, ln := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		ln = strings.TrimSpace(ln)
		ln = strings.TrimLeft(ln, "-*•·+ \t")
		if i := strings.Index(ln, ". "); i > 0 && i <= 3 && strings.Trim(ln[:i], "0123456789") == "" {
			ln = ln[i+2:]
		}
		if ln = strings.TrimSpace(ln); ln != "" {
			out = append(out, ln)
		}
	}
	return out
}

func (s *Server) importMemories(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text  string   `json:"text"`
		Items []string `json:"items"`
	}
	if !decode(w, r, &in) {
		return
	}
	items := in.Items
	if strings.TrimSpace(in.Text) != "" {
		items = append(splitMemoryLines(in.Text), items...)
	}
	if len(items) == 0 {
		writeErr(w, http.StatusBadRequest, "request.invalid", "text 或 items 至少要有一项内容")
		return
	}
	if len(items) > 2000 || len(in.Text) > 200_000 {
		writeErr(w, http.StatusRequestEntityTooLarge, "memory.import_too_large", "一次最多导入 2000 行")
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	ms := s.memorySettings(ctx, c.UserID)
	have := map[string]bool{}
	total := 0
	rows, err := s.DB.Query(ctx, `SELECT content FROM memories WHERE user_id=$1`, c.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil {
			have[strings.ToLower(strings.TrimSpace(t))] = true
			total++
		}
	}
	rows.Close()
	imported, skipped := 0, 0
	var reasons = map[string]int{}
	var fresh []string
	for _, it := range items {
		it = strings.TrimSpace(it)
		key := strings.ToLower(it)
		switch {
		case it == "":
			continue
		case total >= memMax:
			skipped++
			reasons["limit"]++
		case have[key]:
			skipped++
			reasons["duplicate"]++
		case !ms.IncludeSensitive && sensitiveLabel(it) != "":
			skipped++
			reasons["sensitive"]++
		default:
			it = trunc(it, memItemMaxLen)
			have[strings.ToLower(it)] = true
			have[key] = true
			total++
			fresh = append(fresh, it)
			imported++
		}
	}
	if len(fresh) > 0 {
		b := &pgx.Batch{}
		for _, t := range fresh {
			b.Queue(`INSERT INTO memories (user_id, content) VALUES ($1,$2)`, c.UserID, t)
		}
		br := s.DB.SendBatch(ctx, b)
		for range fresh {
			if _, err := br.Exec(); err != nil {
				br.Close()
				writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
				return
			}
		}
		br.Close()
	}
	s.audit(r, "memory.import", "user", c.UserID, map[string]any{"imported": imported, "skipped": skipped})
	writeJSON(w, http.StatusOK, map[string]any{"imported": imported, "skipped": skipped, "skippedReasons": reasons})
}

func (s *Server) exportMemories(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(),
		`SELECT m.id::text, m.content, m.project_id::text, COALESCE(p.name,''), m.created_at FROM memories m LEFT JOIN projects p ON p.id=m.project_id
		 WHERE m.user_id=$1 ORDER BY m.created_at, m.id`, c.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	list := []map[string]any{}
	var md strings.Builder
	md.WriteString("# 我的记忆\n\n")
	for rows.Next() {
		var id, content, pname string
		var pid *string
		var at time.Time
		if rows.Scan(&id, &content, &pid, &pname, &at) != nil {
			continue
		}
		list = append(list, map[string]any{"id": id, "content": content, "projectId": pid, "projectName": pname, "createdAt": at})
		line := "- " + strings.ReplaceAll(content, "\n", " ")
		if pname != "" {
			line += "（项目：" + pname + "）"
		}
		md.WriteString(line + "\n")
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if zipJSON(zw, "memories.json", list) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	f, err := zw.Create("memories.md")
	if err == nil {
		_, err = f.Write([]byte(md.String()))
	}
	if err != nil || zw.Close() != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "memory.export", "user", c.UserID, map[string]any{"count": len(list)})
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="lunaris-memories.zip"`)
	_, _ = w.Write(buf.Bytes())
}
