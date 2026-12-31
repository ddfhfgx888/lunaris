package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/sandbox"
)

const (
	sandboxIdle   = 15 * time.Minute
	sandboxExpire = 24 * time.Hour
)

type sandboxSettings struct {
	Image   string `json:"image"`
	MemMB   int    `json:"memMB"`
	Network bool   `json:"network"`
}

func (s *Server) sandboxCfg(ctx context.Context) sandboxSettings {
	cfg := sandboxSettings{MemMB: 512, Network: true} // 设置里没写 network 时默认允许出网（管理端可关）
	var raw json.RawMessage
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='sandbox'`).Scan(&raw) == nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	if cfg.MemMB < 128 || cfg.MemMB > 4096 {
		cfg.MemMB = 512
	}
	return cfg
}

func (s *Server) nodeClient(ctx context.Context, nodeID string) (*sandbox.Client, error) {
	var endpoint string
	var tok []byte
	var enabled bool
	var status string
	if err := s.DB.QueryRow(ctx, `SELECT endpoint, token_enc, enabled, status FROM sandbox_nodes WHERE id=$1`, nodeID).Scan(&endpoint, &tok, &enabled, &status); err != nil {
		return nil, errors.New("沙箱节点不存在")
	}
	if !enabled {
		return nil, errors.New("沙箱节点已停用")
	}
	plain, err := s.Vault.Open(tok)
	if err != nil {
		return nil, err
	}
	cl := sandbox.NewClient(endpoint, plain)
	if status == "down" {
		// 断线自动重连：尝试即时探测恢复，避免短暂抖动导致沙箱不可用
		if !s.reconnectSandboxNode(ctx, nodeID) {
			return nil, errors.New("沙箱节点当前离线（自动重连失败）")
		}
	}
	return cl, nil
}

// reconnectSandboxNode 对已启用的离线沙箱节点执行指数退避探测重连。
func (s *Server) reconnectSandboxNode(ctx context.Context, id string) bool {
	var endpoint string
	var tok []byte
	var enabled bool
	if s.DB.QueryRow(ctx, `SELECT endpoint, token_enc, enabled FROM sandbox_nodes WHERE id=$1`, id).Scan(&endpoint, &tok, &enabled) != nil || !enabled {
		return false
	}
	plain, err := s.Vault.Open(tok)
	if err != nil {
		return false
	}
	cl := sandbox.NewClient(endpoint, plain)
	var lastErr error
	for attempt, wait := range []time.Duration{0, 350 * time.Millisecond, 900 * time.Millisecond} {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(wait):
			}
		}
		pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		_, herr := cl.Health(pctx)
		cancel()
		if herr == nil {
			_, _ = s.DB.Exec(ctx, `UPDATE sandbox_nodes SET status='ok', last_error='', last_checked_at=now() WHERE id=$1`, id)
			return true
		}
		lastErr = herr
	}
	msg := ""
	if lastErr != nil {
		msg = trunc(lastErr.Error(), 200)
	}
	_, _ = s.DB.Exec(ctx, `UPDATE sandbox_nodes SET status='down', last_error=$2, last_checked_at=now() WHERE id=$1`, id, msg)
	return false
}

// reconnectDownSandboxNodes 后台周期自愈：对所有已启用但处于离线状态的沙箱节点自动重连。
func (s *Server) reconnectDownSandboxNodes(ctx context.Context) int {
	rows, err := s.DB.Query(ctx, `SELECT id::text FROM sandbox_nodes WHERE enabled AND status<>'ok'`)
	if err != nil {
		return 0
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	recovered := 0
	for _, id := range ids {
		if s.reconnectSandboxNode(ctx, id) {
			recovered++
		}
	}
	return recovered
}

func (s *Server) reconnectAllSandboxNodesHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rows, err := s.DB.Query(ctx, `SELECT id::text FROM sandbox_nodes WHERE enabled`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取沙箱节点失败")
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	okCount := 0
	for _, id := range ids {
		if s.reconnectSandboxNode(ctx, id) {
			okCount++
		}
	}
	s.audit(r, "sandbox_node.reconnect_all", "sandbox_node", "all", map[string]any{"total": len(ids), "healthy": okCount})
	writeJSON(w, http.StatusOK, map[string]any{"total": len(ids), "healthy": okCount})
}

func (s *Server) sandboxNodesOK(ctx context.Context) bool {
	var n int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM sandbox_nodes WHERE enabled AND status='ok'`).Scan(&n)
	return n > 0
}

