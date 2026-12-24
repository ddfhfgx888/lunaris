package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 项目 = 总助手（主对话，kind='main'）+ 子线程（副助手，kind='thread'）。

const (
	maxParallelThreads = 4                // 一个项目同时运行的子线程上限
	threadRunTimeout   = 10 * time.Minute // 单个子线程最长运行时间
	threadSummaryChars = 300
	threadResultChars  = 8000
	libraryFileMax     = 1 << 20 // save_to_library 单个文件上限
	seedFilesMax       = 50      // 云端 Code 会话写入的项目文件数上限
	seedBytesMax       = 2 << 20 // ……与总字节数上限
)

// threadGate 记录进行中的生成与每个项目已占用的子线程名额（进程内状态）。
type threadGate struct {
	mu    sync.Mutex
	gens  map[string]int
	slots map[string]int
	stops map[string]map[*context.CancelFunc]struct{} // 对话 id → 正在进行的生成
}

// track 返回可以被 stop 取消的 ctx；结束时必须调用 done。
func (g *threadGate) track(ctx context.Context, chatID string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	key := &cancel
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stops == nil {
		g.stops = map[string]map[*context.CancelFunc]struct{}{}
	}
	if g.stops[chatID] == nil {
		g.stops[chatID] = map[*context.CancelFunc]struct{}{}
	}
	g.stops[chatID][key] = struct{}{}
	return ctx, func() {
		cancel()
		g.mu.Lock()
		defer g.mu.Unlock()
		if delete(g.stops[chatID], key); len(g.stops[chatID]) == 0 {
			delete(g.stops, chatID)
		}
	}
}

// stop 中止这些对话正在进行的生成（停止、删除时用），返回是否有正在进行的。
func (g *threadGate) stop(chatIDs ...string) (found bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, id := range chatIDs {
		for cancel := range g.stops[id] {
			(*cancel)()
			found = true
		}
	}
	return found
}

func (g *threadGate) beginGen(chatID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.gens == nil {
		g.gens = map[string]int{}
	}
	g.gens[chatID]++
}

func (g *threadGate) endGen(chatID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.gens[chatID]--; g.gens[chatID] <= 0 {
		delete(g.gens, chatID)
	}
}

func (g *threadGate) generating(chatID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.gens[chatID] > 0
}

func (g *threadGate) acquire(projectID string, limit int) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.slots == nil {
		g.slots = map[string]int{}
	}
	if g.slots[projectID] >= limit {
		return false
	}
	g.slots[projectID]++
	return true
}

func (g *threadGate) release(projectID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.slots[projectID]--; g.slots[projectID] <= 0 {
		delete(g.slots, projectID)
	}
}

