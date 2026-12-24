package httpapi

import "context"

// 联网搜索的三态：auto 由模型自行判断，on 回答前先搜索，off 不提供搜索工具。
const (
	searchAuto = "auto"
	searchOn   = "on"
	searchOff  = "off"
)

// searchMaxPerGen 是一次生成（研究模式除外）最多可调用 web_search 的次数，防止模型循环搜索。
const searchMaxPerGen = 5

const searchAutoGuide = "你可以使用 web_search 联网搜索。涉及最新事件、价格、版本、天气、新闻、近期发生的事或你不确定的事实时，先调用 web_search 再回答；用户明确要求“联网”“搜索”“查一下”“最新”“今天/现在/近期”之类的内容时，必须调用 web_search，不要凭记忆回答。闲聊、写代码、改写润色、数学推理、翻译等不需要最新信息的问题不要搜索。"

const searchUnavailableGuide = "你当前无法联网搜索（套餐不包含联网搜索，或管理员尚未配置搜索服务），也无法获取实时信息。如果用户要求联网、查最新消息或实时数据，请先明确告知“联网搜索暂未开启”，可以建议用户联系管理员；若用户给了网页链接可以用 web_fetch 读取；其余内容照常回答，并说明可能不是最新的。"

const searchOnGuide = "用户已开启联网搜索：回答前请先调用 web_search 搜索并核实相关信息，再基于搜索结果作答。"

const searchQuotaMsg = "今天的联网搜索次数已用完，请不要再调用 web_search，改为凭已有知识回答，并告诉用户这些信息可能不是最新的。"

func validSearchMode(m string) bool { return m == searchAuto || m == searchOn || m == searchOff }

// userSearchMode 读取用户偏好 searchMode，缺省或无效时为 auto。
func (s *Server) userSearchMode(ctx context.Context, uid string) string {
	var m *string
	_ = s.DB.QueryRow(ctx, `SELECT preferences->>'searchMode' FROM users WHERE id=$1`, uid).Scan(&m)
	if m != nil && validSearchMode(*m) {
		return *m
	}
	return searchAuto
}

// resolveSearchMode 决定本次生成的搜索模式：请求里的 search 优先；
// 旧客户端只传 tools:["web_search"] 等同 on；都没有时（implicitOK）用用户偏好，否则不提供。
func (s *Server) resolveSearchMode(ctx context.Context, in sendReq, uid string, implicitOK bool) string {
	if validSearchMode(in.Search) {
		return in.Search
	}
	for _, t := range in.Tools {
		if t == "web_search" {
			return searchOn
		}
	}
	if implicitOK {
		return s.userSearchMode(ctx, uid)
	}
	return searchOff
}

// countSearchesToday：今天（UTC）的联网搜索调用次数。
func (s *Server) countSearchesToday(ctx context.Context, uid, orgID string) (n int) {
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM search_calls x WHERE user_id=$1 AND created_at >= `+todayStartSQL+spaceSQL, uid, nullIfEmpty(orgID)).Scan(&n)
	return
}
