package httpapi

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
)

// 模型预设库：按“上游模型名”的正则匹配，给出上下文长度、最大输出、能力、思考档位等建议值。
//
// 数据放在 presets/*.json（由 scripts/gen-presets 从公开的事实数据整理生成，见 presets/README.md），用 go:embed 嵌入；
// 管理员可以“一键更新”，把联网取得的上下文 / 最大输出 / 能力事实存成覆盖层（settings.model_presets_overlay），见 model_presets_refresh.go。
// 匹配规则：模型名先规整（去厂商前缀、:tag 后缀，转小写），再按 优先级（大的先）→ 文件顺序 → 文件内书写顺序 取第一个命中的规则。

//go:embed presets/*.json
var presetFS embed.FS

type modelPreset struct {
	ID                 string        `json:"id"`
	Family             string        `json:"family"`
	Vendor             string        `json:"vendor"`
	Priority           int           `json:"priority"`
	Patterns           []string      `json:"patterns"`
	Kind               string        `json:"kind"` // chat | embedding | rerank | image_gen | video_gen | tts | transcription | realtime | moderation
	ContextWindow      int           `json:"contextWindow"`
	MaxOutput          int           `json:"maxOutput"`
	Capabilities       []string      `json:"capabilities"`
	InputModalities    []string      `json:"inputModalities"`
	Reasoning          *reasoningCfg `json:"reasoning"`
	ThinkingVisibility string        `json:"thinkingVisibility"`
	SupportsStreaming  *bool         `json:"supportsStreaming"`
	TemperatureMin     *float64      `json:"temperatureMin"`
	TemperatureMax     *float64      `json:"temperatureMax"`
	TopPMin            *float64      `json:"topPMin"`
	TopPMax            *float64      `json:"topPMax"`
	Notes              string        `json:"notes"`
	DefaultEnabled     *bool         `json:"defaultEnabled"`
	Source             []string      `json:"source"`
	UpdatedAt          string        `json:"updatedAt"`
	PriceUSD           *priceUSD     `json:"priceUsd"` // 参考单价（美元 / 百万 tokens），没有数据就不填
	Media              *mediaCfg     `json:"media"`    // 图片 / 视频规则的媒体配置；规则里没写时按模型名推断

	res           []*regexp.Regexp
	mediaInferred bool // Media 是推断出来的（匹配具体模型名时会按该名称重新推断）
	order         int
	overlay       bool // 结果经过覆盖层修正 / 补全
}

// presetKinds 是规则里 kind 的合法取值。
var presetKinds = []string{"chat", "embedding", "rerank", "image_gen", "video_gen", "tts", "transcription", "realtime", "moderation"}

// nonChatCapabilities 是只出现在非聊天模型上的能力（出现在 models.capabilities 里时，该模型不进入对话模型列表）。
var nonChatCapabilities = []string{"transcription", "tts", "embedding", "rerank", "image_gen", "video_gen", "realtime", "moderation"}

// nonChatCapsSQL 与 nonChatCapabilities 对应，用在 SQL 里排除非聊天模型。
const nonChatCapsSQL = `ARRAY['transcription','tts','embedding','rerank','image_gen','video_gen','realtime','moderation']`

func (p *modelPreset) kind() string {
	if p.Kind == "" {
		return "chat"
	}
	return p.Kind
}

// enabledByDefault：导入时是否默认启用。嵌入、重排、绘图、视频、实时语音、审核类默认不启用；语音听写 / 朗读按聊天一样启用。
func (p *modelPreset) enabledByDefault() bool {
	if p.DefaultEnabled != nil {
		return *p.DefaultEnabled
	}
	switch p.kind() {
	case "chat", "tts", "transcription":
		return true
	}
	return false
}

func (p *modelPreset) streaming() bool { return p.SupportsStreaming == nil || *p.SupportsStreaming }