// effectiveStatus：正在生成的子线程显示 running（等待用户决策或确认的除外）。
func (g *threadGate) effectiveStatus(chatID, st string) string {
	if st == "" {
		st = "idle"
	}
	if st != "waiting" && g.generating(chatID) {
		return "running"
	}
	return st
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// decisionOf 把 waiting 状态的 thread_note 转成接口里的 decision；其他状态为 nil。
func decisionOf(status, note string) any {
	if status != "waiting" || note == "" {
		return nil
	}
	var d struct {
		Question string   `json:"question"`
		Options  []string `json:"options"`
	}
	if json.Unmarshal([]byte(note), &d) != nil {
		return nil
	}
	if d.Options == nil {
		d.Options = []string{}
	}
	return map[string]any{"question": d.Question, "options": d.Options}
}

// ---------- 主对话 ----------

// insertMainChat 建主对话并回填 projects.main_chat_id。
func insertMainChat(ctx context.Context, q rowQuerier, projectID, orgID, uid, title string) (string, error) {
	var id string
	if err := q.QueryRow(ctx,
		`INSERT INTO chats (org_id,user_id,title,project_id,kind,client) VALUES ($1,$2,$3,$4,'main',$5) RETURNING id`,
		orgID, uid, title, projectID, nullIfEmpty(clientFrom(ctx))).Scan(&id); err != nil {
		return "", err
	}
	var one int
	if err := q.QueryRow(ctx, `UPDATE projects SET main_chat_id=$2 WHERE id=$1 RETURNING 1`, projectID, id).Scan(&one); err != nil {
		return "", err
	}
	return id, nil
}

// ensureMainChat 返回项目的主对话 ID；老项目没有时惰性创建（并发安全）。
func (s *Server) ensureMainChat(ctx context.Context, projectID, orgID, uid string) (string, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var main *string
	var name string
	if err := tx.QueryRow(ctx, `SELECT main_chat_id, name FROM projects WHERE id=$1 AND owner_id=$2 FOR UPDATE`, projectID, uid).Scan(&main, &name); err != nil {
		return "", err
	}
	if main != nil {
		return *main, nil
	}
	id, err := insertMainChat(ctx, tx, projectID, orgID, uid, name)
	if err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

// ---------- Code 关联 ----------

// projectCodeInput 读取项目保存的 Code 配置；没有或不属于该用户时返回 nil。
func (s *Server) projectCodeInput(ctx context.Context, projectID, uid string) *codeInput {
	var raw []byte
	if s.DB.QueryRow(ctx, `SELECT code FROM projects WHERE id::text=$1 AND owner_id=$2`, projectID, uid).Scan(&raw) != nil || len(raw) == 0 {
		return nil
	}
	var ci codeInput
	if json.Unmarshal(raw, &ci) != nil {
		return nil
	}
	return &ci
}

// seedProjectFiles 把项目里可读的文本文件写进云端会话目录（最多 50 个、总计 2MB；尽力而为）。
func (s *Server) seedProjectFiles(ctx context.Context, uid, orgID, projectID, dir string) {
	rows, err := s.DB.Query(ctx,
		`SELECT f.name, f.text_content FROM files f JOIN projects p ON p.id=f.project_id
		 WHERE f.project_id::text=$1 AND p.owner_id=$2 AND f.text_content IS NOT NULL ORDER BY f.created_at`, projectID, uid)
	if err != nil {
		return
	}
	type pf struct{ rel, text string }
	var list []pf
	total := 0
	for rows.Next() {
		var name, text string
		if rows.Scan(&name, &text) != nil || len(list) >= seedFilesMax {
			continue
		}
		rel := cleanRelPath(name)
		if rel == "" || total+len(text) > seedBytesMax {
			continue
		}
		total += len(text)
		list = append(list, pf{rel, text})
	}
	rows.Close()
	if len(list) == 0 {
		return
	}
	id, cl, err := s.ensureSandbox(ctx, uid, orgID)
	if err != nil {
		return
	}
	for _, f := range list {
		_ = cl.WriteFile(ctx, id, strings.TrimRight(dir, "/")+"/"+f.rel, []byte(f.text))
	}
}

// ---------- 子线程状态 ----------

func (s *Server) threadWaitingConfirm(ctx context.Context, chatID, label string) {
	note, _ := json.Marshal(map[string]any{"question": "等待你确认工具调用：" + label, "options": []string{}, "toolConfirm": true})
	_, _ = s.DB.Exec(context.WithoutCancel(ctx), `UPDATE chats SET thread_status='waiting', thread_note=$2 WHERE id=$1`, chatID, string(note))
}

func (s *Server) threadResumeRunning(ctx context.Context, chatID string) {
	_, _ = s.DB.Exec(context.WithoutCancel(ctx), `UPDATE chats SET thread_status='running', thread_note=NULL WHERE id=$1 AND thread_status='waiting'`, chatID)
}

// finishThread 在一轮生成结束后收尾：正常结束置 idle 并存摘要；出错写错误；已在等待用户决策则保持 waiting。
func (s *Server) finishThread(ctx context.Context, chatID, status, errMsg, final string, waiting bool) {
	if waiting {
		return
	}
	note := trunc(final, threadSummaryChars)
	switch status {
	case "error":
		note = "出错：" + trunc(errMsg, 200)
	case "stopped":
		if note == "" {
			note = "已中止"
		}
	}
	_, _ = s.DB.Exec(ctx, `UPDATE chats SET thread_status='idle', thread_note=$2 WHERE id=$1`, chatID, note)
}

// failInterruptedThreads：服务重启后进程内的运行已经丢失，把仍标记为 running 的子线程恢复为 idle。
func (s *Server) failInterruptedThreads(ctx context.Context) {
	_, _ = s.DB.Exec(ctx, `UPDATE chats SET thread_status='idle', thread_note='服务重启中断' WHERE kind='thread' AND thread_status='running'
		AND NOT EXISTS (SELECT 1 FROM messages m JOIN server_instances i ON i.id=m.gen_instance
			WHERE m.chat_id=chats.id AND m.status='streaming' AND i.seen_at > now() - make_interval(secs => $1))`, instanceDeadAfter.Seconds())
}

// runThread 在后台为子线程跑一轮生成（复用 generate，输出丢弃）；名额在结束时归还。
func (s *Server) runThread(ctx context.Context, c *auth.Claims, projectID, threadID, task string) {
	defer s.tg.release(projectID)
	fin := context.WithoutCancel(ctx)
	defer func() {
		if r := recover(); r != nil {
			_, _ = s.DB.Exec(fin, `UPDATE chats SET thread_status='idle', thread_note='出错：内部错误' WHERE id=$1`, threadID)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, threadRunTimeout)
	defer cancel()
	_, fail := s.generate(ctx, genReq{
		Claims: c, ChatID: threadID, Background: true,
		In: sendReq{Text: task, Model: s.resolveDefaultModel(ctx, c.UserID, "subagent"), Tools: []string{"web_search"}},
	}, func() emitter { return discardSink{} })
	switch {
	case fail != nil:
		_, _ = s.DB.Exec(fin, `UPDATE chats SET thread_status='idle', thread_note=$2 WHERE id=$1`, threadID, "出错："+trunc(fail.Msg, 200))
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		_, _ = s.DB.Exec(fin, `UPDATE chats SET thread_status='idle', thread_note='运行超过 10 分钟，已中止' WHERE id=$1 AND thread_status<>'waiting'`, threadID)
	}
}

// runCloudPiThread 在云端沙箱中为项目子线程运行一轮 Pi（或内置云端 Code）编码；名额在结束时归还。
func (s *Server) runCloudPiThread(ctx context.Context, c *auth.Claims, projectID, threadID, dir, task, model string) {
	defer s.tg.release(projectID)
	fin := context.WithoutCancel(ctx)
	defer func() {
		if r := recover(); r != nil {
			_, _ = s.DB.Exec(fin, `UPDATE chats SET thread_status='idle', thread_note='出错：内部错误' WHERE id=$1`, threadID)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, threadRunTimeout)
	defer cancel()
	s.seedProjectFiles(ctx, c.UserID, c.OrgID, projectID, dir)
	if model == "" {
		model = s.resolveDefaultModel(ctx, c.UserID, "subagent")
	}
	_, fail := s.generate(ctx, genReq{
		Claims: c, ChatID: threadID, Background: true, AllowCode: true,
		In: sendReq{Text: task, Model: model},
	}, func() emitter { return discardSink{} })
	switch {
	case fail != nil:
		_, _ = s.DB.Exec(fin, `UPDATE chats SET thread_status='idle', thread_note=$2 WHERE id=$1`, threadID, "出错："+trunc(fail.Msg, 200))
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		_, _ = s.DB.Exec(fin, `UPDATE chats SET thread_status='idle', thread_note='运行超过 10 分钟，已中止' WHERE id=$1 AND thread_status<>'waiting'`, threadID)
	}
}

// runLocalPiThread 把项目编码子线程派发到已连接的本机桌面端（Windows / macOS）执行 Pi 编码；名额在结束时归还。
func (s *Server) runLocalPiThread(ctx context.Context, dev *wsConn, projectID, threadID, title, task, dir, perm, model string) {
	defer s.tg.release(projectID)
	s.tg.beginGen(threadID)
	defer s.tg.endGen(threadID)
	fin := context.WithoutCancel(ctx)
	defer func() {
		if r := recover(); r != nil {
			_, _ = s.DB.Exec(fin, `UPDATE chats SET thread_status='idle', thread_note='出错：内部错误' WHERE id=$1`, threadID)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, threadRunTimeout)
	defer cancel()
	ctx, untrack := s.tg.track(ctx, threadID)
	defer untrack()

	payload := map[string]any{"task": task, "threadId": threadID, "title": title, "permission": perm}
	if dir != "" {
		payload["dir"] = dir
	}
	if model != "" {
		payload["model"] = model
	}
	rawArgs, _ := json.Marshal(payload)
	out, err := dev.call(ctx, "pi_code", rawArgs, callOpts{
		Policy:  &wsPolicy{Mode: perm, ConfirmAt: "device"},
		Timeout: threadRunTimeout,
	})

	// 桌面端正常跑完后会调用 POST /chats/{threadID}/engine-messages 写回完整消息与步骤；
	// 若断线或提前报错未写回，这里兜底落库，确保 thread_result 总能读到结果或错误原因。
	var msgCount int
	_ = s.DB.QueryRow(fin, `SELECT COUNT(*) FROM messages WHERE chat_id=$1`, threadID).Scan(&msgCount)
	status, errMsg, finalText := "done", "", strings.TrimSpace(out)
	if errors.Is(err, context.Canceled) {
		status = "stopped"
		for i := 0; i < 20 && msgCount == 0; i++ { // 桌面端收到取消后会写回已完成的部分，稍等一下，避免重复落库
			time.Sleep(250 * time.Millisecond)
			_ = s.DB.QueryRow(fin, `SELECT COUNT(*) FROM messages WHERE chat_id=$1`, threadID).Scan(&msgCount)
		}
	} else if err != nil {
		status = "error"
		errMsg = safeErrText(err)
	}
	if msgCount == 0 {
		ub, _ := json.Marshal(map[string]any{"text": task})
		var userMsgID, asstID string
		if s.DB.QueryRow(fin, `INSERT INTO messages (chat_id,parent_id,role,content) VALUES ($1,NULL,'user',$2) RETURNING id`, threadID, ub).Scan(&userMsgID) == nil {
			ab, _ := json.Marshal(map[string]any{"text": finalText, "error": trunc(errMsg, 500), "engine": "pi"})
			if s.DB.QueryRow(fin, `INSERT INTO messages (chat_id,parent_id,role,content,model_slug,status) VALUES ($1,$2,'assistant',$3,NULLIF($4,''),$5) RETURNING id`,
				threadID, userMsgID, ab, trunc(model, 100), status).Scan(&asstID) == nil {
				_, _ = s.DB.Exec(fin, `UPDATE chats SET current_leaf_id=$2, updated_at=now() WHERE id=$1`, threadID, asstID)
			}
		}
	}
	s.finishThread(fin, threadID, status, errMsg, finalText, false)
}

// ---------- 工具 ----------

// permRank 权限档位从低到高。
var permRank = map[string]int{"plan": 1, "ask": 2, "auto": 3, "turbo": 4}

// threadPermission 子线程的权限档位：模型只能要求比用户当前档位更低的，不能给自己提权。
func threadPermission(requested, userMode string) string {
	if permRank[userMode] == 0 {
		userMode = "ask"
	}
	requested = strings.ToLower(strings.TrimSpace(requested))
	if r := permRank[requested]; r > 0 && r < permRank[userMode] {
		return requested
	}
	return userMode
}

const mainChatGuide = `你是这个项目的总助手。遇到可以独立完成、耗时较长或可并行的事项，用 spawn_thread 派出子线程（副助手）去做，工具会立即返回，不要等待；涉及多文件编程、重构、排错、写测试或改代码时，在 spawn_thread 中传 engine="pi" 派出独立的 Pi 编码子线程（自动选用本机 macOS/Windows 桌面端或云端沙箱，最多并行 4 个）；之后用 list_threads 查看进度、用 thread_result 读取某个子线程的结果，再向用户汇总。有价值的成果用 save_to_library 存入项目文件库。`

const threadChatGuide = `你是项目里的一个子线程（副助手），专注完成交给你的任务，完成后给出清晰的结果。如果必须由用户做决定才能继续，调用 request_decision 提出问题（可附选项），然后本轮会结束并等待用户回复。有价值的成果用 save_to_library 存入项目文件库。`

// registerProjectTools 按对话类型注册项目工具，并返回要追加的系统提示。Code 会话不提供。
func (s *Server) registerProjectTools(registry map[string]serverTool, env *toolEnv, isCode bool) []string {
	if env.projectID == nil || isCode {
		return nil
	}
	registry["save_to_library"] = saveToLibraryTool
	switch env.kind {
	case "main":
		registry["spawn_thread"], registry["list_threads"], registry["thread_result"] = spawnThreadTool, listThreadsTool, threadResultTool
		return []string{mainChatGuide}
	case "thread":
		// 子线程不再派生子线程（和 Claude 一样保持一层），只能查看兄弟线程
		registry["list_threads"], registry["thread_result"] = listThreadsTool, threadResultTool
		registry["request_decision"] = requestDecisionTool
		return []string{threadChatGuide}
	}
	return nil
}

func toolJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// 用 init 赋值：避免 generate → registerProjectTools → spawnThreadTool → runThread → generate 的初始化循环。
var spawnThreadTool serverTool

func init() {
	spawnThreadTool = serverTool{
		def: gateway.ToolDef{
			Name:        "spawn_thread",
			Description: "派出一个子线程（副助手）在后台处理一项独立任务，立即返回，不等待结果。同一项目最多并行 4 个。task 要写成自包含的完整说明。需要独立编码/改代码/跑测试时传 engine=\"pi\"（自动优先使用本机 macOS/Windows 桌面端 Pi 或云端沙箱 Pi）。之后可用 list_threads / thread_result 查看。",
			Parameters: objSchema(map[string]any{
				"title":       map[string]any{"type": "string", "description": "子线程标题（简短）"},
				"task":        map[string]any{"type": "string", "description": "交给子线程的完整任务说明"},
				"engine":      map[string]any{"type": "string", "enum": []string{"default", "pi"}, "description": "执行引擎：default（通用副助手，缺省）或 pi（独立 Pi 编码子线程）"},
				"environment": map[string]any{"type": "string", "enum": []string{"auto", "local", "cloud"}, "description": "仅 engine=pi 时生效：auto（自动优先本机桌面端，否则云端）、local（本机 macOS/Windows）、cloud（云端沙箱）"},
				"dir":         map[string]any{"type": "string", "description": "仅 engine=pi 且 environment=local 时使用：目标本机仓库或工作目录（支持 ~/...）。若任务提到具体目录，请务必显式传入"},
				"permission":  map[string]any{"type": "string", "enum": []string{"ask", "auto", "turbo", "plan"}, "description": "仅 engine=pi 时可选：权限档位（默认沿用用户当前的模式，只能调低，不能调高）"},
			}, "title", "task"),
		},
		run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
			var a struct {
				Title       string `json:"title"`
				Task        string `json:"task"`
				Engine      string `json:"engine"`
				Environment string `json:"environment"`
				Dir         string `json:"dir"`
				Permission  string `json:"permission"`
			}
			if json.Unmarshal(args, &a) != nil || strings.TrimSpace(a.Task) == "" {
				return "", errors.New("缺少 task")
			}
			title := truncate(a.Title, 60)
			if title == "" {
				title = truncate(a.Task, 40)
			}
			task := trunc(a.Task, 8000)
			if env.projectID == nil {
				return "", errors.New("当前对话不属于任何项目")
			}
			pid := *env.projectID
			mainID, err := env.s.ensureMainChat(ctx, pid, env.orgID, env.userID)
			if err != nil {
				return "", errors.New("项目不可用")
			}

			// 派出 Pi 编码子线程（支持本机 macOS/Windows 与云端沙箱并行最多 4 个）
			if strings.EqualFold(strings.TrimSpace(a.Engine), "pi") {
				reqEnv := strings.ToLower(strings.TrimSpace(a.Environment))
				if reqEnv == "" {
					reqEnv = "auto"
				}
				projCode := env.s.projectCodeInput(ctx, pid, env.userID)
				hasLocalPi := env.localDev != nil && env.localDev.hasTool("pi_code")
				hasCloud := env.s.sandboxAvailable(ctx, env.userID, env.orgID)
				targetEnv := reqEnv
				if targetEnv == "auto" {
					switch {
					case projCode != nil && projCode.Environment == "local" && hasLocalPi:
						targetEnv = "local"
					case projCode != nil && projCode.Environment == "cloud" && hasCloud:
						targetEnv = "cloud"
					case hasLocalPi:
						targetEnv = "local"
					case hasCloud:
						targetEnv = "cloud"
					default:
						return "", errors.New("当前既没有已连接且启用本机 Pi 的桌面端，也没有可用的云端沙箱，无法启动 Pi 编码子线程")
					}
				}
				if targetEnv == "local" && !hasLocalPi {
					return "", errors.New("当前未连接支持本机 Pi 编码的桌面端（请在本机打开 Lunaris 桌面端并开启本地 Agent）")
				}
				if targetEnv == "cloud" && !hasCloud {
					return "", errors.New("云端沙箱当前不可用，无法启动云端 Pi 编码子线程")
				}
				userMode := env.approval
				if projCode != nil && permRank[projCode.Permission] > 0 {
					userMode = projCode.Permission
				}
				perm := threadPermission(a.Permission, userMode)
				if (perm == "auto" || perm == "turbo") && !env.s.autoApprovalAllowed(ctx) {
					perm = "ask"
				}
				if !env.s.tg.acquire(pid, maxParallelThreads) {
					return "", fmt.Errorf("子线程并行数已达上限（%d 个），请等部分子线程完成后再派", maxParallelThreads)
				}
				if targetEnv == "local" {
					csJSON, _ := json.Marshal(codeSession{Environment: "local", Engine: "pi", Permission: perm})
					var tid string
					if err := env.s.DB.QueryRow(ctx,
						`INSERT INTO chats (org_id,user_id,title,project_id,kind,parent_chat_id,thread_status,mode,code,client)
						 VALUES ($1,$2,$3,$4,'thread',$5,'running','code',$6,(SELECT client FROM chats WHERE id=$5::uuid)) RETURNING id`,
						env.orgID, env.userID, title, pid, mainID, csJSON).Scan(&tid); err != nil {
						env.s.tg.release(pid)
						return "", errors.New("创建本机 Pi 编码子线程失败")
					}
					go env.s.runLocalPiThread(context.WithoutCancel(ctx), env.localDev, pid, tid, title, task, strings.TrimSpace(a.Dir), perm, env.model)
					return toolJSON(map[string]string{"threadId": tid, "title": title, "engine": "pi", "environment": "local"}), nil
				}
				// 云端 Pi（若云端尚未启用独立 Pi 镜像，则自动回退到云端内置 Code 沙箱循环，确保可用）
				cloudEngine := ""
				if env.s.piCloudEnabled(ctx) {
					cloudEngine = "pi"
				}
				var tid string
				if err := env.s.DB.QueryRow(ctx,
					`INSERT INTO chats (org_id,user_id,title,project_id,kind,parent_chat_id,thread_status,mode,client)
					 VALUES ($1,$2,$3,$4,'thread',$5,'running','code',(SELECT client FROM chats WHERE id=$5::uuid)) RETURNING id`,
					env.orgID, env.userID, title, pid, mainID).Scan(&tid); err != nil {
					env.s.tg.release(pid)
					return "", errors.New("创建云端编码子线程失败")
				}
				cloudDir := "/workspace/sessions/" + tid
				csJSON, _ := json.Marshal(codeSession{Environment: "cloud", Engine: cloudEngine, Permission: perm, Dir: cloudDir})
				_, _ = env.s.DB.Exec(ctx, `UPDATE chats SET code=$2 WHERE id=$1`, tid, csJSON)
				c, _ := ctx.Value(ctxKey{}).(*auth.Claims)
				if c == nil {
					c = &auth.Claims{UserID: env.userID, OrgID: env.orgID}
				}
				go env.s.runCloudPiThread(context.WithoutCancel(ctx), c, pid, tid, cloudDir, task, env.model)
				engLabel := cloudEngine
				if engLabel == "" {
					engLabel = "builtin"
				}
				return toolJSON(map[string]string{"threadId": tid, "title": title, "engine": engLabel, "environment": "cloud"}), nil
			}

			if !env.s.tg.acquire(pid, maxParallelThreads) {
				return "", fmt.Errorf("子线程并行数已达上限（%d 个），请等部分子线程完成后再派", maxParallelThreads)
			}
			var tid string
			if err := env.s.DB.QueryRow(ctx,
				`INSERT INTO chats (org_id,user_id,title,project_id,kind,parent_chat_id,thread_status,client)
				 VALUES ($1,$2,$3,$4,'thread',$5,'running',(SELECT client FROM chats WHERE id=$5::uuid)) RETURNING id`,
				env.orgID, env.userID, title, pid, mainID).Scan(&tid); err != nil {
				env.s.tg.release(pid)
				return "", errors.New("创建子线程失败")
			}
			c, _ := ctx.Value(ctxKey{}).(*auth.Claims)
			if c == nil {
				c = &auth.Claims{UserID: env.userID, OrgID: env.orgID}
			}
			go env.s.runThread(context.WithoutCancel(ctx), c, pid, tid, task)
			return toolJSON(map[string]string{"threadId": tid, "title": title}), nil
		},
	}
}

var listThreadsTool = serverTool{
	def: gateway.ToolDef{
		Name:        "list_threads",
		Description: "列出本项目的子线程及其状态（running 运行中 / idle 已完成待命 / waiting 等待用户决策 / resolved 已解决）和摘要。",
		Parameters:  objSchema(map[string]any{}),
	},
	run: func(ctx context.Context, env *toolEnv, _ json.RawMessage) (string, error) {
		if env.projectID == nil {
			return "[]", nil
		}
		rows, err := env.s.DB.Query(ctx,
			`SELECT id, title, thread_status, thread_note FROM chats WHERE project_id=$1 AND user_id=$2 AND kind='thread' ORDER BY updated_at DESC LIMIT 100`,
			*env.projectID, env.userID)
		if err != nil {
			return "", errors.New("读取失败")
		}
		defer rows.Close()
		out := []map[string]string{}
		for rows.Next() {
			var id, title string
			var st, note *string
			if rows.Scan(&id, &title, &st, &note) != nil {
				continue
			}
			status := env.s.tg.effectiveStatus(id, deref(st))
			sum := deref(note)
			if d, ok := decisionOf(deref(st), sum).(map[string]any); ok {
				sum, _ = d["question"].(string)
			} else if deref(st) == "waiting" {
				sum = ""
			}
			out = append(out, map[string]string{"id": id, "title": title, "status": status, "summary": sum})
		}
		return toolJSON(out), nil
	},
}

var threadResultTool = serverTool{
	def: gateway.ToolDef{
		Name:        "thread_result",
		Description: "读取一个子线程的状态与它最后一条助手回复的全文（最多 8000 字）。",
		Parameters:  objSchema(map[string]any{"threadId": map[string]any{"type": "string"}}, "threadId"),
	},
	run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
		var a struct{ ThreadID string }
		if json.Unmarshal(args, &a) != nil || a.ThreadID == "" || env.projectID == nil {
			return "", errors.New("缺少 threadId")
		}
		var title string
		var st *string
		if env.s.DB.QueryRow(ctx,
			`SELECT title, thread_status FROM chats WHERE id::text=$1 AND project_id=$2 AND user_id=$3 AND kind='thread'`,
			a.ThreadID, *env.projectID, env.userID).Scan(&title, &st) != nil {
			return "", errors.New("子线程不存在")
		}
		var text string
		_ = env.s.DB.QueryRow(ctx,
			`SELECT COALESCE(content->>'text','') FROM messages WHERE chat_id::text=$1 AND role='assistant' ORDER BY created_at DESC LIMIT 1`, a.ThreadID).Scan(&text)
		if r := []rune(text); len(r) > threadResultChars {
			text = string(r[:threadResultChars]) + "…（已截断）"
		}
		return toolJSON(map[string]string{"threadId": a.ThreadID, "title": title, "status": env.s.tg.effectiveStatus(a.ThreadID, deref(st)), "result": text}), nil
	},
}

var requestDecisionTool = serverTool{
	def: gateway.ToolDef{
		Name:        "request_decision",
		Description: "需要用户做决定才能继续时调用：向用户提出一个问题（可附若干选项）。调用后本轮会结束，等用户在该子线程里回复后再继续。",
		Parameters: objSchema(map[string]any{
			"question": map[string]any{"type": "string"},
			"options":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "可选的备选项"},
		}, "question"),
	},
	run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
		var a struct {
			Question string
			Options  []string
		}
		if json.Unmarshal(args, &a) != nil || strings.TrimSpace(a.Question) == "" {
			return "", errors.New("缺少 question")
		}
		opts := []string{}
		for _, o := range a.Options {
			if o = trunc(o, 100); o != "" && len(opts) < 8 {
				opts = append(opts, o)
			}
		}
		q := trunc(a.Question, 500)
		note, _ := json.Marshal(map[string]any{"question": q, "options": opts})
		if _, err := env.s.DB.Exec(ctx, `UPDATE chats SET thread_status='waiting', thread_note=$2 WHERE id=$1`, env.chatID, string(note)); err != nil {
			return "", errors.New("保存失败")
		}
		env.waiting, env.endTurn = true, true
		env.endText = q
		if len(opts) > 0 {
			env.endText += "\n\n" + strings.Join(opts, "\n")
		}
		return "已向用户提出决策，请等待用户回复。", nil
	},
}

func mimeForName(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown":
		return "text/markdown"
	case ".html", ".htm":
		return "text/html"
	case ".json":
		return "application/json"
	case ".csv":
		return "text/csv"
	case ".xml":
		return "application/xml"
	case ".svg":
		return "image/svg+xml"
	}
	return "text/plain"
}

