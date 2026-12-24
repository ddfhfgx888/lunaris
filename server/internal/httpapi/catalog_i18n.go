package httpapi

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// 内置目录条目（技能、连接器、人格、任务助手）的英文名称、简介、分类与标签。
// 只影响展示与搜索：条目 id、人格与助手的提示词原文不变；管理员自建的条目原样显示。

//go:embed catalog/en.json
var catalogEnJSON []byte

type catalogEnglish struct {
	Items map[string][2]string `json:"items"` // id → 名称、简介
	Text  map[string]string    `json:"text"`  // 分类、标签、安装说明等
}

var catalogEN = func() (t catalogEnglish) {
	if err := json.Unmarshal(catalogEnJSON, &t); err != nil {
		panic("catalog/en.json: " + err.Error())
	}
	return t
}()

func (t catalogEnglish) text(s string) string {
	if e, ok := t.Text[s]; ok {
		return e
	}
	return s
}

// localCatalog：英文界面下把内置条目换成英文；其它情况原样返回。不改动传入的条目。
func localCatalog(w http.ResponseWriter, all []catalogEntry) []catalogEntry {
	if !i18n.English(w) {
		return all
	}
	out := make([]catalogEntry, len(all))
	for i, e := range all {
		out[i] = englishEntry(e)
	}
	return out
}

func englishEntry(e catalogEntry) catalogEntry {
	if e.Origin != "builtin" {
		return e
	}
	if t, ok := catalogEN.Items[e.ID]; ok {
		e.Name, e.Description = t[0], t[1]
	}
	tr := catalogEN.text
	e.Author = tr(e.Author)
	const original = "原创（Lunaris）。灵感：" // 各条后半句只是出处说明，统一成一句英文；有特别声明的另有整句译文
	if note := tr(e.LicenseNote); note == e.LicenseNote && strings.HasPrefix(note, original) {
		e.LicenseNote = tr(original)
	} else {
		e.LicenseNote = note
	}
	e.Tags = slices.Clone(e.Tags)
	for i := range e.Tags {
		e.Tags[i] = tr(e.Tags[i])
	}
	fields := func(in []catalogField) []catalogField {
		in = slices.Clone(in)
		for i := range in {
			in[i].Label, in[i].Description, in[i].Placeholder = tr(in[i].Label), tr(in[i].Description), tr(in[i].Placeholder)
		}
		return in
	}
	e.Install.Params, e.Install.Env = fields(e.Install.Params), fields(e.Install.Env)
	e.Install.Headers = slices.Clone(e.Install.Headers)
	for i := range e.Install.Headers {
		h := &e.Install.Headers[i]
		h.Label, h.Description = tr(h.Label), tr(h.Description)
	}
	e.Install.Args = slices.Clone(e.Install.Args)
	for i := range e.Install.Args {
		e.Install.Args[i] = tr(e.Install.Args[i])
	}
	return e
}

// catalogText 翻译分类名。
func catalogText(w http.ResponseWriter, s string) string {
	if !i18n.English(w) {
		return s
	}
	return catalogEN.text(s)
}

// localPersonalization：从内置目录选的人格，英文界面里显示英文名（保存的仍是原名，提示词不受界面语言影响）。
func localPersonalization(w http.ResponseWriter, m map[string]any) map[string]any {
	p, ok := m["persona"].(*personaChoice)
	if !ok || p == nil || p.PresetID == "" || !i18n.English(w) {
		return m
	}
	if n := englishPersonaName(p.PresetID, p.Name); n != p.Name {
		q := *p
		q.Name = n
		m["persona"] = &q
	}
	return m
}

// englishPersonaName：名字仍是内置目录原名时换成英文；同 id 的自建条目或改过名的保持不变。
func englishPersonaName(id, name string) string {
	base, err := loadBuiltinCatalog()
	if err != nil {
		return name
	}
	for _, it := range base {
		if it.ID == id && it.Name == name {
			if t, ok := catalogEN.Items[id]; ok {
				return t[0]
			}
		}
	}
	return name
}