// sandboxAvailable：至少有一个健康的节点，且套餐没有明确关闭沙箱。
func (s *Server) sandboxAvailable(ctx context.Context, uid, orgID string) bool {
	var n int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM sandbox_nodes WHERE enabled AND status='ok'`).Scan(&n)
	if n == 0 {
		return false
	}
	return s.planGate(ctx, uid, orgID).feature("sandbox")
}

// ensureSandbox 返回用户的沙箱（必要时创建、自动重连离线节点或在集群中无缝故障转移到健康节点）。
func (s *Server) ensureSandbox(ctx context.Context, uid, orgID string) (string, *sandbox.Client, error) {
	cfg := s.sandboxCfg(ctx)
	pickHealthy := func(excludeID string) (string, error) {
		var nid string
		q := `SELECT n.id::text FROM sandbox_nodes n WHERE n.enabled AND n.status='ok'
		        AND ($1='' OR n.id::text<>$1)
		        AND (SELECT count(*) FROM sandboxes x WHERE x.node_id=n.id AND x.status<>'removed') < n.max_sandboxes
		      ORDER BY (SELECT count(*) FROM sandboxes x WHERE x.node_id=n.id AND x.status<>'removed'), n.created_at LIMIT 1`
		if err := s.DB.QueryRow(ctx, q, excludeID).Scan(&nid); err == nil {
			return nid, nil
		}
		// 若无在线节点，尝试立即重连集群中所有已启用的离线沙箱节点
		if s.reconnectDownSandboxNodes(ctx) > 0 {
			if err := s.DB.QueryRow(ctx, q, excludeID).Scan(&nid); err == nil {
				return nid, nil
			}
		}
		return "", errors.New("沙箱节点已满或不可用，请稍后再试")
	}

	var id, nodeID string
	err := s.DB.QueryRow(ctx, `SELECT id, node_id FROM sandboxes WHERE user_id=$1 AND status<>'removed'`, uid).Scan(&id, &nodeID)
	if err != nil {
		nodeID, err = pickHealthy("")
		if err != nil {
			return "", nil, err
		}
		err = s.DB.QueryRow(ctx,
			`INSERT INTO sandboxes (org_id,user_id,node_id,mem_mb) VALUES ($1,$2,$3,$4)
			 ON CONFLICT (user_id) WHERE status<>'removed' DO UPDATE SET last_used_at=now() RETURNING id, node_id`, orgID, uid, nodeID, cfg.MemMB).Scan(&id, &nodeID)
		if err != nil {
			return "", nil, err
		}
	}
	cl, err := s.nodeClient(ctx, nodeID)
	if err != nil {
		// 原节点重连失败：自动在集群中切换到其它健康沙箱节点
		if altNode, aerr := pickHealthy(nodeID); aerr == nil && altNode != "" {
			_, _ = s.DB.Exec(ctx, `UPDATE sandboxes SET node_id=$2::uuid, status='running', last_used_at=now() WHERE id=$1`, id, altNode)
			nodeID = altNode
			cl, err = s.nodeClient(ctx, nodeID)
		}
		if err != nil {
			return "", nil, err
		}
	}
	spec := sandbox.Spec{ID: id, Workspace: uid, Image: cfg.Image, MemMB: cfg.MemMB, CPUs: 1, Network: cfg.Network}
	if err := cl.Ensure(ctx, spec); err != nil {
		// 短暂断连重试一次（先探测重连）
		if s.reconnectSandboxNode(ctx, nodeID) {
			err = cl.Ensure(ctx, spec)
		}
		if err != nil {
			_, _ = s.DB.Exec(ctx, `UPDATE sandbox_nodes SET status='down', last_error=$2, last_checked_at=now() WHERE id=$1`, nodeID, trunc(err.Error(), 200))
			return "", nil, err
		}
	}
	_, _ = s.DB.Exec(ctx, `UPDATE sandboxes SET status='running', last_used_at=now() WHERE id=$1`, id)
	return id, cl, nil
}

// 长时间运行期间的续期间隔，必须明显小于 sandboxIdle
var sandboxKeepEvery = 4 * time.Minute

// keepSandboxAwake 在 ctx 结束前定期续期：last_used_at 只在进入沙箱时更新，单轮编码可以超过闲置上限，否则会在运行中被休眠。
func (s *Server) keepSandboxAwake(ctx context.Context, id string) {
	t := time.NewTicker(sandboxKeepEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_, _ = s.DB.Exec(ctx, `UPDATE sandboxes SET last_used_at=now() WHERE id=$1 AND status<>'removed'`, id)
		}
	}
}

func fmtExec(r sandbox.ExecResult) string {
	var sb strings.Builder
	if r.TimedOut {
		sb.WriteString("（命令超时被终止）\n")
	}
	fmt.Fprintf(&sb, "退出码：%d\n", r.ExitCode)
	if r.Stdout == "" && r.Stderr == "" {
		if r.ExitCode == 0 {
			sb.WriteString("（命令执行完成，标准输出与标准错误均为空——这是正常结果，不是工具故障）\n")
		} else {
			sb.WriteString("（标准输出与标准错误均为空）\n")
		}
	}
	if r.Stdout != "" {
		sb.WriteString("标准输出：\n" + r.Stdout + "\n")
	}
	if r.Stderr != "" {
		sb.WriteString("标准错误：\n" + r.Stderr + "\n")
	}
	if r.ExitCode != 0 || r.TimedOut {
		sb.WriteString("【命令失败】退出码不是 0，说明这一步没有成功。")
		if r.ExitCode == 127 {
			sb.WriteString("退出码 127 通常表示命令不存在。")
		}
		sb.WriteString("请先根据上面的标准错误找出原因并修复后重试；在真正成功之前，不要告诉用户已经完成或已生成文件。需要把文件或目录交给用户时，直接调用 sandbox_export_file（目录会自动打包成 zip），不要自己打包。\n")
	}
	return sb.String()
}

// sandboxNoteUserCantSee 追加在沙箱工具描述末尾：提醒模型用户看不到沙箱。
const sandboxNoteUserCantSee = "用户看不到沙箱文件系统；需要把生成的文件交给用户时，必须再调用 sandbox_export_file，不要只告诉用户沙箱里的路径。"

func (s *Server) sandboxTools() map[string]serverTool {
	timeoutProp := map[string]any{"type": "integer", "description": "超时秒数，默认 60，最大 300"}
	clampT := func(t int) int {
		if t <= 0 {
			return 60
		}
		return min(t, 300)
	}
	run := func(ctx context.Context, env *toolEnv, cmd string, t int) (string, error) {
		id, cl, err := env.s.ensureSandbox(ctx, env.userID, env.orgID)
		if err != nil {
			return "", err
		}
		res, err := cl.Exec(ctx, id, env.inWorkDir(cmd), clampT(t))
		if err != nil {
			return "", err
		}
		return fmtExec(res), nil
	}
	return map[string]serverTool{
		"sandbox_exec": {
			def: gateway.ToolDef{Name: "sandbox_exec", Description: "在你的云端沙箱（Linux 容器）里运行 shell 命令。命令默认在当前工作目录执行（Code 会话里是会话目录，见系统提示），/workspace 下的内容会持久保存。沙箱通常可以访问公网（pip install / npm install / apt 下载 / curl 都可用，已预装常用文档与数据处理库），但无法访问内网；如果命令因网络失败，请把真实报错告诉用户，不要说“没有网络”。结果包含退出码、标准输出与标准错误；退出码非 0 表示失败，先修复再继续。" + sandboxNoteUserCantSee,
				Parameters: objSchema(map[string]any{"command": map[string]any{"type": "string"}, "timeout": timeoutProp}, "command")},
			run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
				var a struct {
					Command string
					Timeout int
				}
				if json.Unmarshal(args, &a) != nil || strings.TrimSpace(a.Command) == "" {
					return "", errors.New("缺少 command")
				}
				return run(ctx, env, a.Command, a.Timeout)
			},
		},
		"code_run": {
			def: gateway.ToolDef{Name: "code_run", Description: "在沙箱里运行一段代码并返回输出（退出码、标准输出与标准错误）。语言：python、node、bash。退出码非 0 表示失败，先修复再继续。" + sandboxNoteUserCantSee,
				Parameters: objSchema(map[string]any{"language": map[string]any{"type": "string", "enum": []string{"python", "node", "bash"}},
					"code": map[string]any{"type": "string"}, "timeout": timeoutProp}, "language", "code")},
			run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
				var a struct {
					Language, Code string
					Timeout        int
				}
				if json.Unmarshal(args, &a) != nil || a.Code == "" {
					return "", errors.New("缺少 code")
				}
				ext, interp := map[string]string{"python": "py", "node": "js", "bash": "sh"}[a.Language], map[string]string{"python": "python3", "node": "node", "bash": "bash"}[a.Language]
				if ext == "" {
					return "", fmt.Errorf("不支持的语言 %q", a.Language)
				}
				id, cl, err := env.s.ensureSandbox(ctx, env.userID, env.orgID)
				if err != nil {
					return "", err
				}
				file := "/workspace/.run/main." + ext
				if err := cl.WriteFile(ctx, id, file, []byte(a.Code)); err != nil {
					return "", err
				}
				res, err := cl.Exec(ctx, id, env.inWorkDir(interp+" "+file), clampT(a.Timeout))
				if err != nil {
					return "", err
				}
				return fmtExec(res), nil
			},
		},
		"sandbox_write_file": {
			def: gateway.ToolDef{Name: "sandbox_write_file", Description: "在沙箱里写入文本文件。相对路径以当前工作目录为基准（Code 会话里是会话目录，见系统提示里的“工作目录”），不要使用 ../ 指向上级目录；写绝对路径（如 /workspace/x.txt）则原样使用，注意它不在会话目录下。成功时返回写入的完整路径和字节数。" + sandboxNoteUserCantSee,
				Parameters: objSchema(map[string]any{"path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}}, "path", "content")},
			run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
				var a struct{ Path, Content string }
				if json.Unmarshal(args, &a) != nil || a.Path == "" {
					return "", errors.New("缺少 path")
				}
				id, cl, err := env.s.ensureSandbox(ctx, env.userID, env.orgID)
				if err != nil {
					return "", err
				}
				full := env.inWorkDirPath(a.Path)
				if err := cl.WriteFile(ctx, id, full, []byte(a.Content)); err != nil {
					return "", err
				}
				return fmt.Sprintf("已成功写入文件 %s（%d 字节）。文件已保存在沙箱中，可用 sandbox_read_file 或命令读取；用户看不到沙箱，如需交给用户请调用 sandbox_export_file。", full, len(a.Content)), nil
			},
		},
		"sandbox_export_file": s.sandboxExportTool(),
		"sandbox_read_file": {
			def: gateway.ToolDef{Name: "sandbox_read_file", Description: "读取沙箱里的文本文件。相对路径以当前工作目录为基准（Code 会话里是会话目录），绝对路径原样使用。",
				Parameters: objSchema(map[string]any{"path": map[string]any{"type": "string"}}, "path")},
			run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
				var a struct{ Path string }
				if json.Unmarshal(args, &a) != nil || a.Path == "" {
					return "", errors.New("缺少 path")
				}
				id, cl, err := env.s.ensureSandbox(ctx, env.userID, env.orgID)
				if err != nil {
					return "", err
				}
				b, err := cl.ReadFile(ctx, id, env.inWorkDirPath(a.Path))
				if err != nil {
					return "", err
				}
				return trunc(string(b), 50000), nil
			},
		},
	}
}

// pushSkillToSandbox 把技能文件放进沙箱的 /workspace/.skills/<name>/。
func (s *Server) pushSkillToSandbox(ctx context.Context, env *toolEnv, k enabledSkill) (string, error) {
	id, cl, err := s.ensureSandbox(ctx, env.userID, env.orgID)
	if err != nil {
		return "", err
	}
	dir := "/workspace/.skills/" + k.Name
	for _, f := range k.Files {
		b, err := s.skillFile(ctx, k.ID, f.Path)
		if err != nil {
			continue
		}
		if err := cl.WriteFile(ctx, id, path.Join(dir, f.Path), b); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// ---------- 用户：下载沙箱里的文件 ----------

func (s *Server) sandboxDownload(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	if g := s.planGate(r.Context(), c.UserID, c.OrgID); !g.feature("sandbox") && !g.feature("code") { // Code 云端会话的产物也经此下载
		writeFeatureOff(w, "sandbox")
		return
	}
	p := r.URL.Query().Get("path")
	var id, nodeID string
	if s.DB.QueryRow(r.Context(), `SELECT id, node_id FROM sandboxes WHERE user_id=$1 AND status<>'removed'`, c.UserID).Scan(&id, &nodeID) != nil {
		writeErr(w, http.StatusNotFound, "sandbox.not_found", "你还没有沙箱")
		return
	}
	cl, err := s.nodeClient(r.Context(), nodeID)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "sandbox.unavailable", safeErrText(err))
		return
	}
	b, err := cl.ReadFile(r.Context(), id, p)
	if err != nil {
		writeErr(w, http.StatusNotFound, "sandbox.file_not_found", safeErrText(err))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename*=UTF-8''`+url.PathEscape(path.Base(p)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(b)
}

// ---------- 平台：节点管理 ----------

func (s *Server) listNodes(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(),
		`SELECT n.id, n.name, n.endpoint, n.max_sandboxes, n.enabled, n.status, n.last_error, n.last_checked_at,
		        (SELECT count(*) FROM sandboxes x WHERE x.node_id=n.id AND x.status='running'),
		        (SELECT count(*) FROM sandboxes x WHERE x.node_id=n.id AND x.status='sleeping')
		 FROM sandbox_nodes n ORDER BY n.created_at`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, ep, status, lerr string
		var max, running, sleeping int
		var en bool
		var at *time.Time
		if rows.Scan(&id, &name, &ep, &max, &en, &status, &lerr, &at, &running, &sleeping) == nil {
			out = append(out, map[string]any{"id": id, "name": name, "endpoint": ep, "maxSandboxes": max, "enabled": en,
				"status": status, "lastError": lerr, "lastCheckedAt": at, "running": running, "sleeping": sleeping})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) createNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name         string `json:"name"`
		Endpoint     string `json:"endpoint"`
		MaxSandboxes int    `json:"maxSandboxes"`
	}
	if !decode(w, r, &in) {
		return
	}
	u, err := url.Parse(strings.TrimSpace(in.Endpoint))
	if strings.TrimSpace(in.Name) == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeErr(w, http.StatusBadRequest, "node.invalid", "名称必填，地址必须是 http(s) URL")
		return
	}
	if in.MaxSandboxes <= 0 {
		in.MaxSandboxes = 15
	}
	token := newToken() + newToken()
	var id string
	if err := s.DB.QueryRow(r.Context(),
		`INSERT INTO sandbox_nodes (name,endpoint,token_enc,max_sandboxes) VALUES ($1,$2,$3,$4) RETURNING id`,
		in.Name, strings.TrimRight(u.String(), "/"), s.Vault.Seal(token), in.MaxSandboxes).Scan(&id); err != nil {
		writeErr(w, http.StatusConflict, "node.conflict", "节点名称已存在")
		return
	}
	s.audit(r, "sandbox_node.create", "sandbox_node", id, map[string]any{"name": in.Name, "endpoint": u.Host})
	s.checkNode(r.Context(), id)
	// 令牌只显示一次：在节点上配置 LUNARIS_AGENT_TOKEN
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "token": token})
}

