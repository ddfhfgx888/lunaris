package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
)

// Code 会话的 Git 操作：凭据保存在 user_git_credentials，令牌只在推送时通过一次性 GIT_ASKPASS 脚本传入沙箱。

type gitCred struct {
	Username, Token, Name, Email string
}

var (
	gitUserRe  = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,100}$`)
	gitTokenRe = regexp.MustCompile(`^[\x21-\x7e]{1,500}$`) // 可见 ASCII，无空白
	gitEmailRe = regexp.MustCompile(`^[^\s@<>'"` + "`" + `;&|$\\]+@[^\s@<>'"` + "`" + `;&|$\\]+$`)
)

const (
	maxCommitMsg = 1000
	maxGitDiff   = 50000
)

// gitAskpass 是一次性的凭据脚本：只有 git 询问登记仓库所在主机时才给出令牌。
func gitAskpass(host string, cred *gitCred) []byte {
	return []byte("#!/bin/sh\ncase \"$1\" in\n*\"'https://" + host + "'\"*|*\"@" + host + "'\"*) ;;\n*) exit 1 ;;\nesac\n" +
		"case \"$1\" in\nUsername*) printf '%s\\n' " + shq(cred.Username) + " ;;\n*) printf '%s\\n' " + shq(cred.Token) + " ;;\nesac\n")
}

// gitPushCmd 把当前提交推送到登记的仓库地址。
// 会话目录里的 .git/config、钩子和 ~/.gitconfig 都可能被模型或仓库内容改过（改写地址、代理、凭据助手、关闭证书校验），
// 所以在一个临时的空仓库里推送，只借用会话仓库的对象，不读它的配置。
func gitPushCmd(repo, branch, askpass string) string {
	b := `$(git symbolic-ref --short -q HEAD)`
	if branch != "" {
		b = shq(branch)
	}
	return `d=$(cd "$(git rev-parse --git-common-dir)" && pwd -P) && c=$(git rev-parse --verify -q 'HEAD^{commit}') && b=` + b +
		` && t=$(mktemp -d /workspace/.run/push-XXXXXX) && ( trap 'rm -rf "$t"' EXIT; export HOME="$t" XDG_CONFIG_HOME="$t" GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0; ` +
		`git init -q --bare "$t/r" && { [ ! -f "$d/shallow" ] || cp "$d/shallow" "$t/r/shallow"; } && ` +
		`GIT_ALTERNATE_OBJECT_DIRECTORIES="$d/objects" GIT_ASKPASS=` + shq(askpass) + ` git --git-dir="$t/r" -c core.hooksPath=/dev/null push -- ` + shq(repo) + ` "$c:refs/heads/$b" ) && ` +
		`git update-ref "refs/remotes/origin/$b" "$c"`
}

func (s *Server) loadGitCred(ctx context.Context, uid string) (*gitCred, bool) {
	var enc []byte
	var c gitCred
	if s.DB.QueryRow(ctx, `SELECT username, token_enc, name, email FROM user_git_credentials WHERE user_id=$1`, uid).Scan(&c.Username, &enc, &c.Name, &c.Email) != nil {
		return nil, false
	}
	tok, err := s.Vault.Open(enc)
	if err != nil {
		return nil, false
	}
	c.Token = tok
	return &c, true
}

func (s *Server) getGit(w http.ResponseWriter, r *http.Request) {
	var u, n, e string
	if s.DB.QueryRow(r.Context(), `SELECT username, name, email FROM user_git_credentials WHERE user_id=$1`, claimsOf(r).UserID).Scan(&u, &n, &e) != nil {
		writeJSON(w, http.StatusOK, map[string]any{"configured": false, "username": "", "name": "", "email": ""})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"configured": true, "username": u, "name": n, "email": e})
}

func (s *Server) putGit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string  `json:"username"`
		Token    *string `json:"token"` // 省略表示沿用已保存的令牌
		Name     string  `json:"name"`
		Email    string  `json:"email"`
	}
	if !decode(w, r, &in) {
		return
	}
	uid := claimsOf(r).UserID
	in.Username, in.Name, in.Email = strings.TrimSpace(in.Username), strings.TrimSpace(in.Name), strings.TrimSpace(in.Email)
	if !gitUserRe.MatchString(in.Username) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "username 只允许字母、数字和 . _ @ + -（最长 100 字符）")
		return
	}
	if in.Name == "" || len([]rune(in.Name)) > 100 || strings.ContainsAny(in.Name, "\r\n\x00") {
		writeErr(w, http.StatusBadRequest, "request.invalid", "name 必填，最长 100 字符，不能换行")
		return
	}
	if len(in.Email) > 200 || !gitEmailRe.MatchString(in.Email) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "email 格式不正确")
		return
	}
	var enc []byte
	if in.Token != nil {
		if !gitTokenRe.MatchString(*in.Token) {
			writeErr(w, http.StatusBadRequest, "request.invalid", "token 必填，只允许可见 ASCII 字符（最长 500）")
			return
		}
		enc = s.Vault.Seal(*in.Token)
	} else if s.DB.QueryRow(r.Context(), `SELECT token_enc FROM user_git_credentials WHERE user_id=$1`, uid).Scan(&enc) != nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "首次保存必须提供 token")
		return
	}
	if _, err := s.DB.Exec(r.Context(),
		`INSERT INTO user_git_credentials (user_id,username,token_enc,name,email) VALUES ($1,$2,$3,$4,$5)
		 ON CONFLICT (user_id) DO UPDATE SET username=$2, token_enc=$3, name=$4, email=$5, updated_at=now()`,
		uid, in.Username, enc, in.Name, in.Email); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "git_credential.save", "user", uid, map[string]any{"username": in.Username}) // 不记录令牌
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteGit(w http.ResponseWriter, r *http.Request) {
	uid := claimsOf(r).UserID
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM user_git_credentials WHERE user_id=$1`, uid)
	s.audit(r, "git_credential.delete", "user", uid, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) chatGit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action  string `json:"action"`
		Message string `json:"message"`
		Branch  string `json:"branch"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx, c, chatID := r.Context(), claimsOf(r), chi.URLParam(r, "id")
	var mode string
	var raw []byte
	if s.DB.QueryRow(ctx, `SELECT mode, code FROM chats WHERE id=$1 AND user_id=$2`, chatID, c.UserID).Scan(&mode, &raw) != nil {
		writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
		return
	}
	cs := loadCode(raw)
	if mode != "code" || cs == nil || cs.Environment != "cloud" || cs.Dir == "" {
		writeErr(w, http.StatusBadRequest, "code.not_cloud", "只有云端 Code 会话支持 Git 操作")
		return
	}
	in.Branch = strings.TrimSpace(in.Branch)
	if in.Branch != "" && (!branchRe.MatchString(in.Branch) || strings.HasPrefix(in.Branch, "-")) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "branch 只允许字母、数字和 . _ / -（最长 100 字符，不能以 - 开头）")
		return
	}
	var cred *gitCred
	if in.Action == "commit" || in.Action == "push" {
		var ok bool
		if cred, ok = s.loadGitCred(ctx, c.UserID); !ok {
			writeErr(w, http.StatusBadRequest, "code.git_not_configured", "尚未配置 Git 凭据，请先在设置里保存（PUT /me/git）")
			return
		}
	}
	var cmd, cleanup string
	var script []byte
	switch in.Action {
	case "status":
		cmd = "git status --porcelain"
	case "diff":
		cmd = "git diff HEAD"
	case "commit":
		msg := strings.TrimSpace(in.Message)
		if msg == "" || len([]rune(msg)) > maxCommitMsg || strings.ContainsRune(msg, 0) {
			writeErr(w, http.StatusBadRequest, "request.invalid", "message 必填，最长 1000 字符")
			return
		}
		cmd = "git add -A && git -c user.name=" + shq(cred.Name) + " -c user.email=" + shq(cred.Email) + " commit -m " + shq(msg)
	case "push":
		host := ""
		if u, err := url.Parse(cs.Repo); err == nil {
			host = u.Host
		}
		if host == "" {
			writeErr(w, http.StatusBadRequest, "code.git_no_repo", "这个会话创建时没有填写仓库地址，不能推送。请用仓库地址新建会话")
			return
		}
		var rnd [8]byte
		_, _ = rand.Read(rnd[:])
		askpass := "/workspace/.run/askpass-" + hex.EncodeToString(rnd[:]) + ".sh"
		script = gitAskpass(host, cred)
		cmd = "chmod 700 " + shq(askpass) + " && " + gitPushCmd(cs.Repo, in.Branch, askpass)
		cleanup = askpass
	default:
		writeErr(w, http.StatusBadRequest, "request.invalid", "action 只能是 status、diff、commit 或 push")
		return
	}
	if !s.sandboxAvailable(ctx, c.UserID, c.OrgID) {
		writeErr(w, http.StatusServiceUnavailable, "code.sandbox_unavailable", "云端沙箱当前不可用")
		return
	}
	id, cl, err := s.ensureSandbox(ctx, c.UserID, c.OrgID)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "code.sandbox_unavailable", "云端沙箱当前不可用")
		return
	}
	if cleanup != "" {
		if err := cl.WriteFile(ctx, id, cleanup, script); err != nil {
			writeErr(w, http.StatusServiceUnavailable, "code.sandbox_unavailable", "云端沙箱当前不可用")
			return
		}
		// 无论成败都删除一次性脚本
		cmd = "{ " + cmd + "; }; rc=$?; rm -f " + shq(cleanup) + "; exit $rc"
	}
	res, err := cl.Exec(ctx, id, "cd "+shq(cs.Dir)+" && "+cmd, 120)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "code.sandbox_unavailable", "云端沙箱当前不可用")
		return
	}
	out := res.Stdout
	if strings.TrimSpace(res.Stderr) != "" {
		out += res.Stderr
	}
	if cred != nil && cred.Token != "" { // 输出里不能带令牌
		out = strings.ReplaceAll(out, cred.Token, "***")
	}
	max := 20000
	if in.Action == "diff" {
		max = maxGitDiff
	}
	truncated := len([]rune(out)) > max
	if truncated {
		out = string([]rune(out)[:max])
	}
	if in.Action == "commit" || in.Action == "push" {
		d := map[string]any{"action": in.Action, "branch": in.Branch, "ok": res.ExitCode == 0}
		if in.Action == "commit" {
			d["messageLen"] = len([]rune(in.Message))
		}
		s.audit(r, "code_session.git", "chat", chatID, d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"action": in.Action, "ok": res.ExitCode == 0 && !res.TimedOut, "exitCode": res.ExitCode, "output": out, "truncated": truncated})
}