func (p *modelPreset) visibility() string {
	if p.ThinkingVisibility == "" {
		return "none"
	}
	return p.ThinkingVisibility
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ---------- 加载 ----------

type presetMeta struct {
	Version     int    `json:"version"`
	GeneratedAt string `json:"generatedAt"`
	Description string `json:"description"`
	Sources     []struct {
		Name    string `json:"name"`
		Note    string `json:"note"`
		License string `json:"license"`
	} `json:"sources"`
}

type presetFile struct {
	Vendor string         `json:"vendor"`
	Label  string         `json:"label"`
	Rules  []*modelPreset `json:"rules"`
}

type presetLibrary struct {
	rules   []*modelPreset // 已按匹配顺序排好
	meta    presetMeta
	vendors []presetVendorInfo
}

type presetVendorInfo struct {
	Vendor string `json:"vendor"`
	Label  string `json:"label"`
	Rules  int    `json:"rules"`
}

// loadPresetLibrary 读取并校验一个目录下的 *.json（_meta.json 是元数据）。出错说明数据文件本身有问题。
func loadPresetLibrary(fsys fs.FS, dir string) (*presetLibrary, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	lib := &presetLibrary{}
	seen := map[string]string{}
	order := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := fs.ReadFile(fsys, dir+"/"+e.Name())
		if err != nil {
			return nil, err
		}
		if e.Name() == "_meta.json" {
			if err := json.Unmarshal(b, &lib.meta); err != nil {
				return nil, fmt.Errorf("%s: %w", e.Name(), err)
			}
			continue
		}
		var f presetFile
		if err := json.Unmarshal(b, &f); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		for _, r := range f.Rules {
			if err := r.prepare(); err != nil {
				return nil, fmt.Errorf("%s 规则 %q: %w", e.Name(), r.ID, err)
			}
			if prev, dup := seen[r.ID]; dup {
				return nil, fmt.Errorf("%s 规则 id %q 与 %s 重复", e.Name(), r.ID, prev)
			}
			seen[r.ID] = e.Name()
			if r.Vendor == "" {
				r.Vendor = f.Vendor
			}
			r.order = order
			order++
			lib.rules = append(lib.rules, r)
		}
		lib.vendors = append(lib.vendors, presetVendorInfo{Vendor: f.Vendor, Label: f.Label, Rules: len(f.Rules)})
	}
	sort.SliceStable(lib.rules, func(i, j int) bool {
		if lib.rules[i].Priority != lib.rules[j].Priority {
			return lib.rules[i].Priority > lib.rules[j].Priority
		}
		return lib.rules[i].order < lib.rules[j].order
	})
	return lib, nil
}

var presetCaps = []string{"vision", "tools", "reasoning", "web_search", "transcription", "tts", "embedding", "rerank", "image_gen", "video_gen", "realtime", "moderation"}

// prepare 校验必填字段并编译正则（大小写不敏感）。
func (p *modelPreset) prepare() error {
	if p.ID == "" || p.Family == "" {
		return fmt.Errorf("缺少 id 或 family")
	}
	if len(p.Patterns) == 0 {
		return fmt.Errorf("缺少匹配正则")
	}
	for _, s := range p.Patterns {
		re, err := regexp.Compile(`(?i)` + s)
		if err != nil {
			return fmt.Errorf("正则 %q 无效: %w", s, err)
		}
		p.res = append(p.res, re)
	}
	if p.Kind == "" {
		p.Kind = "chat"
	}
	if !slices.Contains(presetKinds, p.Kind) {
		return fmt.Errorf("kind %q 不合法", p.Kind)
	}
	for _, c := range p.Capabilities {
		if !slices.Contains(presetCaps, c) {
			return fmt.Errorf("能力 %q 不合法", c)
		}
	}
	for _, m := range p.InputModalities {
		if !slices.Contains(validModalities, m) {
			return fmt.Errorf("输入模态 %q 不合法", m)
		}
	}
	if p.ThinkingVisibility != "" && !slices.Contains(validVisibility, p.ThinkingVisibility) {
		return fmt.Errorf("thinkingVisibility %q 不合法", p.ThinkingVisibility)
	}
	if p.ContextWindow < 0 || p.MaxOutput < 0 {
		return fmt.Errorf("contextWindow / maxOutput 不能为负")
	}
	if p.Kind == "image_gen" || p.Kind == "video_gen" {
		if p.Media == nil {
			p.Media, p.mediaInferred = inferMedia(p.Kind, p.ID, false), true
		} else if err := p.Media.validate(); err != nil {
			return err
		}
	} else {
		p.Media = nil
	}
	if p.Reasoning != nil {
		if p.Reasoning.Levels == nil {
			p.Reasoning.Levels = []reasoningLevel{}
		}
		if err := p.Reasoning.validate(); err != nil {
			return fmt.Errorf("reasoning: %w", err)
		}
	}
	return nil
}

