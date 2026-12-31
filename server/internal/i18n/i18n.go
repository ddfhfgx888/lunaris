// Package i18n 把返回给人看的提示翻成英文。
//
// 代码里的提示仍然写中文，en.json 以中文原文为键；请求的 Accept-Language 首选不是中文时
// 按这张表翻译，查不到就原样返回。带 %s / %d 的文案按模板匹配。发给模型的提示词不经过这里。
package i18n

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

//go:embed en.json
var enJSON []byte

var (
	en       map[string]string
	patterns []pattern
	prefixes []string // 以冒号等结尾、后面会拼接内容的文案，长的在前
)

type pattern struct {
	re      *regexp.Regexp
	en      string
	literal int
}

var verb = regexp.MustCompile(`%[-+#0-9.]*[a-zA-Z]`)

func init() {
	if err := json.Unmarshal(enJSON, &en); err != nil {
		panic("i18n: en.json: " + err.Error())
	}
	for zh, e := range en {
		if strings.HasSuffix(zh, "：") || strings.HasSuffix(zh, "（") || strings.HasSuffix(zh, ": ") {
			prefixes = append(prefixes, zh)
		}
		locs := verb.FindAllStringIndex(zh, -1)
		if len(locs) == 0 {
			continue
		}
		var re strings.Builder
		re.WriteString(`(?s)^`)
		at, literal := 0, 0
		for _, l := range locs {
			literal += l[0] - at
			re.WriteString(regexp.QuoteMeta(zh[at:l[0]]))
			re.WriteString(`(.*?)`)
			at = l[1]
		}
		literal += len(zh) - at
		re.WriteString(regexp.QuoteMeta(zh[at:]))
		re.WriteString(`$`)
		if literal < 6 { // 几乎只有占位符的模板会误匹配
			continue
		}
		patterns = append(patterns, pattern{regexp.MustCompile(re.String()), e, literal})
	}
	sort.Slice(patterns, func(i, j int) bool { return patterns[i].literal > patterns[j].literal })
	sort.Slice(prefixes, func(i, j int) bool { return len(prefixes[i]) > len(prefixes[j]) })
}

// header 记录本次响应用的语言；只在英文时写入。
const header = "Content-Language"

// Middleware 按 Accept-Language 决定本次响应的语言。没带这个头的调用方保持原样。
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if PrefersEnglish(r.Header.Get("Accept-Language")) {
			w.Header().Set(header, "en")
		}
		next.ServeHTTP(w, r)
	})
}

// PrefersEnglish：按 RFC 9110 解析 Accept-Language 的 q 权重，最高权重且 q>0 的有效语言不是中文时返回 true。
func PrefersEnglish(acceptLanguage string) bool {
	if strings.TrimSpace(acceptLanguage) == "" {
		return false
	}
	bestTag := ""
	bestQ := -1.0
	for _, part := range strings.Split(acceptLanguage, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		tag, params, _ := strings.Cut(part, ";")
		tag = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(tag, "_", "-")))
		if tag == "" || tag == "*" {
			continue
		}
		q := 1.0
		for _, p := range strings.Split(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					q = parsed
				}
			}
		}
		if q <= 0 {
			continue
		}
		if q > bestQ {
			bestQ = q
			bestTag = tag
		}
	}
	return bestTag != "" && !strings.HasPrefix(bestTag, "zh")
}

// English 报告中间件是否为这次响应选了英文。
func English(w http.ResponseWriter) bool { return w.Header().Get(header) == "en" }

// For 按响应语言翻译。
func For(w http.ResponseWriter, msg string) string {
	if !English(w) {
		return msg
	}
	return Translate(msg)
}

func hasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// Translate 返回英文文案；不认识的内容原样返回。
func Translate(msg string) string { return translate(msg, 0) }

func translate(msg string, depth int) string {
	if depth > 4 || !hasHan(msg) {
		return msg
	}
	if e, ok := en[msg]; ok {
		return e
	}
	for _, p := range patterns {
		m := p.re.FindStringSubmatch(msg)
		if m == nil {
			continue
		}
		i := 0
		return verb.ReplaceAllStringFunc(p.en, func(string) string {
			i++
			if i < len(m) {
				return translate(m[i], depth+1)
			}
			return ""
		})
	}
	for _, p := range prefixes {
		if rest, ok := strings.CutPrefix(msg, p); ok {
			return en[p] + translate(rest, depth+1)
		}
	}
	return msg
}

// TranslateTitle 翻译代码生成的标题，例如“%s %d 席”。只认完整文案或模板，填进去的内容（管理员起的套餐名等）原样保留。
func TranslateTitle(msg string) string {
	if !hasHan(msg) {
		return msg
	}
	if e, ok := en[msg]; ok {
		return e
	}
	for _, p := range patterns {
		if m := p.re.FindStringSubmatch(msg); m != nil {
			i := 0
			return verb.ReplaceAllStringFunc(p.en, func(string) string {
				if i++; i < len(m) {
					return m[i]
				}
				return ""
			})
		}
	}
	return msg
}