func (s *Server) patchNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled      *bool `json:"enabled"`
		MaxSandboxes *int  `json:"maxSandboxes"`
	}
	if !decode(w, r, &in) {
		return
	}
	id := chi.URLParam(r, "id")
	tag, _ := s.DB.Exec(r.Context(), `UPDATE sandbox_nodes SET enabled=COALESCE($2,enabled), max_sandboxes=COALESCE($3,max_sandboxes) WHERE id=$1`, id, in.Enabled, in.MaxSandboxes)
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "node.not_found", "节点不存在")
		return
	}
	s.audit(r, "sandbox_node.update", "sandbox_node", id, in)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteNode(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM sandbox_nodes WHERE id=$1`, id)
	s.audit(r, "sandbox_node.delete", "sandbox_node", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) testNode(w http.ResponseWriter, r *http.Request) {
	s.checkNode(r.Context(), chi.URLParam(r, "id"))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listSandboxes(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(),
		`SELECT x.id, u.email, n.name, x.status, x.mem_mb, x.created_at, x.last_used_at FROM sandboxes x
		 JOIN users u ON u.id=x.user_id JOIN sandbox_nodes n ON n.id=x.node_id WHERE x.status<>'removed' ORDER BY x.last_used_at DESC LIMIT 200`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, email, node, status string
		var mem int
		var created, used time.Time
		if rows.Scan(&id, &email, &node, &status, &mem, &created, &used) == nil {
			out = append(out, map[string]any{"id": id, "user": email, "node": node, "status": status, "memMB": mem, "createdAt": created, "lastUsedAt": used})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// reclaim 强制回收：删除容器但保留用户工作区。
func (s *Server) reclaimSandbox(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.removeSandbox(r.Context(), id); err != nil {
		writeErr(w, http.StatusBadGateway, "sandbox.reclaim_failed", err.Error())
		return
	}
	s.audit(r, "sandbox.reclaim", "sandbox", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) removeSandbox(ctx context.Context, id string) error {
	var nodeID string
	if s.DB.QueryRow(ctx, `SELECT node_id FROM sandboxes WHERE id=$1 AND status<>'removed'`, id).Scan(&nodeID) != nil {
		return errors.New("沙箱不存在")
	}
	if cl, err := s.nodeClient(ctx, nodeID); err == nil {
		if err := cl.Remove(ctx, id, ""); err != nil {
			return err
		}
	}
	_, _ = s.DB.Exec(ctx, `UPDATE sandboxes SET status='removed' WHERE id=$1`, id)
	return nil
}

// ---------- 后台：节点健康检查与闲置回收 ----------

func (s *Server) checkNode(ctx context.Context, id string) {
	var endpoint string
	var tok []byte
	if s.DB.QueryRow(ctx, `SELECT endpoint, token_enc FROM sandbox_nodes WHERE id=$1`, id).Scan(&endpoint, &tok) != nil {
		return
	}
	plain, err := s.Vault.Open(tok)
	if err != nil {
		return
	}
	_, herr := sandbox.NewClient(endpoint, plain).Health(ctx)
	status, msg := "ok", ""
	if herr != nil {
		status, msg = "down", trunc(herr.Error(), 200)
	}
	_, _ = s.DB.Exec(ctx, `UPDATE sandbox_nodes SET status=$2, last_error=$3, last_checked_at=now() WHERE id=$1`, id, status, msg)
}

func (s *Server) sweepSandboxes(ctx context.Context) {
	rows, err := s.DB.Query(ctx, `SELECT id FROM sandbox_nodes WHERE enabled`)
	if err == nil {
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			s.checkNode(ctx, id)
		}
	}
	// 闲置 15 分钟 → 休眠
	rows, err = s.DB.Query(ctx, `UPDATE sandboxes SET status='sleeping' WHERE status='running' AND last_used_at < now()-make_interval(secs=>$1) RETURNING id, node_id`, sandboxIdle.Seconds())
	if err == nil {
		type pair struct{ id, node string }
		var ps []pair
		for rows.Next() {
			var p pair
			if rows.Scan(&p.id, &p.node) == nil {
				ps = append(ps, p)
			}
		}
		rows.Close()
		for _, p := range ps {
			if cl, err := s.nodeClient(ctx, p.node); err == nil {
				_ = cl.Stop(ctx, p.id)
			}
		}
	}
	// 休眠超过 24 小时 → 回收容器（工作区保留）
	rows, err = s.DB.Query(ctx, `SELECT id FROM sandboxes WHERE status='sleeping' AND last_used_at < now()-make_interval(secs=>$1)`, sandboxExpire.Seconds())
	if err == nil {
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			_ = s.removeSandbox(ctx, id)
		}
	}
}

var _ = auth.HashToken
