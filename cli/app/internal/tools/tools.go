package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"lunaris-cli/internal/client"
	"lunaris-cli/internal/mcp"
)

const maxOutputBytes = 32 * 1024

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "dist": true, "build": true,
	"target": true, ".next": true, ".venv": true, "vendor": true, "__pycache__": true,
}

var highRiskCmdRe = regexp.MustCompile(`(?i)(^|\s|;|&|\|)(rm\s+-[rf]{1,2}\s+/|rm\s+-rf\s+~|mkfs|dd\s+if=|shutdown|reboot|halt|poweroff|sudo\s+|chmod\s+-R\s+777|chown\s+-R|git\s+push\s+.*--force|git\s+reset\s+--hard|curl\s+.*\|\s*(sh|bash)|wget\s+.*\|\s*(sh|bash)|format\s+[a-z]:|del\s+/s\s+/q|Remove-Item\s+.*-Recurse.*-Force)`)

// RiskLevel classifies whether a tool call needs explicit user confirmation.
type RiskLevel int

const (
	RiskRead RiskLevel = iota
	RiskWrite
	RiskHigh
)

type ToolMeta struct {
	Name    string
	Label   string
	Risk    RiskLevel
	Reason  string
	Summary string
	Diff    string
	Touched string
}

// GitFileStat summarizes one modified file in git status/diff.
type GitFileStat struct {
	Status string
	Path   string
}

type GitSummary struct {
	Branch string
	Files  []GitFileStat
}

// Definitions returns OpenCode-grade tool definitions (filtered by permission mode).
func Definitions(permission string, mcpMgr *mcp.Manager) []client.ToolDef {
	readOnly := permission == "plan"
	defs := []client.ToolDef{
		fn("read_file", "读取工作区文件内容（支持指定起止行号）", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":       map[string]any{"type": "string", "description": "相对工作目录的文件路径"},
				"start_line": map[string]any{"type": "integer", "description": "起始行（1 开始，可选）"},
				"end_line":   map[string]any{"type": "integer", "description": "结束行（含，可选）"},
			},
			"required": []string{"path"},
		}),
		fn("grep_search", "在工作区中按正则/关键字快速搜索代码内容（自动忽略 .git / node_modules）", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{"type": "string", "description": "搜索关键字或正则表达式"},
				"path":    map[string]any{"type": "string", "description": "限定搜索子目录或文件（可选）"},
			},
			"required": []string{"pattern"},
		}),
		fn("glob_files", "按通配符或关键词查找工作区中的文件路径", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{"type": "string", "description": "文件名片段或通配符，例如 *.go 或 *.tsx"},
				"path":    map[string]any{"type": "string", "description": "起始子目录（可选）"},
			},
		}),
		fn("list_dir", "列出目录内容及文件大小", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "相对目录路径（留空表示工作区根目录）"},
			},
		}),
		fn("git_status", "查看当前 Git 分支、变更文件与 diff 摘要", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"diff": map[string]any{"type": "boolean", "description": "是否附带详细 git diff（可选）"},
			},
		}),
		fn("diagnostics", "自动运行项目静态检查 / 类型检查（Go vet / TypeScript tsc / Python / Rust）", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "可选子目录"},
			},
		}),
		fn("web_fetch", "抓取公开 HTTPS 文档或网页正文内容（只读）", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url": map[string]any{"type": "string", "description": "https:// URL"},
			},
			"required": []string{"url"},
		}),
	}
	if !readOnly {
		defs = append(defs,
			fn("edit_file", "精确替换文件中的目标片段（自动生成差异预览）", map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":        map[string]any{"type": "string", "description": "相对文件路径"},
					"old_string":  map[string]any{"type": "string", "description": "要替换的原始精确文本"},
					"new_string":  map[string]any{"type": "string", "description": "替换后的新文本"},
					"replace_all": map[string]any{"type": "boolean", "description": "是否替换所有匹配项"},
				},
				"required": []string{"path", "old_string", "new_string"},
			}),
			fn("write_file", "创建或覆写工作区文件（自动创建父目录）", map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":    map[string]any{"type": "string", "description": "相对文件路径"},
					"content": map[string]any{"type": "string", "description": "完整文件内容"},
				},
				"required": []string{"path", "content"},
			}),
			fn("delete_file", "删除工作区中的单个文件", map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{"type": "string", "description": "相对文件路径"},
				},
				"required": []string{"path"},
			}),
			fn("run_shell", "在工作区目录执行终端命令（macOS/Linux 使用 bash，Windows 使用 PowerShell）", map[string]any{
				"type": "object",
				"properties": map[string]any{
					"command": map[string]any{"type": "string", "description": "要执行的命令"},
					"timeout": map[string]any{"type": "integer", "description": "超时秒数（默认 60，最大 300）"},
				},
				"required": []string{"command"},
			}),
		)
	}
	if mcpMgr != nil {
		for _, t := range mcpMgr.Tools() {
			defs = append(defs, fn(t.FullName, t.Description, t.InputSchema))
		}
	}
	return defs
}

