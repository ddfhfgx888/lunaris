package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/sandbox"
)

// sandbox_export_file：把沙箱里的文件（或自动打包成 zip 的目录）交付给用户。
// 字节经 sandbox client 读出后写进 files 表（属于当前用户），通过 SSE file.created 推给客户端，
// 并随助手消息保存到 content.files（刷新后仍在）。给模型的结果只含下载名与大小，不含沙箱路径。

const (
	sandboxRoot          = "/workspace"
	exportDirMaxEntries  = 5000      // 目录打包：最多文件数
	exportDirMaxRawBytes = 200 << 20 // 目录打包：打包前的总大小上限
	exportChunk          = 45000     // 旧版 agent 兜底分块读取：base64 后 60000 字符，低于 Exec 64KB 输出上限
	exportArtifactMax    = 60000     // as=artifact 时可内联为产物的最大字符数
)

// exportedFile 是保存在助手消息 content.files 里的引用，也是 SSE file.created 的数据。
type exportedFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int    `json:"size"`
	Kind string `json:"kind"`          // file：单个文件；folder：目录自动打包的 zip
	URL  string `json:"url,omitempty"` // 下载地址（需带登录令牌）
}

// 凭据类路径黑名单：任何一段命中即拒绝导出（目录打包时跳过）。
var (
	exportDenyDirs = map[string]bool{".ssh": true, ".gnupg": true, ".aws": true, ".azure": true, ".kube": true, ".docker": true,
		".config/gh": true, ".password-store": true, ".lunaris": true}
	exportDenyFiles = map[string]bool{".netrc": true, ".git-credentials": true, ".npmrc": true, ".pypirc": true, ".pgpass": true,
		".bash_history": true, ".python_history": true, ".node_repl_history": true, "credentials": true, ".dockercfg": true}
	exportDenyFileRe = regexp.MustCompile(`^(\.env(\..+)?|id_(rsa|dsa|ecdsa|ed25519)(\.pub)?|askpass-.*\.sh|.*\.(pem|key|p12|pfx|keystore|jks))$`)
	exportEnvOK      = map[string]bool{".env.example": true, ".env.sample": true, ".env.template": true, ".env.dist": true}
)

// exportDenied 判断规范化后的绝对路径是否命中凭据黑名单。
func exportDenied(p string) bool {
	segs := strings.Split(strings.Trim(p, "/"), "/")
	for i, s := range segs {
		if exportDenyDirs[s] || (i+1 < len(segs) && exportDenyDirs[s+"/"+segs[i+1]]) {
			return true
		}
	}
	base := segs[len(segs)-1]
	if exportEnvOK[base] {
		return false
	}
	return exportDenyFiles[base] || exportDenyFileRe.MatchString(base)
}

// exportResolve 把模型给的路径落到会话目录（相对路径）并规范化；必须在 /workspace 内、不含控制字符、不命中黑名单。
func exportResolve(env *toolEnv, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("缺少 path")
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", errors.New("路径不能包含控制字符")
		}
	}
	p := raw
	if !path.IsAbs(p) {
		base := env.workDir
		if base == "" {
			base = sandboxRoot
		}
		p = path.Join(base, p)
	}
	p = path.Clean(p)
	if p != sandboxRoot && !strings.HasPrefix(p, sandboxRoot+"/") {
		return "", errors.New("只能导出沙箱工作区 /workspace 内的文件")
	}
	if exportDenied(p) {
		return "", errors.New("出于安全考虑，不能导出凭据类文件（如 .ssh、.env、密钥文件）")
	}
	return p, nil
}

