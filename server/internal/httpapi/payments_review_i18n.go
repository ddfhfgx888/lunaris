package httpapi

import (
	"net/http"
	"strings"

	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// trReason 翻译保存在数据库里的原因说明；几条原因用“；”连在一起时逐条翻译。
func trReason(w http.ResponseWriter, msg string) string {
	if !i18n.English(w) {
		return msg
	}
	for _, at := range splitPoints(msg) {
		if left := msg[:at]; i18n.Translate(left) != left {
			return i18n.Translate(left) + " " + trReason(w, msg[at+len("；"):])
		}
	}
	return i18n.Translate(msg)
}

func splitPoints(msg string) (out []int) {
	for at := 0; ; {
		i := strings.Index(msg[at:], "；")
		if i < 0 {
			return
		}
		out = append(out, at+i)
		at += i + len("；")
	}
}

// trFields 翻译回复里给管理员看的说明字段。
func trFields(w http.ResponseWriter, m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			m[k] = trReason(w, v)
		case []string:
			out := make([]string, len(v))
			for i := range v {
				out[i] = trReason(w, v[i])
			}
			m[k] = out
		}
	}
	return m
}

// trOrderName 翻译订单里的商品名。价目表里的商品名是管理员起的，不改；
// 只翻译由模块报价生成的标题（没有 itemId），标题里的套餐名保持原样。
func trOrderName(w http.ResponseWriter, itemID, name string) string {
	if itemID != "" || !i18n.English(w) {
		return name
	}
	return i18n.TranslateTitle(name)
}

// view 是按界面语言处理过的 json。
func (o *payOrder) view(w http.ResponseWriter, admin bool) map[string]any {
	m := trFields(w, o.json(admin), "effect", "message", "reviewReason", "failReason")
	m["itemName"] = trOrderName(w, o.Snap.ItemID, o.Snap.Name)
	return m
}