func fn(name, desc string, params map[string]any) client.ToolDef {
	return client.ToolDef{
		Type: "function",
		Function: client.FunctionDef{
			Name:        name,
			Description: desc,
			Parameters:  params,
		},
	}
}

func LabelOf(name string) string {
	switch name {
	case "read_file":
		return "读取文件"
	case "edit_file":
		return "编辑文件"
	case "write_file":
		return "写入文件"
	case "delete_file":
		return "删除文件"
	case "grep_search":
		return "搜索代码"
	case "glob_files":
		return "查找文件"
	case "list_dir":
		return "列出目录"
	case "run_shell":
		return "执行命令"
	case "git_status":
		return "Git 状态"
	case "diagnostics":
		return "静态诊断"
	case "web_fetch":
		return "抓取网页"
	default:
		if strings.HasPrefix(name, "mcp__") {
			return "MCP 工具"
		}
		return name
	}
}

// Inspect analyzes a tool call before execution: classifies risk, builds summary & unified diff preview.
func Inspect(cwd, name, rawArgs string) ToolMeta {
	args := parseArgs(rawArgs)
	meta := ToolMeta{Name: name, Label: LabelOf(name), Risk: RiskRead}
	switch name {
	case "read_file":
		meta.Summary = strArg(args, "path")
	case "grep_search":
		meta.Summary = fmt.Sprintf("/%s/ %s", strArg(args, "pattern"), strArg(args, "path"))
	case "glob_files":
		meta.Summary = strArg(args, "pattern")
	case "list_dir":
		p := strArg(args, "path")
		if p == "" {
			p = "."
		}
		meta.Summary = p
	case "git_status":
		meta.Summary = "git status"
	case "diagnostics":
		meta.Summary = "项目诊断检查"
	case "web_fetch":
		meta.Summary = strArg(args, "url")
	case "edit_file":
		p := strArg(args, "path")
		meta.Summary = p
		meta.Touched = p
		meta.Risk = RiskWrite
		if isSensitivePath(cwd, p) {
			meta.Risk = RiskHigh
			meta.Reason = "涉及敏感路径或工作区外文件"
		}
		if full, err := safeResolve(cwd, p); err == nil {
			if orig, err := os.ReadFile(full); err == nil {
				oldS, newS := strArg(args, "old_string"), strArg(args, "new_string")
				if oldS != "" && strings.Contains(string(orig), oldS) {
					updated := strings.Replace(string(orig), oldS, newS, 1)
					if boolArg(args, "replace_all") {
						updated = strings.ReplaceAll(string(orig), oldS, newS)
					}
					meta.Diff = BuildUnifiedDiff(p, string(orig), updated)
				}
			}
		}
	case "write_file":
		p := strArg(args, "path")
		meta.Summary = p
		meta.Touched = p
		meta.Risk = RiskWrite
		if isSensitivePath(cwd, p) {
			meta.Risk = RiskHigh
			meta.Reason = "涉及敏感路径或工作区外文件"
		}
		var orig string
		if full, err := safeResolve(cwd, p); err == nil {
			if b, err := os.ReadFile(full); err == nil {
				orig = string(b)
			}
		}
		meta.Diff = BuildUnifiedDiff(p, orig, strArg(args, "content"))
	case "delete_file":
		p := strArg(args, "path")
		meta.Summary = p
		meta.Touched = p
		meta.Risk = RiskHigh
		meta.Reason = "删除文件操作"
	case "run_shell":
		cmd := strArg(args, "command")
		meta.Summary = clipLine(cmd, 80)
		meta.Risk = RiskWrite
		if highRiskCmdRe.MatchString(cmd) {
			meta.Risk = RiskHigh
			meta.Reason = "命中高危命令安全规则"
		}
	default:
		if strings.HasPrefix(name, "mcp__") {
			meta.Summary = name
			meta.Risk = RiskWrite
		}
	}
	return meta
}