// exportName 消毒下载名：只取最后一段，去掉控制字符与路径分隔符，限制长度。
func exportName(want, fallback string) string {
	n := strings.TrimSpace(want)
	if n == "" {
		n = fallback
	}
	n = strings.ReplaceAll(n, `\`, "/")
	n = path.Base(n)
	n = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, n)
	n = strings.TrimLeft(strings.TrimSpace(n), ".")
	if n == "" || n == "_" {
		n = "export"
	}
	if r := []rune(n); len(r) > 120 { // 保留扩展名
		ext := filepath.Ext(n)
		if len([]rune(ext)) > 16 {
			ext = ""
		}
		n = string(r[:120-len([]rune(ext))]) + ext
	}
	return n
}

var exportMimes = map[string]string{
	".txt": "text/plain", ".log": "text/plain", ".md": "text/markdown", ".markdown": "text/markdown", ".csv": "text/csv", ".tsv": "text/tab-separated-values",
	".json": "application/json", ".xml": "application/xml", ".yaml": "application/yaml", ".yml": "application/yaml", ".toml": "text/plain",
	".html": "text/html", ".htm": "text/html", ".css": "text/css", ".js": "text/javascript", ".ts": "text/plain", ".py": "text/x-python",
	".go": "text/plain", ".java": "text/plain", ".c": "text/plain", ".cpp": "text/plain", ".h": "text/plain", ".rs": "text/plain", ".sh": "text/x-shellscript", ".sql": "text/plain",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".bmp": "image/bmp", ".ico": "image/x-icon",
	".pdf": "application/pdf", ".zip": "application/zip", ".gz": "application/gzip", ".tgz": "application/gzip", ".tar": "application/x-tar",
	".7z": "application/x-7z-compressed", ".bz2": "application/x-bzip2", ".xz": "application/x-xz",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document", ".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation", ".doc": "application/msword", ".xls": "application/vnd.ms-excel",
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".ogg": "audio/ogg", ".m4a": "audio/mp4", ".mp4": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime",
	".ipynb": "application/json", ".epub": "application/epub+zip",
}

// exportMime 按扩展名推断 MIME，未知时按内容检测（去掉参数）。
func exportMime(name string, data []byte) string {
	if m, ok := exportMimes[strings.ToLower(filepath.Ext(name))]; ok {
		return m
	}
	return strings.Split(http.DetectContentType(data), ";")[0]
}

// exportLimit 返回本次导出的字节上限：服务端硬上限 20MB 与套餐单文件上限取小。
func (s *Server) exportLimit(ctx context.Context, uid, orgID string) (int, effPlan) {
	limit := maxFileSize
	g := s.planGate(ctx, uid, orgID)
	if g.planRow != nil && g.Limits.MaxFileMB > 0 && g.Limits.MaxFileMB<<20 < limit {
		limit = g.Limits.MaxFileMB << 20
	}
	return limit, g
}

func fmtMB(n int64) string {
	switch {
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MB"
	case n >= 1<<10:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KB"
	}
	return strconv.FormatInt(n, 10) + " B"
}

func tooLargeMsg(what string, size int64, limit int) error {
	return fmt.Errorf("%s大小 %s，超过导出上限 %s，无法交付。请改为压缩（如 tar.gz / zip）、拆分成多个较小的文件，或只导出需要的部分后再调用 sandbox_export_file", what, fmtMB(size), fmtMB(int64(limit)))
}

// probe 在沙箱里解析路径的真实位置（跟随符号链接）与类型。
type probeResult struct {
	kind string // FILE | DIR | NONE | OTHER
	size int64
	real string
}

func exportProbe(ctx context.Context, cl *sandbox.Client, id, p string) (probeResult, error) {
	cmd := "p=" + shq(p) + `; r=$(realpath -e -- "$p" 2>/dev/null) || { echo NONE; exit 0; }; ` +
		`if [ -d "$r" ]; then echo "DIR 0 $r"; elif [ -f "$r" ]; then echo "FILE $(stat -c %s -- "$r") $r"; else echo "OTHER 0 $r"; fi`
	res, err := cl.Exec(ctx, id, cmd, 30)
	if err != nil {
		return probeResult{}, err
	}
	line := strings.TrimSpace(firstLine(res.Stdout))
	f := strings.SplitN(line, " ", 3)
	if len(f) == 0 || f[0] == "" {
		return probeResult{}, fmt.Errorf("无法检查路径：%s", tail(res.Stderr, 200))
	}
	if f[0] == "NONE" || len(f) < 3 {
		return probeResult{kind: "NONE"}, nil
	}
	n, _ := strconv.ParseInt(f[1], 10, 64)
	return probeResult{kind: f[0], size: n, real: f[2]}, nil
}

// exportRead 读取沙箱文件的全部字节；旧版 agent 会把 >64KB 的文件截断，此时按大小校验并退回分块读取。
func exportRead(ctx context.Context, cl *sandbox.Client, id, p string, size int64) ([]byte, error) {
	b, err := cl.ReadFile(ctx, id, p)
	if err == nil && int64(len(b)) == size {
		return b, nil
	}
	var out bytes.Buffer
	for i := int64(0); i*exportChunk < size; i++ {
		res, err := cl.Exec(ctx, id, fmt.Sprintf("dd if=%s bs=%d skip=%d count=1 2>/dev/null | base64 -w0", shq(p), exportChunk, i), 30)
		if err != nil {
			return nil, err
		}
		if res.ExitCode != 0 {
			return nil, fmt.Errorf("读取文件失败：%s", tail(res.Stderr, 200))
		}
		chunk, err := base64.StdEncoding.DecodeString(strings.TrimSpace(res.Stdout))
		if err != nil {
			return nil, errors.New("读取文件失败：分块数据损坏")
		}
		out.Write(chunk)
	}
	if int64(out.Len()) != size {
		return nil, fmt.Errorf("读取文件失败：读到 %d 字节，应为 %d 字节（文件可能正在被修改）", out.Len(), size)
	}
	return out.Bytes(), nil
}

// exportZipScript 在沙箱里把目录打包成 zip：不跟随符号链接、跳过凭据类文件、限制条目数与总大小。
const exportZipScript = `import json, os, re, stat, sys, zipfile
root, out, max_n, max_b = sys.argv[1], sys.argv[2], int(sys.argv[3]), int(sys.argv[4])
deny_dirs = {".ssh", ".gnupg", ".aws", ".azure", ".kube", ".docker", ".password-store", ".lunaris"}
deny_files = {".netrc", ".git-credentials", ".npmrc", ".pypirc", ".pgpass", ".bash_history", ".python_history", ".node_repl_history", "credentials", ".dockercfg"}
env_ok = {".env.example", ".env.sample", ".env.template", ".env.dist"}
deny_re = re.compile(r"^(\.env(\..+)?|id_(rsa|dsa|ecdsa|ed25519)(\.pub)?|askpass-.*\.sh|.*\.(pem|key|p12|pfx|keystore|jks))$")
def bad(n):
    return n not in env_ok and (n in deny_files or deny_re.match(n) is not None)
root = os.path.realpath(root)
run_dir = "/workspace/.run"
top = os.path.basename(root) or "workspace"
files, total, links, denied = [], 0, 0, 0
for dp, dns, fns in os.walk(root, followlinks=False):
    keep = []
    for d in sorted(dns):
        full = os.path.join(dp, d)
        if os.path.islink(full):
            links += 1
        elif d in deny_dirs or (d == "gh" and os.path.basename(dp) == ".config") or full == run_dir:
            denied += 1
        else:
            keep.append(d)
    dns[:] = keep
    for f in sorted(fns):
        full = os.path.join(dp, f)
        st = os.lstat(full)
        if stat.S_ISLNK(st.st_mode):
            links += 1
            continue
        if not stat.S_ISREG(st.st_mode) or full == out:
            continue
        if bad(f):
            denied += 1
            continue
        total += st.st_size
        files.append((full, os.path.join(top, os.path.relpath(full, root))))
        if len(files) > max_n:
            print(json.dumps({"error": "too_many", "entries": len(files)})); sys.exit(3)
        if total > max_b:
            print(json.dumps({"error": "too_large", "bytes": total})); sys.exit(3)
if not files:
    print(json.dumps({"error": "empty"})); sys.exit(3)
os.makedirs(os.path.dirname(out), exist_ok=True)
with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as z:
    for full, arc in files:
        z.write(full, arc)
print(json.dumps({"ok": True, "entries": len(files), "bytes": total, "zipBytes": os.path.getsize(out), "skippedLinks": links, "skippedDenied": denied}))
`

type zipStats struct {
	OK            bool   `json:"ok"`
	Error         string `json:"error"`
	Entries       int    `json:"entries"`
	Bytes         int64  `json:"bytes"`
	ZipBytes      int64  `json:"zipBytes"`
	SkippedLinks  int    `json:"skippedLinks"`
	SkippedDenied int    `json:"skippedDenied"`
}

// exportZipDir 在沙箱里打包目录并读回 zip 字节；临时 zip 无论成败都删除。
func exportZipDir(ctx context.Context, cl *sandbox.Client, id, dir string, limit int) ([]byte, zipStats, error) {
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tag := hex.EncodeToString(rnd[:])
	script := sandboxRoot + "/.run/lunaris-export-zip.py"
	out := sandboxRoot + "/.run/export-" + tag + ".zip"
	defer func() { _, _ = cl.Exec(context.WithoutCancel(ctx), id, "rm -f "+shq(out), 30) }()
	if err := cl.WriteFile(ctx, id, script, []byte(exportZipScript)); err != nil {
		return nil, zipStats{}, err
	}
	res, err := cl.Exec(ctx, id, fmt.Sprintf("python3 %s %s %s %d %d", shq(script), shq(dir), shq(out), exportDirMaxEntries, exportDirMaxRawBytes), 180)
	if err != nil {
		return nil, zipStats{}, err
	}
	var st zipStats
	_ = json.Unmarshal([]byte(strings.TrimSpace(firstLine(res.Stdout))), &st)
	switch {
	case st.Error == "too_many":
		return nil, st, fmt.Errorf("目录里的文件超过 %d 个，无法打包交付。请只导出需要的子目录，或先自行清理 / 打包后再导出", exportDirMaxEntries)
	case st.Error == "too_large":
		return nil, st, fmt.Errorf("目录打包前总大小超过 %s，无法交付。请只导出需要的子目录或文件", fmtMB(exportDirMaxRawBytes))
	case st.Error == "empty":
		return nil, st, errors.New("目录为空（或只含被跳过的符号链接 / 凭据类文件），没有可导出的文件")
	case res.TimedOut:
		return nil, st, errors.New("打包目录超时，请只导出需要的子目录")
	case !st.OK || res.ExitCode != 0:
		return nil, st, fmt.Errorf("打包目录失败（退出码 %d）：%s", res.ExitCode, tail(res.Stderr+res.Stdout, 300))
	}
	if st.ZipBytes > int64(limit) {
		return nil, st, tooLargeMsg("目录打包后的 zip ", st.ZipBytes, limit)
	}
	b, err := exportRead(ctx, cl, id, out, st.ZipBytes)
	return b, st, err
}

// artifactTypeFor 返回可内联为产物（<artifact>）的类型；不可预览时返回空。
func artifactTypeFor(name, mime string) string {
	switch ext := strings.ToLower(filepath.Ext(name)); {
	case ext == ".html" || ext == ".htm":
		return "html"
	case ext == ".svg":
		return "svg"
	case ext == ".md" || ext == ".markdown":
		return "markdown"
	case textExts[ext] || strings.HasPrefix(mime, "text/"):
		return "code"
	}
	return ""
}

var artifactIDRe = regexp.MustCompile(`[^a-z0-9-]+`)

func (s *Server) sandboxExportTool() serverTool {
	return serverTool{
		def: gateway.ToolDef{Name: "sandbox_export_file",
			Description: "把沙箱里生成的文件交付给用户：文件会作为附件出现在本条回复里，用户可直接下载（用户看不到沙箱文件系统，这是把成果交给用户的唯一方式）。" +
				"path 是相对当前工作目录的路径或 /workspace 内的绝对路径；传目录时会自动打包成 zip（无需自己运行 zip 命令）。" +
				"name 为可选的下载文件名；as=artifact 时，HTML / SVG / Markdown / 文本类文件还会同时作为可预览的产物展示。单个文件上限 20MB（套餐可能更低），超出时请先压缩或拆分。",
			Parameters: objSchema(map[string]any{
				"path": map[string]any{"type": "string", "description": "要导出的文件或目录"},
				"name": map[string]any{"type": "string", "description": "可选：下载文件名（目录导出会以 .zip 结尾）"},
				"as":   map[string]any{"type": "string", "enum": []string{"file", "artifact"}, "description": "file（默认）或 artifact"},
			}, "path")},
		run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
			var a struct{ Path, Name, As string }
			if json.Unmarshal(args, &a) != nil {
				return "", errors.New("参数无效")
			}
			if a.As != "" && a.As != "file" && a.As != "artifact" {
				return "", errors.New("as 只能是 file 或 artifact")
			}
			p, err := exportResolve(env, a.Path)
			if err != nil {
				return "", err
			}
			f, data, err := env.s.exportFromSandbox(ctx, env, p, a.Name)
			if err != nil {
				return "", err
			}
			msg := fmt.Sprintf("已把「%s」（%s）作为附件交付给用户，用户可在本条回复中直接下载。", f.Name, fmtMB(int64(f.Size)))
			if f.Kind == "folder" {
				msg = fmt.Sprintf("已把目录打包为「%s」（%s）并作为附件交付给用户，用户可在本条回复中直接下载。", f.Name, fmtMB(int64(f.Size)))
			}
			if a.As == "artifact" {
				typ := artifactTypeFor(f.Name, f.Mime)
				text := string(data)
				switch {
				case typ == "" || f.Kind == "folder" || !utf8.ValidString(text):
					msg += "该文件类型不能作为产物预览，已只作为附件交付。"
				case len([]rune(text)) > exportArtifactMax:
					msg += "文件内容过长，不能作为产物预览，已只作为附件交付。"
				case strings.Contains(text, "</artifact>") || strings.Contains(text, "<artifact"):
					msg += "文件内容包含 artifact 标签，不能作为产物预览，已只作为附件交付。"
				default:
					ident := strings.Trim(artifactIDRe.ReplaceAllString(strings.ToLower(strings.TrimSuffix(f.Name, filepath.Ext(f.Name))), "-"), "-")
					if ident == "" {
						ident = "export"
					}
					ident = "export-" + trunc(ident, 40)
					title := strings.NewReplacer(`"`, "'", "<", "", ">", "").Replace(f.Name)
					env.injectText = append(env.injectText, fmt.Sprintf("<artifact identifier=\"%s\" type=\"%s\" title=\"%s\">\n%s\n</artifact>", ident, typ, title, strings.Trim(text, "\n")))
					msg += "同时已作为可预览的产物展示给用户。"
				}
			}
			return msg + "回答时只需告诉用户文件已附在回复中（可提文件名），不要给出沙箱内部路径。", nil
		},
	}
}

