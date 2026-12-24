package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 记忆迁移（“从其他 AI 应用导入”）：
//   POST /me/memory-import/preview   上传文件（multipart，可多个 file）或粘贴文本 → 解析出候选条目（小文件同步返回，大文件转后台，轮询 GET）
//   GET  /me/memory-import/{id}      状态、进度、预览、结果
//   GET  /me/memory-import           我的导入记录（设置页按来源筛选、撤销）
//   POST /me/memory-import/apply     按勾选执行导入（后台执行，轮询 GET）
//   POST /me/memory-import/{id}/undo 撤销这一批：删除本批创建的记忆、项目、文件、助手、对话，恢复被合并项目的指令
// 只处理当前用户自己的数据；不联网抓取；日志与审计只记数量，不记正文。

func routesMemoryImport(r chi.Router, s *Server) {
	r.Post("/me/memory-import/preview", s.memImportPreview)
	r.Post("/me/memory-import/apply", s.memImportApply)
	r.Get("/me/memory-import", s.memImportList)
	r.Get("/me/memory-import/{id}", s.memImportGet)
	r.Post("/me/memory-import/{id}/undo", s.memImportUndo)
}

// 每个用户同时只能有一个解析 / 应用在跑；全局最多 2 个后台任务。
var (
	memImportMu   sync.Mutex
	memImportBusy = map[string]bool{}
	memImportSem  = make(chan struct{}, 2)
)

func memImportLock(uid string) bool {
	memImportMu.Lock()
	defer memImportMu.Unlock()
	if memImportBusy[uid] {
		return false
	}
	memImportBusy[uid] = true
	return true
}

