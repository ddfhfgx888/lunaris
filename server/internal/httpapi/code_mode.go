package httpapi

import (
	"net/url"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
)

// Code 模式：mode=code 的对话 = 一个编码会话，绑定运行环境、可选的 Git 仓库与权限模式。

// codeSession 是 chats.code 列的内容。
type codeSession struct {
	Environment string `json:"environment"` // cloud | local
	Repo        string `json:"repo,omitempty"`
	Branch      string `json:"branch,omitempty"`
	Permission  string `json:"permission"`    // ask | auto | turbo | plan
	Dir         string `json:"dir,omitempty"` // 仅 cloud：沙箱里的会话目录
	Archive     string `json:"archive,omitempty"` // 仅 cloud：工作目录来自上传的压缩包时，记录原文件名
	// Engine：执行引擎。空 = 内置工具循环（builtin）；pi = 高级编码（编码代理 Pi，见 pi_engine.go）
	Engine string `json:"engine,omitempty"`
}

// 只允许 https 开头、由安全字符组成的 Git 地址：拒绝 git@、file:、空白与 shell 元字符。
var (
	repoRe   = regexp.MustCompile(`^https://[A-Za-z0-9][A-Za-z0-9._~:/@%+=-]*$`)
	branchRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,100}$`)
)

const maxRepoLen = 300

// shq 对 shell 参数加单引号。
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// parseCodeInput 校验创建请求里的 code 字段；不含 dir（由创建流程决定）。
func parseCodeInput(in *codeInput) (*codeSession, string) {
	if in == nil {
		in = &codeInput{}
	}
	cs := &codeSession{Environment: in.Environment, Repo: strings.TrimSpace(in.Repo), Branch: strings.TrimSpace(in.Branch), Permission: in.Permission}
	if cs.Environment != "cloud" && cs.Environment != "local" {
		return nil, "code.environment 只能是 cloud 或 local"
	}
	if cs.Permission == "" {
		cs.Permission = "ask"
	}
	if cs.Permission != "ask" && cs.Permission != "auto" && cs.Permission != "turbo" && cs.Permission != "plan" {
		return nil, "code.permission 只能是 ask、auto、turbo 或 plan"
	}
	if in.Engine == "opencode" && cs.Environment != "local" {
		return nil, "OpenCode 仅支持本机工作目录"
	}
	switch in.Engine {
	case "", "builtin":
	case "pi", "opencode":
		cs.Engine = in.Engine
	default:
		return nil, "code.engine 只能是 builtin、pi 或 opencode"
	}
	if cs.Repo != "" && (len(cs.Repo) > maxRepoLen || !repoRe.MatchString(cs.Repo)) {
		return nil, "code.repo 只允许 https:// 开头的 Git 地址（最长 300 字符，不含空白与特殊字符）"
	}
	if u, err := url.Parse(cs.Repo); cs.Repo != "" && (err != nil || u.User != nil) { // 写在地址里的令牌会明文入库并进入提示词
		return nil, "仓库地址里不要写用户名或令牌，请在“设置 → Git”里填写凭据"
	}
	if cs.Branch != "" && !branchRe.MatchString(cs.Branch) {
		return nil, "code.branch 只允许字母、数字和 . _ / -（最长 100 字符）"
	}
	if id := strings.TrimSpace(in.ArchiveFileID); id != "" {
		switch {
		case cs.Repo != "" || cs.Branch != "":
			return nil, "code.archiveFileId 与 code.repo / code.branch 不能同时提供"
		case cs.Environment != "cloud":
			return nil, "code.archiveFileId 只能用于云端（cloud）会话"
		case !uuidRe.MatchString(id):
			return nil, "code.archiveFileId 必须是 POST /files 返回的文件 ID"
		}
	}
	return cs, ""
}

type codeInput struct {
	Environment   string `json:"environment"`
	Repo          string `json:"repo"`
	Branch        string `json:"branch"`
	Permission    string `json:"permission"`
	ArchiveFileID string `json:"archiveFileId"` // 仅创建会话时有效，不保存
	Engine        string `json:"engine"`        // builtin（缺省）| pi | opencode（仅本机）
}

// archiveBundle 是校验并规范化之后、等待写入沙箱的 tar.gz（临时文件）。
type archiveBundle struct {
	path  string
	size  int64
	name  string
	stats archiveStats
}

func (b *archiveBundle) Close() {
	if b != nil && b.path != "" {
		_ = os.Remove(b.path)
	}
}

// loadArchiveBundle 取出用户上传的压缩包，校验后重新打包。失败时返回 HTTP 状态码、错误码与消息。
func (s *Server) loadArchiveBundle(ctx context.Context, uid, orgID, fileID string) (*archiveBundle, int, string, string) {
	var name string
	var data []byte
	if s.DB.QueryRow(ctx, `SELECT name, data FROM files WHERE id=$1 AND owner_id=$2 AND org_id=$3`, fileID, uid, orgID).Scan(&name, &data) != nil {
		return nil, http.StatusNotFound, "file.not_found", "压缩包文件不存在（请先用 POST /files 上传，且只能使用自己的文件）"
	}
	tmp, err := os.CreateTemp("", "lunaris-archive-*.tar.gz")
	if err != nil {
		return nil, http.StatusInternalServerError, "internal", "服务器错误"
	}
	b := &archiveBundle{path: tmp.Name(), name: trunc(path.Base(strings.ReplaceAll(name, `\`, "/")), 100)}
	st, aerr := buildSanitizedTar(data, tmp)
	if cerr := tmp.Close(); aerr == nil && cerr != nil {
		aerr = &archiveError{status: http.StatusInternalServerError, code: "internal", msg: "服务器错误"}
	}
	if aerr != nil {
		b.Close()
		return nil, aerr.status, aerr.code, aerr.msg
	}
	fi, err := os.Stat(b.path)
	if err != nil {
		b.Close()
		return nil, http.StatusInternalServerError, "internal", "服务器错误"
	}
	b.size, b.stats = fi.Size(), st
	return b, 0, "", ""
}

const archiveChunk = 8 << 20 // 沙箱 agent 单次写文件上限 16MB，按 8MB 分块上传

// extractArchiveInSandbox 把规范化后的 tar.gz 分块写进沙箱并解到 cs.Dir。
func extractArchiveInSandbox(ctx context.Context, run func(cmd string, timeout int) (string, bool, error),
	write func(p string, data []byte) error, b *archiveBundle, dir string) (int, string, string) {
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmpDir := "/workspace/.run/archive-" + hex.EncodeToString(rnd[:])
	cleanup := func() { _, _, _ = run("rm -rf "+shq(tmpDir)+" "+shq(dir), 60) }
	unavailable := func(err error) (int, string, string) {
		cleanup()
		return http.StatusServiceUnavailable, "code.sandbox_unavailable", "云端沙箱当前不可用：" + trunc(err.Error(), 100)
	}
	f, err := os.Open(b.path)
	if err != nil {
		return http.StatusInternalServerError, "internal", "服务器错误"
	}
	defer f.Close()
	if out, ok, err := run("mkdir -p "+shq(dir)+" "+shq(tmpDir), 30); err != nil || !ok {
		if err == nil {
			err = fmt.Errorf("%s", tail(out, 100))
		}
		return unavailable(err)
	}
	buf := make([]byte, archiveChunk)
	for i := 0; ; i++ {
		n, rerr := io.ReadFull(f, buf)
		if n > 0 {
			if err := write(fmt.Sprintf("%s/part-%05d", tmpDir, i), buf[:n]); err != nil {
				return unavailable(err)
			}
		}
		if rerr != nil {
			break
		}
	}
	// 分块按序号（零填充）排序拼接，直接送进 tar；无论成败都删除临时块
	cmd := "cat " + shq(tmpDir) + "/part-* | tar -xzf - -C " + shq(dir)
	_, ok, err := run("{ "+cmd+"; }; rc=$?; rm -rf "+shq(tmpDir)+"; exit $rc", 300)
	if err != nil {
		return unavailable(err)
	}
	if !ok {
		cleanup()
		return http.StatusBadRequest, "code.archive_invalid", "压缩包无法解压到沙箱，请确认文件完整后重试"
	}
	return 0, "", ""
}

// prepareCloudDir 在用户的沙箱里准备会话目录：有仓库则浅克隆，有压缩包则解压，否则建空目录。
// 失败时返回 HTTP 状态码、错误码与消息；不会留下半成品目录。
func (s *Server) prepareCloudDir(ctx context.Context, uid, orgID string, cs *codeSession, arch *archiveBundle) (int, string, string) {
	if !s.sandboxAvailable(ctx, uid, orgID) {
		return http.StatusServiceUnavailable, "code.sandbox_unavailable", "云端沙箱当前不可用，无法创建云端会话"
	}
	id, cl, err := s.ensureSandbox(ctx, uid, orgID)
	if err != nil {
		return http.StatusServiceUnavailable, "code.sandbox_unavailable", "云端沙箱当前不可用：" + trunc(err.Error(), 100)
	}
	run := func(cmd string, timeout int) (string, bool, error) {
		res, err := cl.Exec(ctx, id, cmd, timeout)
		if err != nil {
			return "", false, err
		}
		out := res.Stderr
		if strings.TrimSpace(out) == "" {
			out = res.Stdout
		}
		return out, res.ExitCode == 0 && !res.TimedOut, nil
	}
	if arch != nil {
		write := func(p string, data []byte) error { return cl.WriteFile(ctx, id, p, data) }
		return extractArchiveInSandbox(ctx, run, write, arch, cs.Dir)
	}
	if cs.Repo == "" {
		if out, ok, err := run("mkdir -p "+shq(cs.Dir), 30); err != nil || !ok {
			if err != nil {
				out = safeErrText(err)
			}
			return http.StatusServiceUnavailable, "code.sandbox_unavailable", "无法在沙箱中创建会话目录：" + tail(out, 200)
		}
		return 0, "", ""
	}
	cmd := "mkdir -p " + shq(path.Dir(cs.Dir)) + " && GIT_TERMINAL_PROMPT=0 git clone --depth 1"
	if cs.Branch != "" {
		cmd += " --branch " + shq(cs.Branch)
	}
	cmd += " -- " + shq(cs.Repo) + " " + shq(cs.Dir)
	out, ok, err := run(cmd, 120)
	if err != nil {
		return http.StatusServiceUnavailable, "code.sandbox_unavailable", "云端沙箱当前不可用：" + trunc(safeErrText(err), 100)
	}
	if !ok {
		_, _, _ = run("rm -rf "+shq(cs.Dir), 30) // 清理克隆到一半的目录
		if strings.TrimSpace(out) == "" {
			out = "克隆超时或失败（沙箱设置可能不允许访问外网）"
		}
		return http.StatusBadRequest, "code.clone_failed", "克隆仓库失败：" + tail(out, 200)
	}
	return 0, "", ""
}

// tail 取字符串末尾 n 个字符（按 rune）。
func tail(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[len(r)-n:])
}

// inWorkDir 给命令加上 cd 前缀；非 Code 会话原样返回。
func (e *toolEnv) inWorkDir(cmd string) string {
	if e.workDir == "" {
		return cmd
	}
	return "cd " + shq(e.workDir) + " && " + cmd
}

// inWorkDirPath 把相对路径放到会话目录下；绝对路径保持不变（仍受沙箱 /workspace 限制）。
func (e *toolEnv) inWorkDirPath(p string) string {
	if e.workDir == "" || path.IsAbs(p) {
		return p
	}
	return path.Join(e.workDir, p)
}

// codeToolSet 按权限模式挑选并调整沙箱工具：
// plan 只留只读工具；ask 让写文件 / 执行命令类工具每次确认；auto 不确认。
// sandbox_export_file 不改动沙箱、只把文件交给用户本人：ask 下不确认，plan（只出计划）下不提供。
func codeToolSet(all map[string]serverTool, permission string) map[string]serverTool {
	labels := map[string]string{"sandbox_exec": "沙箱 · 执行命令", "code_run": "沙箱 · 运行代码", "sandbox_write_file": "沙箱 · 写入文件"}
	out := map[string]serverTool{}
	for k, t := range all {
		label, risky := labels[k]
		switch {
		case permission == "plan" && k == "sandbox_export_file":
			continue
		case permission == "plan" && risky:
			continue
		case permission == "ask" && risky:
			t.confirm, t.label = true, label
		}
		out[k] = t
	}
	return out
}

// codeGuide 是 Code 会话追加的系统提示：只有工作指引，不含任何人设。
func codeGuide(cs *codeSession) string {
	var sb strings.Builder
	sb.WriteString("你现在是编码助手，正在帮用户处理一个编码会话。")
	if cs.Environment == "cloud" {
		fmt.Fprintf(&sb, "工作目录是 %s（位于云端沙箱）；命令默认在该目录执行，相对路径也都以它为基准。", cs.Dir)
		if cs.Archive != "" {
			sb.WriteString("该目录是用户上传的压缩包解压而成的（不是 Git 仓库，除非压缩包里自带 .git）。")
		}
		if cs.Repo != "" {
			sb.WriteString("该目录已从 " + cs.Repo)
			if cs.Branch != "" {
				sb.WriteString("（分支 " + cs.Branch + "）")
			}
			sb.WriteString(" 浅克隆。")
		}
	} else {
		sb.WriteString("你在用户的本机上工作，通过 local__ 开头的工具读写文件、运行命令。")
		if cs.Repo != "" {
			sb.WriteString("相关仓库：" + cs.Repo + "。")
		}
	}
	sb.WriteString("工作要求：先阅读相关代码再动手修改；小步修改，每一步之后运行测试或命令来验证；不要凭空猜测命令输出，需要结果就去运行；工具结果会完整出现在下一条消息里，请直接使用，不要在回复中复述你的内部推理，也不要怀疑或评论“工具结果是否为空”；文件路径用相对工作目录的路径或绝对路径，不要使用 ../；改动完成后用简短的话总结变更了什么。")
	if cs.Permission == "plan" {
		sb.WriteString("\n当前为计划模式：只输出实施计划（要改哪些文件、每一步做什么、如何验证），不要执行任何修改或命令。")
	} else if cs.Permission == "turbo" && cs.Environment == "local" {
		sb.WriteString("\n当前为本机 Turbo 模式：可以直接访问任意非高危目录/文件（支持 ~/Desktop 等路径）并执行常规非破坏性终端命令，无需等待预授权文件夹；涉及删除、系统关键目录或敏感凭据等高危操作时会自动向用户确认。需要额外权限时也可主动调用 local__request_access 申报。")
	} else if cs.Environment == "local" {
		sb.WriteString("\n如果需要访问尚未授权的目录/文件或执行额外操作，可主动调用 local__request_access 向用户申报所需路径、操作和理由，获批后即可立即继续。")
	} else if cs.Environment == "cloud" && cs.Engine != "pi" { // Pi 引擎没有 sandbox_export_file
		sb.WriteString("\n" + sandboxDeliverGuide)
	}
	return sb.String()
}

// loadCode 解析 chats.code 列。
func loadCode(raw []byte) *codeSession {
	if len(raw) == 0 {
		return nil
	}
	var cs codeSession
	if json.Unmarshal(raw, &cs) != nil {
		return nil
	}
	return &cs
}