var (
	embeddedLibOnce sync.Once
	embeddedLib     *presetLibrary
)

// builtinPresets 返回嵌入的预设库（只加载一次）。数据文件是生成并经测试校验的，加载失败只会记录日志并退化成空库。
func builtinPresets() *presetLibrary {
	embeddedLibOnce.Do(func() {
		lib, err := loadPresetLibrary(presetFS, "presets")
		if err != nil {
			log.Printf("模型预设库加载失败: %v", err)
			lib = &presetLibrary{}
		}
		embeddedLib = lib
	})
	return embeddedLib
}

// ---------- 匹配 ----------

var bedrockPrefixRe = regexp.MustCompile(`^((us|eu|apac|global)\.)?(anthropic|meta|amazon|mistral|cohere|ai21|deepseek|qwen)\.`)

// normalizeModelName 去掉厂商前缀（deepseek-ai/、openai/、models/、Bedrock 的 anthropic.）和 :free 之类的后缀，转小写。
func normalizeModelName(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if i := strings.LastIndex(n, "/"); i >= 0 {
		n = n[i+1:]
	}
	if i := strings.Index(n, ":"); i >= 0 {
		n = n[:i]
	}
	return bedrockPrefixRe.ReplaceAllString(n, "")
}

var (
	verDotRe  = regexp.MustCompile(`(\d)\.(\d)`)
	verDashRe = regexp.MustCompile(`(\d)-(\d)`)
)

// versionAlts 给出版本号写法的另外两种形式：5.5 → 5-5，5-5 → 5.5。
func versionAlts(n string) []string {
	var out []string
	if a := verDotRe.ReplaceAllString(n, "$1-$2"); a != n {
		out = append(out, a)
	}
	if b := verDashRe.ReplaceAllString(n, "$1.$2"); b != n {
		out = append(out, b)
	}
	return out
}

// presetKey 是覆盖层使用的键：规整后的模型名，且 . _ 统一成 -（这样 gpt-4.1 与 gpt-4-1 是同一个键）。
func presetKey(n string) string {
	return strings.NewReplacer(".", "-", "_", "-").Replace(n)
}

func (lib *presetLibrary) match(n string) *modelPreset {
	for _, r := range lib.rules {
		for _, re := range r.res {
			if re.MatchString(n) {
				return r
			}
		}
	}
	return nil
}

// matchPreset 返回与模型名最匹配的预设（没有则 nil）。结果可能带覆盖层的修正，调用方不要修改它。
func matchPreset(name string) *modelPreset {
	n := normalizeModelName(name)
	if n == "" {
		return nil
	}
	base := builtinPresets().match(n)
	if base == nil { // 版本号写法差异：5.5 与 5-5（OpenRouter 用点，部分上游用横线）
		for _, alt := range versionAlts(n) {
			if base = builtinPresets().match(alt); base != nil {
				n = alt
				break
			}
		}
	}
	if base != nil && base.mediaInferred { // 按具体的模型名重新推断媒体配置（通用规则覆盖很多名字）
		cp := *base
		cp.Media = inferMedia(base.Kind, n, false)
		base = &cp
	}
	if ov := currentPresetOverlay(); ov != nil {
		if e, ok := ov.Entries[presetKey(n)]; ok {
			return e.apply(base, n)
		}
	}
	return base
}

// ---------- 输出 ----------