// NeedsApproval determines whether the current permission mode requires user confirmation.
func NeedsApproval(permission string, risk RiskLevel, sessionAllowed bool) bool {
	if risk == RiskRead {
		return false
	}
	if risk == RiskHigh {
		return true // High-risk commands & deletions ALWAYS prompt, even in auto/turbo!
	}
	switch permission {
	case "plan":
		return true
	case "auto", "turbo":
		return false
	default: // ask
		return !sessionAllowed
	}
}

// Execute runs the requested tool in cwd.
func Execute(ctx context.Context, cwd, name, rawArgs string, mcpMgr *mcp.Manager) (string, error) {
	args := parseArgs(rawArgs)
	switch name {
	case "read_file":
		return execReadFile(cwd, args)
	case "edit_file":
		return execEditFile(cwd, args)
	case "write_file":
		return execWriteFile(cwd, args)
	case "delete_file":
		return execDeleteFile(cwd, args)
	case "grep_search":
		return execGrep(cwd, args)
	case "glob_files":
		return execGlob(cwd, args)
	case "list_dir":
		return execListDir(cwd, args)
	case "run_shell":
		return execShell(ctx, cwd, args)
	case "git_status":
		return execGitStatus(ctx, cwd, boolArg(args, "diff"))
	case "diagnostics":
		return execDiagnostics(ctx, cwd, strArg(args, "path"))
	case "web_fetch":
		return execWebFetch(ctx, strArg(args, "url"))
	default:
		if strings.HasPrefix(name, "mcp__") && mcpMgr != nil {
			return mcpMgr.CallTool(ctx, name, args)
		}
		return "", fmt.Errorf("未知工具：%s", name)
	}
}

func safeResolve(cwd, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return cwd, nil
	}
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		return "", err
	}
	var target string
	if filepath.IsAbs(rel) {
		target = filepath.Clean(rel)
	} else {
		target = filepath.Clean(filepath.Join(absCwd, rel))
	}
	relTo, err := filepath.Rel(absCwd, target)
	if err != nil || strings.HasPrefix(relTo, "..") {
		return "", fmt.Errorf("拒绝越界访问工作区外路径：%s", rel)
	}
	return target, nil
}

func isSensitivePath(cwd, rel string) bool {
	if _, err := safeResolve(cwd, rel); err != nil {
		return true
	}
	low := strings.ToLower(filepath.ToSlash(rel))
	for _, pat := range []string{".env", ".ssh", "id_rsa", "id_ed25519", ".pem", ".p12", ".jks", ".keystore", "secrets", "credentials"} {
		if strings.Contains(low, pat) {
			return true
		}
	}
	return false
}