func memImportUnlock(uid string) {
	memImportMu.Lock()
	delete(memImportBusy, uid)
	memImportMu.Unlock()
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// memImportHousekeep：未应用的预览 24 小时后过期（清空解析内容）；因重启卡住的任务标为失败。
func (s *Server) memImportHousekeep(ctx context.Context, uid string) {
	_, _ = s.DB.Exec(ctx, `UPDATE memory_imports SET status='expired', payload=NULL, updated_at=now() WHERE user_id=$1 AND status='ready' AND created_at < now() - interval '24 hours'`, uid)
	_, _ = s.DB.Exec(ctx, `UPDATE memory_imports SET status='failed', payload=NULL, error='任务中断（服务重启），请重新上传', updated_at=now()
		WHERE user_id=$1 AND status IN ('parsing','applying') AND updated_at < now() - interval '1 hour'`, uid)
}

// ---------- 预览 ----------

func (s *Server) memImportPreview(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, importLimits.Upload+(2<<20))
	var blobs []importBlob
	var pasted, hint string
	var total int64
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "application/json" {
		var in struct {
			Text   string `json:"text"`
			Source string `json:"source"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, "request.invalid", "请求格式不正确")
			return
		}
		pasted, hint = in.Text, in.Source
	} else {
		mr, err := r.MultipartReader()
		if err != nil {
			writeErr(w, http.StatusBadRequest, "request.invalid", "请用 multipart 上传 file（可多个），或用 text 字段粘贴文本")
			return
		}
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				writeErr(w, http.StatusRequestEntityTooLarge, "memory_import.too_large", fmt.Sprintf("上传内容不能超过 %dMB", importLimits.Upload>>20))
				return
			}
			switch part.FormName() {
			case "text":
				b, _ := io.ReadAll(io.LimitReader(part, 2<<20))
				pasted = string(b)
			case "source":
				b, _ := io.ReadAll(io.LimitReader(part, 64))
				hint = strings.TrimSpace(string(b))
			case "file":
				b, err := io.ReadAll(io.LimitReader(part, importLimits.Upload-total+1))
				total += int64(len(b))
				if err != nil || total > importLimits.Upload {
					writeErr(w, http.StatusRequestEntityTooLarge, "memory_import.too_large", fmt.Sprintf("上传内容不能超过 %dMB", importLimits.Upload>>20))
					return
				}
				// 保留相对路径（如 otter-app/CLAUDE.md），用来把 CLAUDE.md 对应到项目目录；Part.FileName() 只给文件名，这里自己解析
				raw := part.FileName()
				if _, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
					raw = params["filename"]
				}
				raw = strings.ReplaceAll(raw, `\`, "/")
				name := cleanRelPath(raw)
				if name == "" {
					name = path.Base(raw)
				}
				if len(blobs) >= 2000 {
					writeErr(w, http.StatusRequestEntityTooLarge, "memory_import.too_large", "一次最多上传 2000 个文件，请打成 zip")
					return
				}
				blobs = append(blobs, importBlob{name: trunc(name, 300), data: b})
			}
			_ = part.Close()
		}
	}
	if len(blobs) == 0 && strings.TrimSpace(pasted) == "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "请上传导出文件，或粘贴记忆文本")
		return
	}
	if hint != "" && !importSources[hint] {
		writeErr(w, http.StatusBadRequest, "request.invalid", "source 只能是 chatgpt、claude、gemini、claude_code、codex 或 other")
		return
	}
	s.memImportHousekeep(ctx, c.UserID)
	// 每个排队的任务都把上传内容放在内存里，排队太多时先请用户稍后再来
	if memImportWaiting.Load() >= memImportMaxWaiting {
		writeErr(w, http.StatusTooManyRequests, "memory_import.busy", "现在导入的人较多，请过几分钟再试")
		return
	}
	if !memImportLock(c.UserID) {
		writeErr(w, http.StatusTooManyRequests, "memory_import.busy", "上一次导入还在处理中，请稍后再试")
		return
	}
	var names []string
	for _, b := range blobs {
		names = append(names, path.Base(b.name))
	}
	if len(names) == 0 {
		names = []string{"粘贴的文本"}
	}
	fname := trunc(strings.Join(names, "、"), 200)
	size := total + int64(len(pasted))
	var id string
	if err := s.DB.QueryRow(ctx, `INSERT INTO memory_imports (user_id, org_id, status, filename, size) VALUES ($1,$2,'parsing',$3,$4) RETURNING id`,
		c.UserID, c.OrgID, fname, size).Scan(&id); err != nil {
		memImportUnlock(c.UserID)
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	run := func(ctx context.Context) *archiveError {
		defer memImportUnlock(c.UserID)
		p, aerr := parseImport(blobs, pasted, hint)
		if aerr != nil {
			_, _ = s.DB.Exec(ctx, `UPDATE memory_imports SET status='failed', error=$2, updated_at=now() WHERE id=$1`, id, aerr.msg)
			return aerr
		}
		if err := s.memImportFinalize(ctx, c.UserID, c.OrgID, id, p); err != nil {
			log.Printf("memory import %s: finalize failed: %v", id, err)
			_, _ = s.DB.Exec(ctx, `UPDATE memory_imports SET status='failed', error='解析结果保存失败', updated_at=now() WHERE id=$1`, id)
		}
		return nil
	}
	s.audit(r, "memory_import.preview", "memory_import", id, map[string]any{"files": len(blobs), "bytes": size})
	if size <= importLimits.SyncParse {
		if aerr := run(ctx); aerr != nil {
			writeErr(w, aerr.status, strings.Replace(aerr.code, "code.archive", "memory_import.archive", 1), aerr.msg)
			return
		}
		s.memImportGetByID(w, r, id)
		return
	}
	bg := context.WithValue(context.WithoutCancel(ctx), ctxKey{}, c)
	memImportWaiting.Add(1)
	go func() {
		memImportSem <- struct{}{}
		memImportWaiting.Add(-1)
		defer func() { <-memImportSem }()
		gctx, cancel := context.WithTimeout(bg, 10*time.Minute)
		defer cancel()
		_ = run(gctx)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"id": id, "status": "parsing"})
}

// memImportFinalize 标出与现有记忆重复 / 敏感的条目、同名项目，估算 AI 提炼花费，存为待确认的预览。
func (s *Server) memImportFinalize(ctx context.Context, uid, orgID, id string, p *importParsed) error {
	existing := s.existingMemories(ctx, uid)
	ms := s.memorySettings(ctx, uid)
	for i := range p.Memories {
		m := &p.Memories[i]
		for _, e := range existing {
			if memorySimilar(m.Text, e) {
				m.Duplicate = true
				break
			}
		}
		if !ms.IncludeSensitive {
			m.Sensitive = sensitiveLabel(m.Text)
		}
	}
	format := fmtText
	if len(p.Formats) == 1 {
		format = p.Formats[0]
	} else if len(p.Formats) > 1 {
		format = "mixed"
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return err
	}
	stats, _ := json.Marshal(p.Stats)
	_, err = s.DB.Exec(ctx, `UPDATE memory_imports SET status='ready', progress=100, format=$2, stats=$3, payload=$4, updated_at=now() WHERE id=$1`, id, format, stats, payload)
	return err
}

func (s *Server) existingMemories(ctx context.Context, uid string) []string {
	rows, err := s.DB.Query(ctx, `SELECT content FROM memories WHERE user_id=$1`, uid)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil {
			out = append(out, t)
		}
	}
	return out
}

// ---------- 查询 ----------

func (s *Server) memImportGet(w http.ResponseWriter, r *http.Request) {
	s.memImportHousekeep(r.Context(), claimsOf(r).UserID)
	s.memImportGetByID(w, r, chi.URLParam(r, "id"))
}

func (s *Server) memImportGetByID(w http.ResponseWriter, r *http.Request, id string) {
	c := claimsOf(r)
	var status, format, fname string
	var progress int
	var size int64
	var stats, payload, result json.RawMessage
	var errMsg *string
	var created, updated time.Time
	var applied, undone *time.Time
	if s.DB.QueryRow(r.Context(), `SELECT status, progress, format, filename, size, stats, payload, result, error, created_at, updated_at, applied_at, undone_at
		FROM memory_imports WHERE id::text=$1 AND user_id=$2`, id, c.UserID).
		Scan(&status, &progress, &format, &fname, &size, &stats, &payload, &result, &errMsg, &created, &updated, &applied, &undone) != nil {
		writeErr(w, http.StatusNotFound, "memory_import.not_found", "导入记录不存在")
		return
	}
	out := map[string]any{"id": id, "status": status, "progress": progress, "format": format, "filename": fname, "size": size, "stats": stats,
		"error": errMsg, "result": result, "createdAt": created, "updatedAt": updated, "appliedAt": applied, "undoneAt": undone}
	if status == "ready" && len(payload) > 0 {
		var p importParsed
		if json.Unmarshal(payload, &p) == nil {
			out["preview"] = s.memImportView(r.Context(), c, &p)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// memImportView 是给客户端的预览：记忆全文（可编辑）；项目 / 对话只给概要与样例，不回传全部正文。
func (s *Server) memImportView(ctx context.Context, c *auth.Claims, p *importParsed) map[string]any {
	existing := map[string]string{}
	if rows, err := s.DB.Query(ctx, `SELECT id::text, name FROM projects WHERE owner_id=$1 AND org_id=$2`, c.UserID, c.OrgID); err == nil {
		for rows.Next() {
			var id, name string
			if rows.Scan(&id, &name) == nil {
				existing[strings.ToLower(strings.TrimSpace(name))] = id
			}
		}
		rows.Close()
	}
	chatCount := map[string]int{}
	for _, ch := range p.Chats {
		if ch.ProjectRef != "" {
			chatCount[ch.ProjectRef]++
		}
	}
	projects := []map[string]any{}
	for _, pr := range p.Projects {
		files := []impFile{}
		for _, f := range pr.Files {
			files = append(files, impFile{Name: f.Name, Size: f.Size, Skipped: f.Skipped})
		}
		item := map[string]any{"id": pr.ID, "kind": pr.Kind, "name": pr.Name, "description": pr.Description, "source": pr.Source, "cwd": pr.Cwd,
			"instructionsPreview": trunc(pr.Instructions, 400), "instructionsLength": len([]rune(pr.Instructions)), "files": files,
			"chatCount": chatCount[pr.ID], "starter": pr.Starter}
		if eid, ok := existing[strings.ToLower(strings.TrimSpace(pr.Name))]; ok {
			item["conflictProjectId"] = eid
		}
		projects = append(projects, item)
	}
	assistants := []map[string]any{}
	for _, a := range p.Assistants {
		assistants = append(assistants, map[string]any{"id": a.ID, "name": a.Name, "source": a.Source, "origin": a.Origin,
			"instructionsPreview": trunc(a.Instructions, 400), "instructionsLength": len([]rune(a.Instructions))})
	}
	chats := []map[string]any{}
	for _, ch := range p.Chats {
		sample := []map[string]any{}
		for i := 0; i < len(ch.Messages) && i < 2; i++ {
			sample = append(sample, map[string]any{"role": ch.Messages[i].Role, "text": trunc(ch.Messages[i].Text, 200)})
		}
		chats = append(chats, map[string]any{"id": ch.ID, "kind": ch.Kind, "title": ch.Title, "source": ch.Source, "projectRef": ch.ProjectRef, "cwd": ch.Cwd,
			"createdAt": ch.CreatedAt, "updatedAt": ch.UpdatedAt, "messageCount": len(ch.Messages), "truncated": ch.Truncated, "sample": sample})
	}
	return map[string]any{"formats": p.Formats, "stats": p.Stats, "memories": p.Memories, "projects": projects, "assistants": assistants, "chats": chats,
		"warnings": p.Warnings, "skippedFiles": p.Skipped, "aiDistill": s.distillEstimate(ctx, c.UserID, p, "")}
}

func (s *Server) memImportList(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	s.memImportHousekeep(r.Context(), c.UserID)
	rows, err := s.DB.Query(r.Context(), `SELECT id::text, status, progress, format, filename, size, stats, result, error, created_at, applied_at, undone_at
		FROM memory_imports WHERE user_id=$1 ORDER BY created_at DESC LIMIT 50`, c.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, status, format, fname string
		var progress int
		var size int64
		var stats, result json.RawMessage
		var errMsg *string
		var created time.Time
		var applied, undone *time.Time
		if rows.Scan(&id, &status, &progress, &format, &fname, &size, &stats, &result, &errMsg, &created, &applied, &undone) == nil {
			out = append(out, map[string]any{"id": id, "status": status, "progress": progress, "format": format, "filename": fname, "size": size,
				"stats": stats, "result": result, "error": errMsg, "createdAt": created, "appliedAt": applied, "undoneAt": undone})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// ---------- AI 提炼（默认关闭，需确认，会消耗额度） ----------

const distillMaxInput = 24000

// distillMaterial 取会话里用户说的话（每条前 300 字），作为提炼“开发偏好与项目约定”的材料。
func distillMaterial(p *importParsed, chatIDs map[string]bool) (string, string) {
	var sb strings.Builder
	src := map[string]int{}
	for _, ch := range p.Chats {
		if ch.Kind != "session" || (chatIDs != nil && !chatIDs[ch.ID]) {
			continue
		}
		src[ch.Source]++
		fmt.Fprintf(&sb, "## 会话《%s》（目录：%s）\n", trunc(ch.Title, 60), cwdBase(ch.Cwd))
		for _, m := range ch.Messages {
			if m.Role == "user" {
				sb.WriteString("- " + trunc(strings.Join(strings.Fields(m.Text), " "), 300) + "\n")
			}
			if sb.Len() > distillMaxInput {
				break
			}
		}
		if sb.Len() > distillMaxInput {
			break
		}
	}
	best, n := "claude_code", 0
	for k, v := range src {
		if v > n {
			best, n = k, v
		}
	}
	return sb.String(), best
}

const distillSystem = "你是一位细心的助手。下面是用户在编码助手里说过的话（只有用户一方）。请从中提炼用户长期稳定的“开发偏好与项目约定”（如语言与框架偏好、代码风格、提交与测试习惯、沟通方式），每条一行、用“- ”开头、一句话、不超过 60 字，最多 20 条。只写材料里有依据的内容，不要编造，不要包含密码、密钥、路径中的个人信息。没有可提炼的就只输出“无”。"

// distillEstimate 估算提炼的 tokens 与花费（按字符粗估：输入约 字符数/2，输出按 800）。
func (s *Server) distillEstimate(ctx context.Context, uid string, p *importParsed, model string) map[string]any {
	material, _ := distillMaterial(p, nil)
	out := map[string]any{"available": false, "defaultEnabled": false}
	if strings.TrimSpace(material) == "" {
		out["reason"] = "没有可提炼的编码会话"
		return out
	}
	m := s.pickReflectModel(ctx, uid, model)
	if m == nil {
		out["reason"] = "没有可用的模型"
		return out
	}
	u := usageCounts{In: len([]rune(material+distillSystem))/2 + 50, Out: 800}
	cfg := s.billingCfg(ctx)
	cost := costMicro(u, m.Price)
	out["available"] = true
	out["model"] = m.Slug
	out["estInputTokens"] = u.In
	out["estOutputTokens"] = u.Out
	out["estCost"] = float64(cost) / microPerUnit
	out["currency"] = cfg.Currency
	out["symbol"] = cfg.Symbol
	return out
}

// distillRun 调用模型提炼，按实际用量记账；返回提炼出的条目。
func (s *Server) distillRun(ctx context.Context, uid, orgID string, m *reflectModel, material string) ([]string, error) {
	msgs := []gateway.Message{{Role: "system", Content: distillSystem}, {Role: "user", Content: material}}
	gctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	events := make(chan gateway.Event, 16)
	started := time.Now()
	routes, lineID := s.auxRoutes(ctx, m.Cands, m.Slug, uid, orgID, purposeInput{Internal: "memory_import"})
	go s.streamRouted(gctx, routes, func(c routeCand, apiKey string) gateway.Request {
		return gateway.Request{BaseURL: c.BaseURL, APIKey: apiKey, Model: c.Upstream, Messages: msgs}
	}, events)
	var text strings.Builder
	var u usageCounts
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
			u.In += e.Usage.Input
			u.Out += e.Usage.Output
			u.Cached += e.Usage.CachedInput
			u.CacheWrite += e.Usage.CacheWrite
		}
		text.WriteString(e.Text)
	}
	content := strings.TrimSpace(text.String())
	if !usageSeen {
		u.In, u.Out = len([]rune(material))/2, len([]rune(content))/2
	}
	if genErr == nil || content != "" {
		ref := withLine(upc.ref(), lineID)
		ref.Purpose, ref.PurposeReason = s.purposeOf(ctx, purposeInput{Internal: "memory_import"})
		ref.Scene = "title_summary"
		s.settleUp(context.WithoutCancel(ctx), orgID, uid, "", m.Slug, u, costMicro(u, m.Price), time.Since(started), "done", ref)
	}
	if genErr != nil {
		return nil, genErr
	}
	var out []string
	for _, ln := range splitImportMemoryLines(content) {
		if ln == "无" || strings.HasPrefix(ln, "无可") {
			continue
		}
		out = append(out, ln)
		if len(out) >= 20 {
			break
		}
	}
	return out, nil
}

// ---------- 应用 ----------

type memImportApplyIn struct {
	ImportID   string `json:"importId"`
	Selections *struct {
		Memories   []string `json:"memories"`
		Projects   []string `json:"projects"`
		Assistants []string `json:"assistants"`
		Chats      []string `json:"chats"`
	} `json:"selections"`
	Edits struct {
		Memories map[string]string `json:"memories"`
		Projects map[string]struct {
			Name string `json:"name"`
		} `json:"projects"`
	} `json:"edits"`
	Options struct {
		ProjectConflict string `json:"projectConflict"` // merge（默认）| rename
		AIDistill       bool   `json:"aiDistill"`
		AIConfirm       bool   `json:"aiConfirm"`
		Model           string `json:"model"`
	} `json:"options"`
}

type impResultItem struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"` // imported | merged | skipped | failed
	Reason string `json:"reason,omitempty"`
}

const memImportMaxWaiting = 6

var memImportWaiting atomic.Int32

type impRestore struct {
	ProjectID    string `json:"projectId"`
	Instructions string `json:"instructions"`
	Merged       string `json:"merged,omitempty"` // 合并后的内容；撤销时据此判断用户之后有没有改过
	Added        string `json:"added,omitempty"`  // 这次导入加进去的部分
}

type impCount struct {
	Imported int `json:"imported"`
	Merged   int `json:"merged,omitempty"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
}

type impResult struct {
	Memories   impCount        `json:"memories"`
	Projects   impCount        `json:"projects"`
	Files      impCount        `json:"files"`
	Assistants impCount        `json:"assistants"`
	Chats      impCount        `json:"chats"`
	Messages   int             `json:"messages"`
	Distill    map[string]any  `json:"distill,omitempty"`
	Items      []impResultItem `json:"items"`
	Restore    []impRestore    `json:"restore,omitempty"`
	Undone     map[string]int  `json:"undone,omitempty"`
}

func (res *impResult) item(kind, id, name, status, reason string) {
	if len(res.Items) < 2000 {
		res.Items = append(res.Items, impResultItem{Kind: kind, ID: id, Name: trunc(name, 120), Status: status, Reason: reason})
	}
}

func (s *Server) memImportApply(w http.ResponseWriter, r *http.Request) {
	var in memImportApplyIn
	if !decode(w, r, &in) {
		return
	}
	if in.Selections == nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "selections 必填：要导入哪些条目")
		return
	}
	switch in.Options.ProjectConflict {
	case "":
		in.Options.ProjectConflict = "merge"
	case "merge", "rename":
	default:
		writeErr(w, http.StatusBadRequest, "request.invalid", "projectConflict 只能是 merge 或 rename")
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	if in.Options.AIDistill && !in.Options.AIConfirm {
		writeErr(w, http.StatusBadRequest, "memory_import.confirm_required", "AI 提炼会消耗额度，请先确认（aiConfirm=true）")
		return
	}
	s.memImportHousekeep(ctx, c.UserID)
	var payload json.RawMessage
	var status string
	if s.DB.QueryRow(ctx, `SELECT status, payload FROM memory_imports WHERE id::text=$1 AND user_id=$2`, in.ImportID, c.UserID).Scan(&status, &payload) != nil {
		writeErr(w, http.StatusNotFound, "memory_import.not_found", "导入记录不存在")
		return
	}
	if status != "ready" || len(payload) == 0 {
		writeErr(w, http.StatusConflict, "memory_import.not_ready", "这次导入当前不能执行（状态："+status+"）")
		return
	}
	var p importParsed
	if json.Unmarshal(payload, &p) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	var dm *reflectModel
	if in.Options.AIDistill {
		material, _ := distillMaterial(&p, toSet(in.Selections.Chats))
		if strings.TrimSpace(material) == "" {
			writeErr(w, http.StatusBadRequest, "memory_import.nothing_to_distill", "勾选的条目里没有编码会话，无法 AI 提炼")
			return
		}
		if dm = s.pickReflectModel(ctx, c.UserID, in.Options.Model); dm == nil {
			writeErr(w, http.StatusServiceUnavailable, "memory_import.no_model", "没有可用的模型，请联系管理员配置，或检查当前套餐是否包含该模型")
			return
		}
		est := costMicro(usageCounts{In: len([]rune(material))/2 + 50, Out: 800}, dm.Price)
		if !dm.Price.free() && s.gateWrite(w, ctx, c.UserID, c.OrgID, est) {
			return
		}
	}
	if !memImportLock(c.UserID) {
		writeErr(w, http.StatusTooManyRequests, "memory_import.busy", "上一次导入还在处理中，请稍后再试")
		return
	}
	tag, err := s.DB.Exec(ctx, `UPDATE memory_imports SET status='applying', progress=0, updated_at=now() WHERE id::text=$1 AND user_id=$2 AND status='ready'`, in.ImportID, c.UserID)
	if err != nil || tag.RowsAffected() != 1 {
		memImportUnlock(c.UserID)
		writeErr(w, http.StatusConflict, "memory_import.not_ready", "这次导入当前不能执行")
		return
	}
	s.audit(r, "memory_import.apply", "memory_import", in.ImportID, map[string]any{"memories": len(in.Selections.Memories), "projects": len(in.Selections.Projects),
		"chats": len(in.Selections.Chats), "assistants": len(in.Selections.Assistants), "aiDistill": in.Options.AIDistill})
	bg := context.WithValue(context.WithoutCancel(ctx), ctxKey{}, c)
	go func() {
		defer memImportUnlock(c.UserID)
		memImportSem <- struct{}{}
		defer func() { <-memImportSem }()
		actx, cancel := context.WithTimeout(bg, 20*time.Minute)
		defer cancel()
		res, err := s.memImportRun(actx, c, in.ImportID, &p, &in, dm)
		b, _ := json.Marshal(res)
		if err != nil {
			log.Printf("memory import %s: apply failed: %v", in.ImportID, err)
			_, _ = s.DB.Exec(context.WithoutCancel(actx), `UPDATE memory_imports SET status='failed', error='导入中途出错，已完成的部分可撤销', result=$2, payload=NULL, applied_at=now(), updated_at=now() WHERE id=$1`, in.ImportID, b)
			return
		}
		_, _ = s.DB.Exec(context.WithoutCancel(actx), `UPDATE memory_imports SET status='done', progress=100, result=$2, payload=NULL, applied_at=now(), updated_at=now() WHERE id=$1`, in.ImportID, b)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"id": in.ImportID, "status": "applying"})
}

func toSet(ids []string) map[string]bool {
	m := map[string]bool{}
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// memImportRun 执行导入。每类条目独立处理，单条失败记入明细、不影响其余；出错返回已完成部分的结果（可撤销）。
func (s *Server) memImportRun(ctx context.Context, c *auth.Claims, importID string, p *importParsed, in *memImportApplyIn, dm *reflectModel) (*impResult, error) {
	res := &impResult{Items: []impResultItem{}}
	uid, orgID := c.UserID, c.OrgID
	selMem, selProj, selAsst, selChat := toSet(in.Selections.Memories), toSet(in.Selections.Projects), toSet(in.Selections.Assistants), toSet(in.Selections.Chats)
	totalUnits := len(selChat) + 3
	done := 0
	progress := func() {
		done++
		if done%10 == 0 || done == totalUnits {
			_, _ = s.DB.Exec(ctx, `UPDATE memory_imports SET progress=$2, updated_at=now() WHERE id=$1`, importID, min(99, done*100/max(1, totalUnits)))
		}
	}

	// 1. 记忆
	ms := s.memorySettings(ctx, uid)
	existing := s.existingMemories(ctx, uid)
	count := len(existing)
	insertMem := func(text, source, category, id string) {
		text = trunc(strings.TrimSpace(text), memItemMaxLen)
		switch {
		case text == "":
			return
		case count >= memMax:
			res.Memories.Skipped++
			res.item("memory", id, text, "skipped", fmt.Sprintf("记忆已达上限（%d 条）", memMax))
			return
		case !ms.IncludeSensitive && sensitiveLabel(text) != "":
			res.Memories.Skipped++
			res.item("memory", id, text, "skipped", "涉及敏感话题（"+sensitiveLabel(text)+"），设置里未允许记忆敏感内容")
			return
		}
		for _, e := range existing {
			if memorySimilar(text, e) {
				res.Memories.Skipped++
				res.item("memory", id, text, "skipped", "与已有记忆重复")
				return
			}
		}
		if _, err := s.DB.Exec(ctx, `INSERT INTO memories (user_id, content, source, category, import_id) VALUES ($1,$2,$3,$4,$5)`,
			uid, text, "import:"+source, category, importID); err != nil {
			res.Memories.Failed++
			res.item("memory", id, text, "failed", "写入失败")
			return
		}
		existing = append(existing, text)
		count++
		res.Memories.Imported++
	}
	for _, m := range p.Memories {
		if !selMem[m.ID] {
			continue
		}
		text := m.Text
		if e, ok := in.Edits.Memories[m.ID]; ok {
			text = e
		}
		insertMem(text, m.Source, memoryCategory(text), m.ID)
	}
	progress()

	// 2. 项目（含知识库文件）
	g := s.planGate(ctx, uid, orgID)
	projMap := map[string]string{} // 预览里的项目 ID → Lunaris 项目 ID
	existingProj := map[string]struct{ id, ins string }{}
	if rows, err := s.DB.Query(ctx, `SELECT id::text, name, instructions FROM projects WHERE owner_id=$1 AND org_id=$2`, uid, orgID); err == nil {
		for rows.Next() {
			var id, name, ins string
			if rows.Scan(&id, &name, &ins) == nil {
				existingProj[strings.ToLower(strings.TrimSpace(name))] = struct{ id, ins string }{id, ins}
			}
		}
		rows.Close()
	}
	storage := s.storageBytes(ctx, uid, orgID)
	for _, pr := range p.Projects {
		if !selProj[pr.ID] {
			continue
		}
		name := strings.TrimSpace(pr.Name)
		if e, ok := in.Edits.Projects[pr.ID]; ok && strings.TrimSpace(e.Name) != "" {
			name = trunc(e.Name, 100)
		}
		var pid string
		if ex, ok := existingProj[strings.ToLower(name)]; ok && in.Options.ProjectConflict == "merge" {
			pid = ex.id
			if ins := strings.TrimSpace(pr.Instructions); ins != "" && !strings.Contains(ex.ins, ins) {
				merged := ins
				if strings.TrimSpace(ex.ins) != "" {
					merged = ex.ins + "\n\n" + ins
				}
				if _, err := s.DB.Exec(ctx, `UPDATE projects SET instructions=$3 WHERE id=$1 AND owner_id=$2`, pid, uid, merged); err == nil {
					res.Restore = append(res.Restore, impRestore{ProjectID: pid, Instructions: ex.ins, Merged: merged, Added: strings.TrimPrefix(merged, ex.ins)})
					ex.ins = merged
					existingProj[strings.ToLower(name)] = ex
				}
			}
			res.Projects.Merged++
			res.item("project", pr.ID, name, "merged", "并入同名项目")
		} else {
			if ok {
				base := name
				for i := 1; ; i++ {
					name = base + "（导入）"
					if i > 1 {
						name = fmt.Sprintf("%s（导入 %d）", base, i)
					}
					if _, taken := existingProj[strings.ToLower(name)]; !taken {
						break
					}
				}
			}
			if g.planRow != nil && g.Limits.MaxProjects > 0 && s.countProjects(ctx, uid, orgID) >= g.Limits.MaxProjects {
				res.Projects.Skipped++
				res.item("project", pr.ID, name, "skipped", fmt.Sprintf("项目数已达套餐上限（%d 个）", g.Limits.MaxProjects))
				continue
			}
			var err error
			pid, err = s.insertImportedProject(ctx, uid, orgID, importID, name, pr)
			if err != nil {
				res.Projects.Failed++
				res.item("project", pr.ID, name, "failed", "创建失败")
				continue
			}
			existingProj[strings.ToLower(name)] = struct{ id, ins string }{pid, pr.Instructions}
			res.Projects.Imported++
			res.item("project", pr.ID, name, "imported", "")
		}
		projMap[pr.ID] = pid
		for _, f := range pr.Files {
			if f.Skipped != "" {
				res.Files.Skipped++
				res.item("file", pr.ID, f.Name, "skipped", f.Skipped)
				continue
			}
			size := int64(len(f.Text))
			if g.planRow != nil {
				if m := g.Limits.MaxStorageMB; m > 0 && storage+size > int64(m)<<20 {
					res.Files.Skipped++
					res.item("file", pr.ID, f.Name, "skipped", fmt.Sprintf("文件总容量超过套餐上限（%dMB）", m))
					continue
				}
			}
			fname := cleanRelPath(f.Name)
			if fname == "" {
				fname = "文档.md"
			}
			mt := "text/plain"
			if strings.HasSuffix(strings.ToLower(fname), ".md") {
				mt = "text/markdown"
			}
			if _, err := s.DB.Exec(ctx, `INSERT INTO files (org_id, owner_id, project_id, name, mime, size, data, text_content, import_id) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
				orgID, uid, pid, fname, mt, len(f.Text), []byte(f.Text), f.Text, importID); err != nil {
				res.Files.Failed++
				res.item("file", pr.ID, fname, "failed", "写入失败")
				continue
			}
			storage += size
			res.Files.Imported++
		}
	}
	progress()

	// 3. 助手指令（全局 CLAUDE.md / AGENTS.md）
	for _, a := range p.Assistants {
		if !selAsst[a.ID] {
			continue
		}
		if _, err := s.DB.Exec(ctx, `INSERT INTO assistants (org_id, owner_id, name, description, instructions, source, import_id) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
			orgID, uid, trunc(a.Name, 100), "从 "+sourceLabel(a.Source)+" 导入的指令", a.Instructions, "import:"+a.Source, importID); err != nil {
			res.Assistants.Failed++
			res.item("assistant", a.ID, a.Name, "failed", "创建失败")
			continue
		}
		res.Assistants.Imported++
		res.item("assistant", a.ID, a.Name, "imported", "")
	}
	progress()

	// 4. 对话 / 会话
	for i := range p.Chats {
		ch := &p.Chats[i]
		if !selChat[ch.ID] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return res, err
		}
		var pid *string
		if id, ok := projMap[ch.ProjectRef]; ok {
			pid = &id
		}
		n, err := s.insertImportedChat(ctx, uid, orgID, importID, pid, ch)
		if err != nil {
			res.Chats.Failed++
			res.item("chat", ch.ID, ch.Title, "failed", "写入失败")
		} else {
			res.Chats.Imported++
			res.Messages += n
		}
		progress()
	}

	// 5. AI 提炼（只有用户确认后才会走到这里）
	if dm != nil {
		material, src := distillMaterial(p, selChat)
		items, err := s.distillRun(ctx, uid, orgID, dm, material)
		if err != nil {
			res.Distill = map[string]any{"ok": false, "error": "AI 提炼失败：" + trunc(err.Error(), 120)}
		} else {
			before := res.Memories.Imported
			for i, t := range items {
				insertMem(t, src, "dev", fmt.Sprintf("ai%d", i+1))
			}
			res.Distill = map[string]any{"ok": true, "model": dm.Slug, "suggested": len(items), "imported": res.Memories.Imported - before}
		}
	}
	return res, nil
}

func (s *Server) insertImportedProject(ctx context.Context, uid, orgID, importID, name string, pr impProject) (string, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO projects (org_id, owner_id, name, instructions, goal, source, import_id) VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
		orgID, uid, name, pr.Instructions, pr.Description, "import:"+pr.Source, importID).Scan(&id); err != nil {
		return "", err
	}
	mainID, err := insertMainChat(ctx, tx, id, orgID, uid, name)
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE chats SET source=$2, import_id=$3 WHERE id=$1`, mainID, "import:"+pr.Source, importID); err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

// insertImportedChat 写入一个对话：消息按顺序串成父子链（线性），保留原时间（缺失或倒序时顺延 1 毫秒保证顺序）。
func (s *Server) insertImportedChat(ctx context.Context, uid, orgID, importID string, projectID *string, ch *impChat) (int, error) {
	if len(ch.Messages) == 0 {
		return 0, errors.New("empty")
	}
	now := time.Now().UTC()
	created := now
	if ch.CreatedAt != nil {
		created = *ch.CreatedAt
	} else if ch.Messages[0].At != nil {
		created = *ch.Messages[0].At
	}
	title := ch.Title
	if title == "" {
		title = "导入的对话"
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	chatID := newUUID()
	if _, err := tx.Exec(ctx, `INSERT INTO chats (id, org_id, user_id, title, project_id, source, import_id, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8)`,
		chatID, orgID, uid, title, projectID, "import:"+ch.Source, importID, created); err != nil {
		return 0, err
	}
	b := &pgx.Batch{}
	var parent *string
	last := created.Add(-time.Millisecond)
	for _, m := range ch.Messages {
		at := last.Add(time.Millisecond)
		if m.At != nil && m.At.After(last) {
			at = *m.At
		}
		last = at
		id := newUUID()
		content, _ := json.Marshal(map[string]string{"text": m.Text})
		b.Queue(`INSERT INTO messages (id, chat_id, parent_id, role, content, status, created_at) VALUES ($1,$2,$3,$4,$5,'done',$6)`, id, chatID, parent, m.Role, content, at)
		parent = &id
	}
	updated := last
	if ch.UpdatedAt != nil && ch.UpdatedAt.After(updated) {
		updated = *ch.UpdatedAt
	}
	b.Queue(`UPDATE chats SET current_leaf_id=$2, updated_at=$3 WHERE id=$1`, chatID, *parent, updated)
	br := tx.SendBatch(ctx, b)
	for i := 0; i < b.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			br.Close()
			return 0, err
		}
	}
	if err := br.Close(); err != nil {
		return 0, err
	}
	return len(ch.Messages), tx.Commit(ctx)
}

