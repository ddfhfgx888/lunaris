package httpapi

import (
	"context"
	"errors"
)

// 团队可见的对话里，两个人可能几乎同时发言。
// 新消息接在哪条后面、以及把“当前位置”移到新消息，必须在同一个事务里锁住对话完成；
// 否则两条消息会接在同一条后面，变成两个版本，其中一条被藏起来。

var errBadParent = errors.New("父消息无效")

// addTurn 写入一轮：用户消息和正在生成的回答，并把对话的当前位置指向这条回答。
// follow=true 时接在对话此刻的最后一条后面；否则接在 parent 后面（编辑产生的分支，nil 为从头开始）。
func (s *Server) addTurn(ctx context.Context, chatID, uid string, parent *string, follow bool, userContent, asstContent []byte, model string) (userMsgID, asstID string, err error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var leaf *string
	if err = tx.QueryRow(ctx, `SELECT current_leaf_id::text FROM chats WHERE id=$1 FOR UPDATE`, chatID).Scan(&leaf); err != nil {
		return "", "", err
	}
	if follow {
		parent = leaf
	}
	// 父消息必须属于本对话，否则可以借它把别的对话内容带进上下文
	if parent != nil {
		var ok bool
		if tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id::text=lower($1) AND chat_id=$2)`, *parent, chatID).Scan(&ok) != nil || !ok {
			return "", "", errBadParent
		}
	}
	if err = tx.QueryRow(ctx, `INSERT INTO messages (chat_id,parent_id,role,content,author_id) VALUES ($1,$2,'user',$3,$4) RETURNING id`,
		chatID, parent, userContent, uid).Scan(&userMsgID); err != nil {
		return "", "", err
	}
	if err = tx.QueryRow(ctx, `INSERT INTO messages (chat_id,parent_id,role,content,model_slug,status,gen_instance) VALUES ($1,$2,'assistant',$3,$4,'streaming',$5) RETURNING id`,
		chatID, userMsgID, asstContent, model, s.instanceID).Scan(&asstID); err != nil {
		return "", "", err
	}
	if _, err = tx.Exec(ctx, `UPDATE chats SET current_leaf_id=$2, updated_at=now() WHERE id=$1`, chatID, asstID); err != nil {
		return "", "", err
	}
	return userMsgID, asstID, tx.Commit(ctx)
}

// addReply 为已有的用户消息再写一条正在生成的回答（重新生成），并把对话的当前位置指向它。
func (s *Server) addReply(ctx context.Context, chatID, userMsgID string, asstContent []byte, model string) (asstID string, err error) {
	err = s.DB.QueryRow(ctx,
		`INSERT INTO messages (chat_id,parent_id,role,content,model_slug,status,gen_instance) VALUES ($1,$2,'assistant',$3,$4,'streaming',$5) RETURNING id`, chatID, userMsgID, asstContent, model, s.instanceID).Scan(&asstID)
	if err == nil {
		_, err = s.DB.Exec(ctx, `UPDATE chats SET current_leaf_id=$2, updated_at=now() WHERE id=$1`, chatID, asstID)
	}
	return asstID, err
}

// finishTurn 一轮结束：补上标题。当前位置在开始时已经指向这条回答，这里不再移动 ——
// 生成期间别人可能又发了消息，移回来会把那条消息藏起来。生成期间改过的标题也不覆盖。
func (s *Server) finishTurn(ctx context.Context, chatID, title string) {
	_, _ = s.DB.Exec(ctx, `UPDATE chats SET title=CASE WHEN title='' THEN $2 ELSE title END, updated_at=now() WHERE id=$1`, chatID, title)
}