func execReadFile(cwd string, args map[string]any) (string, error) {
	full, err := safeResolve(cwd, strArg(args, "path"))
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(b), "\n")
	start := intArg(args, "start_line", 1)
	end := intArg(args, "end_line", len(lines))
	if start < 1 {
		start = 1
	}
	if end > len(lines) || end < start {
		end = len(lines)
	}
	if end-start > 400 {
		end = start + 400
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "文件：%s（共 %d 行，显示 %d-%d 行）\n", strArg(args, "path"), len(lines), start, end)
	for i := start; i <= end; i++ {
		fmt.Fprintf(&sb, "%4d | %s\n", i, strings.TrimRight(lines[i-1], "\r"))
	}
	return clipText(sb.String(), maxOutputBytes), nil
}

func execEditFile(cwd string, args map[string]any) (string, error) {
	full, err := safeResolve(cwd, strArg(args, "path"))
	if err != nil {
		return "", err
	}
	origBytes, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	orig := string(origBytes)
	oldS := strArg(args, "old_string")
	newS := strArg(args, "new_string")
	if oldS == "" {
		return "", errors.New("old_string 不能为空")
	}
	cnt := strings.Count(orig, oldS)
	if cnt == 0 {
		return "", errors.New("未找到匹配的 old_string，请先用 read_file 核对精确内容")
	}
	var updated string
	if boolArg(args, "replace_all") {
		updated = strings.ReplaceAll(orig, oldS, newS)
	} else {
		if cnt > 1 {
			return "", fmt.Errorf("old_string 命中了 %d 处，请提供更多上下文或设 replace_all=true", cnt)
		}
		updated = strings.Replace(orig, oldS, newS, 1)
	}
	if err := os.WriteFile(full, []byte(updated), 0o644); err != nil {
		return "", err
	}
	diff := BuildUnifiedDiff(strArg(args, "path"), orig, updated)
	return fmt.Sprintf("已更新 %s\n%s", strArg(args, "path"), diff), nil
}

func execWriteFile(cwd string, args map[string]any) (string, error) {
	full, err := safeResolve(cwd, strArg(args, "path"))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", err
	}
	content := strArg(args, "content")
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("已写入 %s（%d 字节）", strArg(args, "path"), len(content)), nil
}

func execDeleteFile(cwd string, args map[string]any) (string, error) {
	full, err := safeResolve(cwd, strArg(args, "path"))
	if err != nil {
		return "", err
	}
	if err := os.Remove(full); err != nil {
		return "", err
	}
	return fmt.Sprintf("已删除 %s", strArg(args, "path")), nil
}

func execGrep(cwd string, args map[string]any) (string, error) {
	pat := strArg(args, "pattern")
	if pat == "" {
		return "", errors.New("pattern 不能为空")
	}
	re, err := regexp.Compile("(?i)" + pat)
	if err != nil {
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(pat))
	}
	root, err := safeResolve(cwd, strArg(args, "path"))
	if err != nil {
		return "", err
	}
	var hits []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || len(hits) >= 80 {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 512*1024 {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil || bytes.IndexByte(b, 0) >= 0 {
			return nil
		}
		rel, _ := filepath.Rel(cwd, p)
		lines := strings.Split(string(b), "\n")
		for idx, l := range lines {
			if re.MatchString(l) {
				hits = append(hits, fmt.Sprintf("%s:%d: %s", filepath.ToSlash(rel), idx+1, clipLine(strings.TrimRight(l, "\r"), 140)))
				if len(hits) >= 80 {
					break
				}
			}
		}
		return nil
	})
	if len(hits) == 0 {
		return "未找到匹配结果", nil
	}
	return strings.Join(hits, "\n"), nil
}

