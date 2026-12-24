package httpapi

import (
	"encoding/json"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

func hanIn(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// 每个内置条目、分类、任务模板都要有英文，新增条目漏掉译文时这里会失败。
func TestCatalogEnglishComplete(t *testing.T) {
	base, err := loadBuiltinCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range base {
		e := englishEntry(catalogEntry{catalogItem: it, Origin: "builtin"})
		b, _ := json.Marshal(map[string]any{"n": e.Name, "d": e.Description, "t": e.Tags, "a": e.Author, "l": e.LicenseNote, "i": e.Install})
		if hanIn(string(b)) {
			t.Errorf("%s 还有中文：%s", it.ID, b)
		}
		if it.Kind == "persona" && utf8.RuneCountInString(e.Name) > personaNameMax {
			t.Errorf("%s 英文名超过 %d 字", it.ID, personaNameMax)
		}
		if _, why := e.installable(); hanIn(i18n.Translate(why)) {
			t.Errorf("%s 不能安装的原因没有英文：%s", it.ID, i18n.Translate(why))
		}
	}
	for _, c := range catalogCategories {
		if hanIn(catalogEN.text(c.Name)) {
			t.Errorf("分类 %s 没有英文", c.Name)
		}
	}
	for _, c := range append(append([]catCat{}, personaCategories...), assistantCategories...) {
		if hanIn(catalogEN.text(c.Name)) {
			t.Errorf("分类 %s 没有英文", c.Name)
		}
	}
	for _, x := range taskTemplates {
		for _, s := range []string{x.Name, x.Description, x.Prompt} {
			if hanIn(i18n.Translate(s)) {
				t.Errorf("任务模板 %s 没有英文：%s", x.ID, s)
			}
		}
	}
	// 自建条目原样显示，也不改动传入的条目
	own := catalogEntry{catalogItem: catalogItem{ID: "persona-elf", Name: "精灵", Tags: []string{"温柔"}}, Origin: "custom"}
	if englishEntry(own).Name != "精灵" {
		t.Error("自建条目不应被翻译")
	}
	src := catalogEntry{catalogItem: catalogItem{ID: "x", Tags: []string{"温柔"}}, Origin: "builtin"}
	if englishEntry(src); src.Tags[0] != "温柔" {
		t.Error("翻译改动了共享的内置条目")
	}
}