// exportFromSandbox 读取沙箱里的文件或目录（打包为 zip），写入 files 表、推送 file.created，并记入本轮消息。
func (s *Server) exportFromSandbox(ctx context.Context, env *toolEnv, p, wantName string) (exportedFile, []byte, error) {
	id, cl, err := s.ensureSandbox(ctx, env.userID, env.orgID)
	if err != nil {
		return exportedFile{}, nil, err
	}
	pr, err := exportProbe(ctx, cl, id, p)
	if err != nil {
		return exportedFile{}, nil, err
	}
	switch pr.kind {
	case "NONE":
		return exportedFile{}, nil, errors.New("沙箱里没有这个文件或目录，请先确认文件已经生成（可用 sandbox_exec 运行 ls 查看）")
	case "OTHER":
		return exportedFile{}, nil, errors.New("只能导出普通文件或目录")
	}
	// 符号链接解析后的真实位置同样必须在工作区内且不命中黑名单
	real := path.Clean(pr.real)
	if real != sandboxRoot && !strings.HasPrefix(real, sandboxRoot+"/") {
		return exportedFile{}, nil, errors.New("该路径（或它指向的位置）不在沙箱工作区 /workspace 内，不能导出")
	}
	if exportDenied(real) {
		return exportedFile{}, nil, errors.New("出于安全考虑，不能导出凭据类文件（如 .ssh、.env、密钥文件）")
	}
	limit, g := s.exportLimit(ctx, env.userID, env.orgID)
	var data []byte
	kind := "file"
	base := path.Base(p)
	if p == sandboxRoot {
		base = "workspace"
	}
	name := exportName(wantName, base)
	if pr.kind == "DIR" {
		kind = "folder"
		if data, _, err = exportZipDir(ctx, cl, id, real, limit); err != nil {
			return exportedFile{}, nil, err
		}
		if !strings.EqualFold(filepath.Ext(name), ".zip") {
			name = exportName(name+".zip", "export.zip")
		}
	} else {
		if pr.size > int64(limit) {
			return exportedFile{}, nil, tooLargeMsg("文件", pr.size, limit)
		}
		if data, err = exportRead(ctx, cl, id, real, pr.size); err != nil {
			return exportedFile{}, nil, err
		}
	}
	if len(data) > limit {
		return exportedFile{}, nil, tooLargeMsg("文件", int64(len(data)), limit)
	}
	if g.planRow != nil && g.Limits.MaxStorageMB > 0 && s.storageBytes(ctx, env.userID, env.orgID)+int64(len(data)) > int64(g.Limits.MaxStorageMB)<<20 {
		return exportedFile{}, nil, fmt.Errorf("你的文件存储空间已满（套餐上限 %d MB），无法交付这个文件。请告诉用户先在文件管理中清理旧文件或升级套餐", g.Limits.MaxStorageMB)
	}
	mime := exportMime(name, data)
	if kind == "folder" {
		mime = "application/zip"
	}
	var fid string
	if err := s.DB.QueryRow(ctx,
		`INSERT INTO files (org_id,owner_id,name,mime,size,data,text_content) VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
		env.orgID, env.userID, name, mime, len(data), data, extractText(name, mime, data)).Scan(&fid); err != nil {
		return exportedFile{}, nil, errors.New("保存文件失败，请稍后重试")
	}
	f := exportedFile{ID: fid, Name: name, Mime: mime, Size: len(data), Kind: kind, URL: "/api/v1/files/" + fid}
	env.files = append(env.files, f)
	if env.emit != nil {
		env.emit("file.created", f)
	}
	return f, data, nil
}

// takeInjected 取出工具要求追加到回复正文里的内容（如 as=artifact 的产物块）。
func (e *toolEnv) takeInjected() string {
	if len(e.injectText) == 0 {
		return ""
	}
	t := strings.Join(e.injectText, "\n\n")
	e.injectText = nil
	return t
}

// sandboxDeliverGuide 是沙箱 / Code 云端会话的交付指引（系统提示）。
const sandboxDeliverGuide = "交付文件的规则：用户看不到沙箱的文件系统，也无法下载沙箱里的文件。需要把生成的文件（文档、表格、图片、压缩包、代码等）交给用户时，必须调用 sandbox_export_file：传文件路径即可；要交付整个目录时直接传目录，它会自动打包成 zip，不要自己运行 zip 命令打包。" +
	"不要只说“文件已保存在沙箱的某某目录”——那对用户没有用；回答里不要把沙箱内部的绝对路径（如 /workspace/...）当作交付说明，可以提文件名。" +
	"命令或代码执行失败（退出码不是 0）时，先阅读标准错误找出原因、修复后重试；在真正成功并导出之前，不要告诉用户已经完成或已生成文件。"

