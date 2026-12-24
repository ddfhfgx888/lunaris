package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// 服务端自动联网搜索：不依赖模型是否记得调用 web_search。
//  1. 预搜索：searchMode==on，或 auto 且用户消息命中 needsFreshInfo 时，第一次调用模型前先搜索一次，结果注入系统提示。
//  2. 补搜：模型回答里声称“我查了/根据搜索结果”却没有任何 web_search 调用时，回答结束后追加服务端核实的来源。

var (
	codeFenceRe  = regexp.MustCompile("(?s)```.*?(```|$)")
	inlineCodeRe = regexp.MustCompile("`[^`\n]*`")

	// 明确要求联网：不受“翻译/改写”等任务类型抑制。
	freshStrongRe = regexp.MustCompile(`联网|上网|搜一下|搜一搜|搜搜|查一下|查一查|查查|帮我查|帮我搜|(?i:\bsearch the web\b|\bsearch online\b|\blook (it |this |that )?up\b|\bgoogle it\b)`)
	// “搜索”二字太常见（搜索算法），只在没有改写/编程类任务意图时才算。
	freshSearchRe = regexp.MustCompile(`搜索`)
	// 算法 / 组件意义上的“搜索”不算
	searchNounRe = regexp.MustCompile(`(二分|线性|广度优先|深度优先|全文|模糊|哈希)搜索|搜索(算法|函数|框|栏|组件|引擎优化|树|功能|接口)`)
	// 需要实时信息的词：被纯改写/翻译/数学类任务抑制。
	freshWeakRe = regexp.MustCompile(`最新|今天|今日|现在|近期|最近|新闻|头条|热搜|实时|天气|股价|汇率|比分|发布了吗|(?i:\blatest\b|\btoday\b|\bnews\b|\bcurrent\b|\bright now\b|\bprice of\b)`)
	// 纯变换类任务：对原文改写、翻译、数学求解，内容里的时间词不代表要查实时信息。
	transformTaskRe = regexp.MustCompile(`翻译|译成|改写|润色|重写|改成|纠错|校对|重构|解方程|求导|证明|(?i:\btranslate\b|\brewrite\b|\brephrase\b|\bproofread\b|\bparaphrase\b|\brefactor\b|\bprove\b)`)
)

// needsFreshInfo 判断一条用户消息是否需要实时信息（宁可多搜不可漏，但纯代码 / 改写 / 翻译 / 数学类不命中）。
func needsFreshInfo(text string) bool {
	t := codeFenceRe.ReplaceAllString(text, " ")
	t = strings.TrimSpace(inlineCodeRe.ReplaceAllString(t, " "))
	if t == "" {
		return false
	}
	// 没有代码围栏但很长（多半是粘贴的代码或长文）：只看开头
	if r := []rune(t); len(r) > 1500 {
		t = string(r[:200])
	}
	if freshStrongRe.MatchString(t) {
		return true
	}
	t = searchNounRe.ReplaceAllString(t, " ")
	transform := transformTaskRe.MatchString(t)
	if transform {
		return false
	}
	return freshSearchRe.MatchString(t) || freshWeakRe.MatchString(t)
}

var queryPrefixRe = regexp.MustCompile(`^(请你|请|麻烦你|麻烦|拜托|帮我|帮忙|你|能不能|可以|可不可以)?(用|通过)?(联网|上网)?(搜索一下|搜索|搜一下|搜一搜|搜搜|查一下|查一查|查查|查询)?(一下)?[：:，,。\s]*`)

// searchQueryFrom 从用户消息提取搜索词：去掉围栏代码与“请联网查”这类套话，截断到 200 字。
func searchQueryFrom(text string) string {
	t := strings.TrimSpace(codeFenceRe.ReplaceAllString(text, " "))
	q := t
	for i := 0; i < 3; i++ {
		n := strings.TrimSpace(queryPrefixRe.ReplaceAllString(q, ""))
		if n == q {
			break
		}
		q = n
	}
	if len([]rune(q)) < 2 {
		q = t
	}
	q = strings.Join(strings.Fields(q), " ")
	if r := []rune(q); len(r) > 200 {
		q = string(r[:200])
	}
	return q
}

var claimSearchRe = regexp.MustCompile(`我(刚刚?|已经?|先|又|重新)?(联网|上网)?(查了|搜了|搜索了|查询了|检索了|查阅了|核实了)|我(刚刚?|已经?)?(联网|上网|通过联网)(搜索|查询|查)|根据(联网)?搜索结果|根据(我)?(的)?(联网)?(查询|搜索)|据网络|联网查询(显示|结果|得知)|经(联网)?(查询|搜索|核实)|(?i:i (just )?(searched|looked (it|this|that) up|checked online)|according to (my|the) (web )?search)`)

// claimsWebSearch 判断回答里是否声称自己联网查过。
func claimsWebSearch(answer string) bool { return claimSearchRe.MatchString(answer) }

// autoSearchResult 是一次服务端发起的 web_search。
type autoSearchResult struct {
	step    step
	cites   []citation
	context string // 给模型看的带编号结果文本
	state   string // ok | denied | failed | empty
}

// autoSearch 以与 web_search 工具完全相同的编号 / 计数 / 限额规则执行一次搜索（计入每次生成上限与每日限额）。
func (s *Server) autoSearch(ctx context.Context, env *toolEnv, id, query string) autoSearchResult {
	args, _ := json.Marshal(map[string]string{"query": query})
	st := step{ID: id, Name: "web_search", Args: args, Auto: true}
	before := len(env.citations)
	res, err := webSearchTool.run(ctx, env, args)
	switch {
	case env.searchDenied:
		return autoSearchResult{state: "denied", step: st}
	case err != nil:
		st.Error = safeErrText(err)
		return autoSearchResult{state: "failed", step: st}
	case len(env.citations) == before:
		st.Summary = "没有找到结果"
		return autoSearchResult{state: "empty", step: st}
	}
	st.Summary = fmt.Sprintf("找到 %d 条结果", len(env.citations)-before)
	return autoSearchResult{state: "ok", step: st, cites: append([]citation(nil), env.citations[before:]...), context: res}
}

// preSearchGuide 把预搜索结果交给模型。
func preSearchGuide(query, results string) string {
	return fmt.Sprintf("以下为服务端联网搜索结果（搜索词：%s），请据此回答并用 [编号] 标注来源；结果不足以回答时可再调用 web_search，不要编造来源。\n\n%s", query, strings.TrimSpace(results))
}

const preSearchFailedGuide = "服务端为本次问题先做了联网搜索，但搜索失败或没有找到结果。请如实告诉用户“联网搜索失败”，不要假装查过；可以再调用 web_search 重试一次，仍失败就基于已有知识回答并说明可能不是最新的。"

const unverifiedNote = "（注：未能联网核实）"

// supplementText 是补搜成功后追加到回答末尾的来源摘要。
func supplementText(cites []citation) string {
	var sb strings.Builder
	sb.WriteString("\n\n补充：我刚刚为你联网核实了：")
	for _, c := range cites {
		fmt.Fprintf(&sb, "\n[%d] %s", c.N, trunc(c.Title, 60))
		if sn := strings.TrimSpace(c.Snippet); sn != "" {
			fmt.Fprintf(&sb, "：%s", trunc(sn, 100))
		}
	}
	return sb.String()
}