// ---------- 撤销 ----------

func (s *Server) memImportUndo(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	var status string
	var result json.RawMessage
	if s.DB.QueryRow(ctx, `SELECT status, result FROM memory_imports WHERE id::text=$1 AND user_id=$2`, id, c.UserID).Scan(&status, &result) != nil {
		writeErr(w, http.StatusNotFound, "memory_import.not_found", "导入记录不存在")
		return
	}
	if status != "done" && status != "failed" {
		writeErr(w, http.StatusConflict, "memory_import.not_undoable", "只有已完成（或中途失败）的导入可以撤销（当前状态："+status+"）")
		return
	}
	var res impResult
	_ = json.Unmarshal(result, &res)
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	undone := map[string]int{}
	for i := len(res.Restore) - 1; i >= 0; i-- { // 恢复被合并项目原来的指令
		// 导入之后又改过说明的：只去掉导入加进去的那一段，保留用户的修改
		x := res.Restore[i]
		_, _ = tx.Exec(ctx, `UPDATE projects SET instructions=CASE WHEN $4='' OR instructions=$4 THEN $3 ELSE replace(instructions,$5,'') END WHERE id::text=$1 AND owner_id=$2`,
			x.ProjectID, c.UserID, x.Instructions, x.Merged, x.Added)
	}
	for _, q := range []struct{ key, sql string }{
		{"chats", `DELETE FROM chats WHERE import_id=$1 AND user_id=$2`},
		{"files", `DELETE FROM files WHERE import_id=$1 AND owner_id=$2`},
		{"memories", `DELETE FROM memories WHERE import_id=$1 AND user_id=$2`},
		{"assistants", `DELETE FROM assistants WHERE import_id=$1 AND owner_id=$2`},
		{"projects", `DELETE FROM projects WHERE import_id=$1 AND owner_id=$2`},
	} {
		tag, err := tx.Exec(ctx, q.sql, id, c.UserID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		undone[q.key] = int(tag.RowsAffected())
	}
	res.Undone = undone
	b, _ := json.Marshal(res)
	if _, err := tx.Exec(ctx, `UPDATE memory_imports SET status='undone', result=$2, undone_at=now(), updated_at=now() WHERE id=$1`, id, b); err != nil || tx.Commit(ctx) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "memory_import.undo", "memory_import", id, undone)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "undone", "undone": undone})
}