var saveToLibraryTool = serverTool{
	def: gateway.ToolDef{
		Name:        "save_to_library",
		Description: "把文本内容保存为项目文件库里的文件（同名覆盖更新，最大 1MB）。path 是相对路径，如 notes/summary.md。",
		Parameters: objSchema(map[string]any{
			"path":    map[string]any{"type": "string", "description": "相对路径，不能以 / 开头，不能含 .."},
			"content": map[string]any{"type": "string"},
		}, "path", "content"),
	},
	run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
		var a struct{ Path, Content string }
		if json.Unmarshal(args, &a) != nil {
			return "", errors.New("参数无效")
		}
		rel := cleanRelPath(a.Path)
		if rel == "" {
			return "", errors.New("路径无效：只能是不含 .. 的相对路径")
		}
		if len(a.Content) > libraryFileMax {
			return "", errors.New("内容超过 1MB")
		}
		if env.projectID == nil {
			return "", errors.New("当前对话不属于任何项目")
		}
		data, mime := []byte(a.Content), mimeForName(rel)
		text := extractText(filepath.Base(rel), mime, data)
		var id string
		err := env.s.DB.QueryRow(ctx,
			`UPDATE files SET data=$4, size=$5, mime=$6, text_content=$7, updated_at=now()
			 WHERE id=(SELECT id FROM files WHERE project_id=$1 AND owner_id=$2 AND name=$3 ORDER BY created_at LIMIT 1) RETURNING id`,
			*env.projectID, env.userID, rel, data, len(data), mime, text).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			err = env.s.DB.QueryRow(ctx,
				`INSERT INTO files (org_id,owner_id,project_id,name,mime,size,data,text_content) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`,
				env.orgID, env.userID, *env.projectID, rel, mime, len(data), data, text).Scan(&id)
		}
		if err != nil {
			return "", errors.New("保存失败")
		}
		return "已保存到项目文件库：" + rel, nil
	},
}

