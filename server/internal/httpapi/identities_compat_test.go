package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

// Android 0.1.14–0.1.18 把 providers 声明为字符串数组，收到对象会解析失败（“登录与安全”页显示“网络错误”，CHANGES 第 74.2 节）。
func TestIdentitiesProvidersCompat(t *testing.T) {
	e, admin, _ := googleSetup(t, nil)
	get := func(hdr map[string]string) json.RawMessage {
		req, _ := http.NewRequest("GET", e.srv.URL+api5+"/me/identities", nil)
		req.Header.Set("Authorization", "Bearer "+admin)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("/me/identities: %d %s", resp.StatusCode, b)
		}
		var v struct {
			Providers json.RawMessage `json:"providers"`
		}
		_ = json.Unmarshal(b, &v)
		return v.Providers
	}
	obj := `{"google":true}`
	arr := `["google"]`
	cases := []struct {
		name string
		hdr  map[string]string
		want string
	}{
		{"web", map[string]string{"X-Lunaris-Platform": "web"}, obj},
		{"无请求头", nil, obj},
		{"android 0.1.18", map[string]string{"X-Lunaris-Platform": "android", "X-Lunaris-Client": "Lunaris-Android/0.1.18"}, arr},
		{"android 0.1.15", map[string]string{"X-Lunaris-Client": "Lunaris-Android/0.1.15"}, arr},
		{"android 0.1.14（只有平台头）", map[string]string{"X-Lunaris-Platform": "android"}, arr},
		{"android 0.1.19", map[string]string{"X-Lunaris-Platform": "android", "X-Lunaris-Client": "Lunaris-Android/0.1.19"}, obj},
		{"android 0.2.0", map[string]string{"X-Lunaris-Client": "Lunaris-Android/0.2.0"}, obj},
		{"windows", map[string]string{"X-Lunaris-Platform": "windows", "X-Lunaris-Client": "Lunaris-Windows/0.1.0"}, obj},
	}
	for _, c := range cases {
		if got := string(get(c.hdr)); got != c.want {
			t.Errorf("%s: providers=%s，应为 %s", c.name, got, c.want)
		}
	}
}