// JSON 返回给管理端的预设建议（reasoning 里带 value 与 param，因为管理员需要编辑它们）。
func (p *modelPreset) JSON() map[string]any {
	if p == nil {
		return nil
	}
	return map[string]any{
		"matchedRule":        p.ID,
		"family":             p.Family,
		"vendor":             p.Vendor,
		"kind":               p.kind(),
		"defaultEnabled":     p.enabledByDefault(),
		"contextWindow":      p.ContextWindow,
		"maxOutput":          p.MaxOutput,
		"capabilities":       nonNil(p.Capabilities),
		"inputModalities":    nonNil(p.InputModalities),
		"thinkingVisibility": p.visibility(),
		"supportsStreaming":  p.streaming(),
		"reasoning":          p.Reasoning,
		"temperatureMin":     p.TemperatureMin,
		"temperatureMax":     p.TemperatureMax,
		"topPMin":            p.TopPMin,
		"topPMax":            p.TopPMax,
		"notes":              p.Notes,
		"source":             nonNil(p.Source),
		"updatedAt":          p.UpdatedAt,
		"overlay":            p.overlay,
		"media":              p.Media,
		"priceUsd":           p.PriceUSD,
	}
}

// ruleJSON：规则列表里的一项（比 JSON() 多正则与优先级）。
func (p *modelPreset) ruleJSON() map[string]any {
	j := p.JSON()
	j["id"] = p.ID
	j["priority"] = p.Priority
	j["patterns"] = p.Patterns
	return j
}

// presetSummary 是 GET /platform/model-presets（不带 name）的返回。
func (s *Server) presetSummary() map[string]any {
	lib := builtinPresets()
	kinds := map[string]int{}
	sources := map[string]int{}
	var newest string
	for _, r := range lib.rules {
		kinds[r.kind()]++
		for _, src := range r.Source {
			sources[src]++
		}
		if r.UpdatedAt > newest {
			newest = r.UpdatedAt
		}
	}
	srcList := []map[string]any{}
	names := make([]string, 0, len(sources))
	for n := range sources {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		item := map[string]any{"name": n, "rules": sources[n]}
		for _, ms := range lib.meta.Sources {
			if ms.Name == n {
				item["note"], item["license"] = ms.Note, ms.License
			}
		}
		srcList = append(srcList, item)
	}
	out := map[string]any{
		"version":     lib.meta.Version,
		"generatedAt": lib.meta.GeneratedAt,
		"updatedAt":   newest,
		"rules":       len(lib.rules),
		"vendors":     lib.vendors,
		"kinds":       kinds,
		"sources":     srcList,
		"overlay":     overlaySummary(),
	}
	return out
}

// modelPresetsHandler：GET /platform/model-presets
//
//	?name=gpt-4o   返回匹配到的预设（没匹配到 preset 为 null）
//	（不带 name）   返回概要：规则数、各来源、版本、更新时间、最近一次联网更新；加 ?full=1 另带 data（全部规则）
func (s *Server) modelPresetsHandler(w http.ResponseWriter, r *http.Request) {
	s.syncPresetOverlay(r.Context())
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		out := s.presetSummary()
		if r.URL.Query().Get("full") == "1" {
			list := make([]map[string]any, 0, len(builtinPresets().rules))
			for _, p := range builtinPresets().rules {
				list = append(list, p.ruleJSON())
			}
			out["data"] = list
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	p := matchPreset(name)
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "matched": p != nil, "preset": s.presetJSON(r.Context(), name, p),
		"priceSuggestion": s.priceSuggestion(r.Context(), name, p)})
}

func f64(v float64) *float64 { return &v }

var levelLabels = map[string]string{"none": "关闭", "minimal": "极低", "low": "低", "medium": "中", "high": "高", "xhigh": "极高", "max": "最大", "on": "开启", "off": "关闭"}

func effortLevels(ids ...string) []reasoningLevel {
	out := make([]reasoningLevel, 0, len(ids))
	for _, id := range ids {
		out = append(out, reasoningLevel{ID: id, Label: levelLabels[id], Value: id})
	}
	return out
}

func presetKindLabel(kind string) string {
	switch kind {
	case "embedding":
		return "嵌入（向量）"
	case "rerank":
		return "重排序"
	case "image_gen":
		return "图像生成"
	case "video_gen":
		return "视频生成"
	case "realtime":
		return "实时语音"
	case "moderation":
		return "内容审核"
	case "tts":
		return "语音合成"
	case "transcription":
		return "语音识别"
	}
	return "聊天"
}
