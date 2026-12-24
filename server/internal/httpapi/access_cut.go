package httpapi

import (
	"context"
	"errors"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// 账号停用、强制下线、重置密码之后立即生效：旧访问令牌、已连上的 WebSocket、正在进行的请求与生成都要断开。
// 访问令牌里的角色只是签发时的快照，每次请求都以数据库为准（见 requireAuth）。

// accountState 是鉴权时要看的账号现状。
type accountState struct {
	TokenVersion       int
	MustChangePassword bool
	Status, Role       string
	Found              bool
}

// accepts 报告版本为 tv 的访问令牌是否仍然有效。
func (a accountState) accepts(tv int) bool {
	return a.Found && a.Status == "active" && a.TokenVersion == tv
}

func (s *Server) accountState(ctx context.Context, userID string) (a accountState, err error) {
	err = s.DB.QueryRow(ctx, `SELECT token_version, must_change_password, status, platform_role FROM users WHERE id=$1`, userID).
		Scan(&a.TokenVersion, &a.MustChangePassword, &a.Status, &a.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return accountState{}, nil
	}
	a.Found = err == nil
	return a, err
}

// liveWork 记录每个用户正在进行的请求与后台生成，停用账号时一起取消。
type liveWork struct {
	mu sync.Mutex
	m  map[string]map[*context.CancelFunc]struct{}
}

// track 返回可被 cut 取消的 ctx；结束时必须调用 done。
// 先登记、再查账号状态：停用操作先提交、再 cut，两边不会都错过。
func (l *liveWork) track(ctx context.Context, userID string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	key := &cancel
	l.mu.Lock()
	if l.m == nil {
		l.m = map[string]map[*context.CancelFunc]struct{}{}
	}
	if l.m[userID] == nil {
		l.m[userID] = map[*context.CancelFunc]struct{}{}
	}
	l.m[userID][key] = struct{}{}
	l.mu.Unlock()
	return ctx, func() {
		cancel()
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.m[userID], key)
		if len(l.m[userID]) == 0 {
			delete(l.m, userID)
		}
	}
}

func (l *liveWork) cut(userID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for c := range l.m[userID] {
		(*c)()
	}
}

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// revokeLogins 让该用户的所有登录失效：访问令牌（版本 +1）、刷新令牌、代理令牌。返回撤销的会话数。
func revokeLogins(ctx context.Context, q execer, userID string) (int64, error) {
	if _, err := q.Exec(ctx, `UPDATE users SET token_version=token_version+1 WHERE id=$1`, userID); err != nil {
		return 0, err
	}
	if _, err := q.Exec(ctx, `UPDATE agent_tokens SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, userID); err != nil {
		return 0, err
	}
	tag, err := q.Exec(ctx, `UPDATE user_sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, userID)
	return tag.RowsAffected(), err
}

// revokeKeys 撤销该用户的全部 API Key。邮箱找回、管理员 / 客服重置密码时调用：账号可能已被别人用过，留下的 Key 会让对方继续使用。
func revokeKeys(ctx context.Context, q execer, userID string) (int64, error) {
	tag, err := q.Exec(ctx, `UPDATE api_keys SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, userID)
	return tag.RowsAffected(), err
}

// cutUser 断开该用户正在进行的一切；在撤销已提交之后调用。
func (s *Server) cutUser(userID, msg string) {
	s.live.cut(userID)
	for _, c := range s.hub.list(userID) {
		go c.fail("auth.invalid_token", msg) // 关闭握手可能要等对方，不拖住管理员的请求
	}
}