func execGlob(cwd string, args map[string]any) (string, error) {
	pat := strings.ToLower(strings.TrimSpace(strArg(args, "pattern")))
	root, err := safeResolve(cwd, strArg(args, "path"))
	if err != nil {
		return "", err
	}
	var files []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || len(files) >= 120 {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(cwd, p)
		rel = filepath.ToSlash(rel)
		if pat == "" {
			files = append(files, rel)
			return nil
		}
		if ok, _ := filepath.Match(pat, strings.ToLower(d.Name())); ok || strings.Contains(strings.ToLower(rel), strings.Trim(pat, "*")) {
			files = append(files, rel)
		}
		return nil
	})
	if len(files) == 0 {
		return "未找到匹配文件", nil
	}
	sort.Strings(files)
	return strings.Join(files, "\n"), nil
}

func execListDir(cwd string, args map[string]any) (string, error) {
	dir, err := safeResolve(cwd, strArg(args, "path"))
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, e := range entries {
		if e.IsDir() {
			lines = append(lines, e.Name()+"/")
		} else {
			sz := int64(0)
			if info, err := e.Info(); err == nil {
				sz = info.Size()
			}
			lines = append(lines, fmt.Sprintf("%s (%d B)", e.Name(), sz))
		}
	}
	if len(lines) == 0 {
		return "(空目录)", nil
	}
	return strings.Join(lines, "\n"), nil
}

func execShell(ctx context.Context, cwd string, args map[string]any) (string, error) {
	command := strings.TrimSpace(strArg(args, "command"))
	if command == "" {
		return "", errors.New("command 不能为空")
	}
	timeoutSec := intArg(args, "timeout", 60)
	if timeoutSec < 5 {
		timeoutSec = 5
	}
	if timeoutSec > 300 {
		timeoutSec = 300
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "powershell", "-NoProfile", "-NonInteractive", "-Command", command)
	} else {
		cmd = exec.CommandContext(runCtx, "bash", "-lc", command)
	}
	cmd.Dir = cwd
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	text := clipText(strings.TrimSpace(out.String()), maxOutputBytes)
	if err != nil {
		if text == "" {
			return "", err
		}
		return text, fmt.Errorf("命令退出异常：%v", err)
	}
	if text == "" {
		return "(命令执行成功，无输出)", nil
	}
	return text, nil
}

func execGitStatus(ctx context.Context, cwd string, withDiff bool) (string, error) {
	g := ReadGitSummary(ctx, cwd)
	var sb strings.Builder
	fmt.Fprintf(&sb, "分支：%s\n", g.Branch)
	if len(g.Files) == 0 {
		sb.WriteString("工作区干净，无未提交变更。\n")
	} else {
		for _, f := range g.Files {
			fmt.Fprintf(&sb, "  %s %s\n", f.Status, f.Path)
		}
	}
	if withDiff {
		diff := ReadGitDiff(ctx, cwd)
		if diff != "" {
			sb.WriteString("\n" + clipText(diff, maxOutputBytes))
		}
	}
	return sb.String(), nil
}

func ReadGitSummary(ctx context.Context, cwd string) GitSummary {
	out := GitSummary{Branch: "-"}
	c1, cancel1 := context.WithTimeout(ctx, 3*time.Second)
	defer cancel1()
	if b, err := exec.CommandContext(c1, "git", "-C", cwd, "rev-parse", "--abbrev-ref", "HEAD").Output(); err == nil {
		if s := strings.TrimSpace(string(b)); s != "" {
			out.Branch = s
		}
	}
	c2, cancel2 := context.WithTimeout(ctx, 3*time.Second)
	defer cancel2()
	if b, err := exec.CommandContext(c2, "git", "-C", cwd, "status", "--porcelain").Output(); err == nil {
		for _, line := range strings.Split(strings.TrimRight(string(b), "\r\n"), "\n") {
			if len(line) < 4 {
				continue
			}
			st := strings.TrimSpace(line[:2])
			p := strings.TrimSpace(line[3:])
			out.Files = append(out.Files, GitFileStat{Status: st, Path: p})
		}
	}
	return out
}