// ---------- 接口：子线程 ----------

func (s *Server) ownProject(ctx context.Context, projectID, uid string) bool {
	var ok bool
	_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM projects p WHERE id::text=$1 AND owner_id=$2 AND (visibility='private' OR
		EXISTS(SELECT 1 FROM org_members m WHERE m.org_id=p.org_id AND m.user_id=$2 AND m.status='active')))`, projectID, uid).Scan(&ok)
	return ok
}

func (s *Server) listProjectThreads(w http.ResponseWriter, r *http.Request) {
	pid, uid := chi.URLParam(r, "id"), claimsOf(r).UserID
	if !s.ownProject(r.Context(), pid, uid) {
		writeErr(w, http.StatusNotFound, "project.not_found", "项目不存在")
		return
	}
	rows, err := s.DB.Query(r.Context(),
		`SELECT id, title, thread_status, updated_at, parent_chat_id, thread_note, mode, code FROM chats
		 WHERE project_id::text=$1 AND user_id=$2 AND kind='thread' ORDER BY updated_at DESC LIMIT 200`, pid, uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, title, mode string
		var st, note, parent *string
		var codeRaw []byte
		var upd time.Time
		if rows.Scan(&id, &title, &st, &upd, &parent, &note, &mode, &codeRaw) != nil {
			continue
		}
		dec := decisionOf(deref(st), deref(note))
		summary := deref(note)
		if d, ok := dec.(map[string]any); ok {
			summary, _ = d["question"].(string)
		} else if deref(st) == "waiting" {
			summary = ""
		}
		item := map[string]any{"id": id, "title": title, "status": s.tg.effectiveStatus(id, deref(st)), "updatedAt": upd,
			"parentChatId": parent, "summary": summary, "decision": dec, "mode": mode}
		if cs := loadCode(codeRaw); cs != nil {
			if cs.Engine != "" {
				item["engine"] = cs.Engine
			}
			if cs.Environment != "" {
				item["environment"] = cs.Environment
			}
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// stopThread：POST /chats/{id}/stop，中止正在后台运行的子线程。已完成的部分保留。
func (s *Server) stopThread(w http.ResponseWriter, r *http.Request) {
	id, uid := chi.URLParam(r, "id"), claimsOf(r).UserID
	var kind string
	if s.DB.QueryRow(r.Context(), `SELECT id::text, kind FROM chats WHERE id::text=lower($1) AND user_id=$2`, id, uid).Scan(&id, &kind) != nil {
		writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
		return
	}
	if kind != "thread" {
		writeErr(w, http.StatusBadRequest, "chat.not_thread", "只有子线程可以这样停止")
		return
	}
	if !s.tg.stop(id) {
		writeErr(w, http.StatusConflict, "thread.not_running", "这个子线程没有在运行")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) resolveThread(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Resolved *bool `json:"resolved"`
	}
	if !decode(w, r, &in) || in.Resolved == nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "需要 resolved 布尔值")
		return
	}
	id, uid := chi.URLParam(r, "id"), claimsOf(r).UserID
	var kind string
	if s.DB.QueryRow(r.Context(), `SELECT kind FROM chats WHERE id::text=$1 AND user_id=$2`, id, uid).Scan(&kind) != nil {
		writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
		return
	}
	if kind != "thread" {
		writeErr(w, http.StatusBadRequest, "chat.not_thread", "只有子线程可以标记为已解决")
		return
	}
	st := "idle"
	if *in.Resolved {
		st = "resolved"
	}
	_, _ = s.DB.Exec(r.Context(), `UPDATE chats SET thread_status=$3, updated_at=now() WHERE id::text=$1 AND user_id=$2`, id, uid, st)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": s.tg.effectiveStatus(id, st)})
}

// ---------- 接口：Library ----------

func artifactFile(a parsedArtifact) (name, mime string) {
	ext, mime := ".txt", "text/plain"
	switch a.Type {
	case "html":
		ext, mime = ".html", "text/html"
	case "svg":
		ext, mime = ".svg", "image/svg+xml"
	case "markdown", "md":
		ext, mime = ".md", "text/markdown"
	}
	t := strings.TrimSpace(strings.NewReplacer("/", "-", "\\", "-").Replace(a.Title))
	if t == "" {
		t = a.ID
	}
	return "Artifacts/" + truncateRunes(t, 100) + ext, mime
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func (s *Server) projectLibrary(w http.ResponseWriter, r *http.Request) {
	pid, uid := chi.URLParam(r, "id"), claimsOf(r).UserID
	if !s.ownProject(r.Context(), pid, uid) {
		writeErr(w, http.StatusNotFound, "project.not_found", "项目不存在")
		return
	}
	type item struct {
		m  map[string]any
		at time.Time
	}
	var items []item
	frows, err := s.DB.Query(r.Context(),
		`SELECT id, name, mime, size, updated_at, text_content IS NOT NULL FROM files WHERE project_id::text=$1 AND owner_id=$2`, pid, uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	for frows.Next() {
		var id, name, mime string
		var size int
		var at time.Time
		var readable bool
		if frows.Scan(&id, &name, &mime, &size, &at, &readable) == nil {
			items = append(items, item{map[string]any{"id": id, "kind": "file", "name": name, "mime": mime, "size": size, "updatedAt": at, "readable": readable}, at})
		}
	}
	frows.Close()

	mrows, err := s.DB.Query(r.Context(),
		`SELECT m.chat_id, m.content->>'text', m.created_at
		 FROM messages m JOIN chats ch ON ch.id=m.chat_id
		 WHERE ch.project_id::text=$1 AND ch.user_id=$2 AND NOT ch.is_temporary AND m.role='assistant' AND m.status IN ('done','stopped')
		   AND m.content->>'text' LIKE '%<artifact %' ORDER BY m.created_at DESC LIMIT 300`, pid, uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	seen, names := map[string]bool{}, map[string]bool{}
	for mrows.Next() {
		var chatID, text string
		var at time.Time
		if mrows.Scan(&chatID, &text, &at) != nil {
			continue
		}
		for _, a := range parseArtifacts(text) {
			key := chatID + "/" + a.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			name, mime := artifactFile(a)
			if names[name] { // 不同对话里标题相同：用标识区分
				name = strings.TrimSuffix(name, filepath.Ext(name)) + " (" + a.ID + ")" + filepath.Ext(name)
			}
			names[name] = true
			items = append(items, item{map[string]any{"id": "artifact:" + chatID + "/" + a.ID, "kind": "artifact", "name": name, "mime": mime, "size": len(a.Content),
				"updatedAt": at, "chatId": chatID, "identifier": a.ID}, at})
		}
	}
	mrows.Close()
	sort.SliceStable(items, func(i, j int) bool { return items[i].at.After(items[j].at) })
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		out = append(out, it.m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) projectLibraryArtifact(w http.ResponseWriter, r *http.Request) {
	pid, uid := chi.URLParam(r, "id"), claimsOf(r).UserID
	chatID, ident := r.URL.Query().Get("chatId"), r.URL.Query().Get("identifier")
	if !s.ownProject(r.Context(), pid, uid) {
		writeErr(w, http.StatusNotFound, "project.not_found", "项目不存在")
		return
	}
	if chatID == "" || ident == "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "需要 chatId 与 identifier")
		return
	}
	rows, err := s.DB.Query(r.Context(),
		`SELECT m.content->>'text' FROM messages m JOIN chats ch ON ch.id=m.chat_id
		 WHERE ch.id::text=$1 AND ch.project_id::text=$2 AND ch.user_id=$3 AND m.role='assistant' AND m.status IN ('done','stopped')
		   AND m.content->>'text' LIKE '%<artifact %' ORDER BY m.created_at DESC LIMIT 300`, chatID, pid, uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var text string
		if rows.Scan(&text) != nil {
			continue
		}
		for _, a := range parseArtifacts(text) {
			if a.ID == ident {
				writeJSON(w, http.StatusOK, map[string]any{"title": a.Title, "type": a.Type, "content": a.Content})
				return
			}
		}
	}
	writeErr(w, http.StatusNotFound, "artifact.not_found", "产物不存在")
}