func ReadGitDiff(ctx context.Context, cwd string) string {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	b, err := exec.CommandContext(c, "git", "-C", cwd, "diff", "--stat", "-p").Output()
	if err != nil {
		return ""
	}
	return string(b)
}

func execDiagnostics(ctx context.Context, cwd, sub string) (string, error) {
	dir, err := safeResolve(cwd, sub)
	if err != nil {
		return "", err
	}
	var results []string
	runCheck := func(label string, name string, args ...string) {
		if _, err := exec.LookPath(name); err != nil {
			return
		}
		c, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(c, name, args...)
		cmd.Dir = dir
		b, err := cmd.CombinedOutput()
		if err == nil {
			results = append(results, fmt.Sprintf("✓ %s: 0 错误", label))
		} else {
			results = append(results, fmt.Sprintf("✗ %s:\n%s", label, clipText(string(b), 4000)))
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		runCheck("go vet", "go", "vet", "./...")
	}
	if _, err := os.Stat(filepath.Join(dir, "tsconfig.json")); err == nil {
		runCheck("tsc", "npx", "--no-install", "tsc", "--noEmit")
	}
	if _, err := os.Stat(filepath.Join(dir, "Cargo.toml")); err == nil {
		runCheck("cargo check", "cargo", "check", "--quiet")
	}
	if len(results) == 0 {
		return "未检测到 go.mod / tsconfig.json / Cargo.toml，请用 run_shell 运行项目特定检查命令。", nil
	}
	return strings.Join(results, "\n\n"), nil
}

func execWebFetch(ctx context.Context, rawURL string) (string, error) {
	if !strings.HasPrefix(rawURL, "https://") {
		return "", errors.New("web_fetch 仅支持 https:// 地址")
	}
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Lunaris-CLI")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	// Strip HTML tags lightly if HTML
	text := string(b)
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "html") {
		reTag := regexp.MustCompile(`<[^>]+>`)
		text = reTag.ReplaceAllString(text, " ")
		text = strings.Join(strings.Fields(text), " ")
	}
	return clipText(text, 12000), nil
}

// BuildUnifiedDiff creates a compact human-readable +/- diff snippet.
func BuildUnifiedDiff(path, before, after string) string {
	a := strings.Split(strings.ReplaceAll(before, "\r\n", "\n"), "\n")
	b := strings.Split(strings.ReplaceAll(after, "\r\n", "\n"), "\n")
	var out []string
	out = append(out, "--- a/"+path, "+++ b/"+path)
	i, j := 0, 0
	for i < len(a) && j < len(b) && a[i] == b[j] {
		i++
		j++
	}
	endA, endB := len(a)-1, len(b)-1
	for endA >= i && endB >= j && a[endA] == b[endB] {
		endA--
		endB--
	}
	ctxStart := max(0, i-2)
	for k := ctxStart; k < i; k++ {
		out = append(out, " "+a[k])
	}
	for k := i; k <= endA && len(out) < 42; k++ {
		out = append(out, "-"+a[k])
	}
	for k := j; k <= endB && len(out) < 70; k++ {
		out = append(out, "+"+b[k])
	}
	ctxEnd := min(len(a)-1, endA+2)
	for k := endA + 1; k <= ctxEnd && len(out) < 76; k++ {
		out = append(out, " "+a[k])
	}
	return strings.Join(out, "\n")
}

func parseArgs(raw string) map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal([]byte(raw), &m)
	return m
}

func strArg(m map[string]any, k string) string {
	v, _ := m[k].(string)
	return v
}

func boolArg(m map[string]any, k string) bool {
	v, _ := m[k].(bool)
	return v
}

func intArg(m map[string]any, k string, def int) int {
	if f, ok := m[k].(float64); ok {
		return int(f)
	}
	return def
}

func clipLine(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func clipText(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	head := maxBytes * 2 / 3
	tail := maxBytes - head
	return s[:head] + "\n…(已截断中间输出)…\n" + s[len(s)-tail:]
}
