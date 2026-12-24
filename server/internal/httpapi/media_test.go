package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------- 假上游与测试环境 ----------

// mediaUp 同时模拟图片 / 视频上游：/bad/ 前缀的路径总是 500；/good 前缀会被去掉。
type mediaUp struct {
	rec       recorder
	srv       *httptest.Server
	mu        sync.Mutex
	png, mp4  []byte
	hold      bool // 视频任务一直保持 running
	seq       int
	polls     map[string]int
	failTasks map[string]bool
	gate      chan struct{} // 非 nil 时图片生成请求一直等到它被关闭
	logs      http.Handler  // 非 nil 时 /api/log/* 交给它（模拟 New API 的调用日志）
	imgSeq    int           // 图片响应头里的请求 ID 序号
}

func (u *mediaUp) setGate(ch chan struct{}) {
	u.mu.Lock()
	u.gate = ch
	u.mu.Unlock()
}

func (u *mediaUp) openGate() {
	u.mu.Lock()
	if u.gate != nil {
		close(u.gate)
		u.gate = nil
	}
	u.mu.Unlock()
}

func newMediaUp(t *testing.T) *mediaUp {
	u := &mediaUp{png: testPNG(64, 48), mp4: testMP4(4000), polls: map[string]int{}, failTasks: map[string]bool{}}
	u.srv = httptest.NewServer(http.HandlerFunc(u.handle))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *mediaUp) setHold(v bool) {
	u.mu.Lock()
	u.hold = v
	u.mu.Unlock()
}

func (u *mediaUp) count(method, pathPrefix string) int {
	n := 0
	for _, r := range u.rec.all() {
		if r.Method == method && strings.HasPrefix(r.Path, pathPrefix) {
			n++
		}
	}
	return n
}

func (u *mediaUp) handle(w http.ResponseWriter, r *http.Request) {
	req := u.rec.add(r)
	p := r.URL.Path
	if strings.HasPrefix(p, "/bad/") {
		http.Error(w, "upstream down", 500)
		return
	}
	p = strings.TrimPrefix(p, "/good")
	if strings.HasPrefix(p, "/api/log/") && u.logs != nil {
		r2 := r.Clone(r.Context())
		r2.URL.Path = p
		u.logs.ServeHTTP(w, r2)
		return
	}
	switch {
	case p == "/models":
		writeJSON(w, 200, map[string]any{"data": []any{map[string]any{"id": "gpt-image-1"}, map[string]any{"id": "doubao-seedance-1-0-pro-250528"},
			map[string]any{"id": "sora-2"}, map[string]any{"id": "gemini-2.5-flash-image-preview"}}})
	case p == "/images/generations":
		prompt, _ := req.json()["prompt"].(string)
		u.mu.Lock()
		g := u.gate
		u.mu.Unlock()
		if g != nil {
			select {
			case <-g:
			case <-r.Context().Done():
				return
			}
		}
		switch {
		case strings.Contains(prompt, "block-me"):
			<-r.Context().Done()
		case strings.Contains(prompt, "reject-me"):
			http.Error(w, `{"error":{"message":"content policy"}}`, 400)
		default:
			n := 1
			if v, ok := req.json()["n"].(float64); ok {
				n = int(v)
			}
			data := []any{}
			for i := 0; i < n; i++ {
				data = append(data, map[string]any{"b64_json": base64.StdEncoding.EncodeToString(u.png)})
			}
			if !strings.Contains(prompt, "norid") { // 像 New API 一样在响应头里带请求 ID
				u.mu.Lock()
				u.imgSeq++
				seq := u.imgSeq
				u.mu.Unlock()
				w.Header().Set("X-Oneapi-Request-Id", fmt.Sprintf("one-img-%d", seq))
				w.Header().Set("X-Api-Request-Id", fmt.Sprintf("api-img-%d", seq))
			}
			writeJSON(w, 200, map[string]any{"data": data})
		}
	case p == "/images/edits":
		writeJSON(w, 200, map[string]any{"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(u.png)}}})
	case p == "/contents/generations/tasks" && r.Method == http.MethodPost:
		u.mu.Lock()
		u.seq++
		id := fmt.Sprintf("task-%d", u.seq)
		if strings.Contains(string(req.Body), "failvid") {
			u.failTasks[id] = true
		}
		u.mu.Unlock()
		writeJSON(w, 200, map[string]any{"id": id})
	case strings.HasPrefix(p, "/contents/generations/tasks/"):
		id := strings.TrimPrefix(p, "/contents/generations/tasks/")
		if r.Method == http.MethodDelete {
			w.WriteHeader(200)
			return
		}
		u.mu.Lock()
		u.polls[id]++
		n, hold, fail := u.polls[id], u.hold, u.failTasks[id]
		u.mu.Unlock()
		switch {
		case hold && n == 1:
			writeJSON(w, 200, map[string]any{"id": id, "status": "queued"})
		case hold:
			writeJSON(w, 200, map[string]any{"id": id, "status": "running"})
		case fail:
			writeJSON(w, 200, map[string]any{"id": id, "status": "failed", "error": map[string]any{"code": "x", "message": "bad content"}})
		default:
			writeJSON(w, 200, map[string]any{"id": id, "status": "succeeded", "content": map[string]any{"video_url": "http://" + r.Host + "/good/dl/video.mp4"}})
		}
	case p == "/dl/video.mp4":
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write(u.mp4)
	default:
		http.NotFound(w, r)
	}
}

type mEnv struct {
	*rEnv
	up         *mediaUp
	good       string // 正常渠道
	bad        string // 总是 500 的渠道
	uid, orgID string
	dir        string
}

var (
	imgMedia = map[string]any{"adapter": "openai_images", "sizes": []string{"1024x1024", "1792x1024", "1024x1792"}, "aspectRatios": []string{"1:1", "16:9", "9:16"},
		"maxImages": 3, "qualities": []string{"standard", "hd"}, "supportsRefImages": true, "maxRefImages": 2, "unitPrice": 0.02,
		"extra": map[string]any{"responseFormat": "b64_json"}}
	vidMedia = map[string]any{"adapter": "ark_tasks", "durations": []int{5, 10}, "resolutions": []string{"480p", "720p"}, "aspectRatios": []string{"16:9", "9:16"},
		"supportsRefImages": true, "maxRefImages": 2, "unitPrice": 0.01}
)

func newMEnv(t *testing.T) *mEnv {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("LUNARIS_MEDIA_DIR", dir)
	oldPoll, oldWait := videoPollInterval, videoMaxWait
	videoPollInterval = 15 * time.Millisecond
	t.Cleanup(func() { videoPollInterval, videoMaxWait = oldPoll, oldWait })
	e := newREnv(t)
	m := &mEnv{rEnv: e, up: newMediaUp(t), dir: dir}
	t.Cleanup(func() {
		m.up.setHold(false)
		m.up.openGate()
		m.up.srv.CloseClientConnections()
		e.s.waitGenerations()
	})
	m.good = e.channel(t, "media-good", m.up.srv.URL+"/good")
	m.bad = e.channel(t, "media-bad", m.up.srv.URL+"/bad")
	e.model(t, "img1", m.good, map[string]any{"capabilities": []string{"image_gen"}, "media": imgMedia, "displayName": "Image One"})
	e.model(t, "vid1", m.good, map[string]any{"capabilities": []string{"video_gen"}, "media": vidMedia})
	me := jsonOf[struct{ ID, OrgID string }](mustBody(e.call("GET", api5+"/me", e.tok, nil)))
	m.uid, m.orgID = me.ID, me.OrgID
	m.grant(t, m.uid, 1000)
	return m
}

func (m *mEnv) grant(t *testing.T, uid string, n int) {
	t.Helper()
	if c, b := m.call("PATCH", api5+"/platform/users/"+uid, m.tok, map[string]any{"creditsDelta": n}); c != 204 {
		t.Fatalf("加积分: %d %s", c, b)
	}
}

// secondUser 注册并返回用户 B（令牌、id）；addToOrg 为 true 时把 B 加入 A 的组织。
func (m *mEnv) secondUser(t *testing.T, email string, addToOrg bool) (string, string) {
	t.Helper()
	m.call("PUT", api5+"/platform/settings/registration", m.tok, "open")
	c, b := m.call("POST", api5+"/auth/register", "", map[string]string{"email": email, "password": "password1"})
	if c != 201 {
		t.Fatalf("注册 %s: %d %s", email, c, b)
	}
	tok := jsonOf[tokenPair](b).AccessToken
	id := jsonOf[struct{ ID string }](mustBody(m.call("GET", api5+"/me", tok, nil))).ID
	if addToOrg {
		if _, err := m.s.DB.Exec(context.Background(), `INSERT INTO org_members (org_id,user_id,role_id) VALUES ($1,$2,$3)`, m.orgID, id, roleMember); err != nil {
			t.Fatal(err)
		}
	}
	return tok, id
}

type outT struct {
	Idx         int
	Mime        string
	Size        int64
	Width       int
	Height      int
	DurationSec int
	URL         string
	ThumbURL    *string
}

type genT struct {
	ID          string
	Kind        string
	Model       string
	Prompt      string
	Status      string
	Progress    int
	Error       string
	Credits     int64
	Outputs     []outT
	Params      map[string]any
	ChatID      *string
	FinishedAt  *time.Time
	Shared      bool
	ShareID     string
	Owner       map[string]any
	UserEmail   string
	DurationSec *float64
}

func (m *mEnv) get(t *testing.T, tok, id string) genT {
	t.Helper()
	c, b := m.call("GET", api5+"/generations/"+id, tok, nil)
	if c != 200 {
		t.Fatalf("GET generation: %d %s", c, b)
	}
	return jsonOf[genT](b)
}

func (m *mEnv) wait(t *testing.T, tok, id string, want ...string) genT {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		g := m.get(t, tok, id)
		for _, w := range want {
			if g.Status == w {
				return g
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待状态 %v 超时，当前 %s（%s）", want, g.Status, g.Error)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func (m *mEnv) create(tok string, body map[string]any) (int, []byte) {
	return m.call("POST", api5+"/generations", tok, body)
}

func (m *mEnv) mustCreate(t *testing.T, tok string, body map[string]any) string {
	t.Helper()
	c, b := m.create(tok, body)
	if c != 202 {
		t.Fatalf("创建生成: %d %s", c, b)
	}
	return jsonOf[struct{ ID string }](b).ID
}

func (m *mEnv) img(t *testing.T, tok, prompt string, params map[string]any) string {
	t.Helper()
	return m.mustCreate(t, tok, map[string]any{"kind": "image", "model": "img1", "prompt": prompt, "params": params})
}

func (m *mEnv) rawGet(path, tok string, hdr map[string]string) (*http.Response, []byte) {
	req, _ := http.NewRequest("GET", m.srv.URL+path, nil)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func (m *mEnv) balanceOf(uid string) int64 { return m.s.balance(context.Background(), uid) }

func (m *mEnv) uploadPNG(t *testing.T, tok string) string {
	t.Helper()
	c, b := m.upload(api5+"/files", tok, "ref.png", "image/png", testPNG(20, 20))
	if c != 201 {
		t.Fatalf("上传: %d %s", c, b)
	}
	return jsonOf[struct{ ID string }](b).ID
}

// ---------- 模型配置与预设 ----------

func TestMediaModelConfigAndLists(t *testing.T) {
	m := newMEnv(t)
	// 校验
	for _, bad := range []map[string]any{
		{"adapter": "nope"}, {"adapter": "openai_images", "sizes": []string{"huge"}}, {"adapter": "ark_tasks", "durations": []int{0}}, {"adapter": "openai_images", "unitPrice": -1},
	} {
		c, b := m.call("POST", api5+"/platform/models", m.tok, map[string]any{"slug": "badmedia", "channelId": m.good, "upstreamName": "x", "capabilities": []string{"image_gen"}, "media": bad})
		wantErr(t, "非法 media", c, b, 400, "model.invalid")
	}
	// 管理端回读与修改
	list := func() map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, it := range jsonOf[struct{ Data []map[string]any }](mustBody(m.call("GET", api5+"/platform/models", m.tok, nil))).Data {
			out[it["slug"].(string)] = it
		}
		return out
	}
	img := list()["img1"]
	if mm, _ := img["media"].(map[string]any); mm["adapter"] != "openai_images" || mm["unitPrice"] != 0.02 || mm["maxImages"] != float64(3) {
		t.Fatalf("media 回读: %+v", img["media"])
	}
	if list()["vid1"]["media"].(map[string]any)["adapter"] != "ark_tasks" {
		t.Fatal("vid1 media")
	}
	if c, b := m.call("PATCH", api5+"/platform/models/"+img["id"].(string), m.tok, map[string]any{"media": map[string]any{"adapter": "gemini_native", "maxImages": 2}}); c != 204 {
		t.Fatalf("PATCH media: %d %s", c, b)
	}
	if list()["img1"]["media"].(map[string]any)["adapter"] != "gemini_native" {
		t.Fatal("PATCH 后 adapter")
	}
	if c, _ := m.call("PATCH", api5+"/platform/models/"+img["id"].(string), m.tok, map[string]any{"media": imgMedia}); c != 204 {
		t.Fatal("恢复 media")
	}
	if c, b := m.call("PATCH", api5+"/platform/models/"+img["id"].(string), m.tok, map[string]any{"media": map[string]any{"adapter": "zzz"}}); c != 400 {
		t.Fatalf("PATCH 非法: %d %s", c, b)
	}

	// 用户端：聊天列表不含图片 / 视频模型；kind 列表含各自的模型且不暴露内部字段
	m.model(t, "chat1", m.good, nil)
	ids := func(q string) []string {
		var out []string
		for _, it := range jsonOf[struct{ Data []struct{ ID string } }](mustBody(m.call("GET", api5+"/models"+q, m.tok, nil))).Data {
			out = append(out, it.ID)
		}
		return out
	}
	if got := ids(""); len(got) != 1 || got[0] != "chat1" {
		t.Fatalf("聊天列表: %v", got)
	}
	if got := ids("?kind=chat"); len(got) != 1 || got[0] != "chat1" {
		t.Fatalf("kind=chat: %v", got)
	}
	if got := ids("?kind=image"); len(got) != 1 || got[0] != "img1" {
		t.Fatalf("kind=image: %v", got)
	}
	if got := ids("?kind=video"); len(got) != 1 || got[0] != "vid1" {
		t.Fatalf("kind=video: %v", got)
	}
	if c, b := m.call("GET", api5+"/models?kind=audio", m.tok, nil); c != 400 {
		t.Fatalf("kind 非法: %d %s", c, b)
	}
	_, b := m.call("GET", api5+"/models?kind=image", m.tok, nil)
	item := jsonOf[struct{ Data []map[string]any }](b).Data[0]
	media := item["media"].(map[string]any)
	if item["displayName"] != "Image One" || media["maxImages"] != float64(3) || media["unitPrice"] != 0.02 || media["supportsRefImages"] != true {
		t.Fatalf("用户端 media: %+v", item)
	}
	if _, has := media["adapter"]; has {
		t.Fatal("不应暴露 adapter")
	}
	if _, has := media["extra"]; has {
		t.Fatal("不应暴露 extra")
	}
	// 没有配置 media 的老图片模型：按名称推断
	m.model(t, "gpt-image-1", m.good, map[string]any{"capabilities": []string{"image_gen"}})
	if got := ids("?kind=image"); len(got) != 2 {
		t.Fatalf("推断的图片模型应出现在列表里: %v", got)
	}
	// 套餐：可用模型清单与功能开关
	pid := m.mkPlan(t, map[string]any{"name": "Pick", "isDefault": true, "allowedModels": []string{"vid1"}})
	if got := ids("?kind=image"); len(got) != 0 {
		t.Fatalf("套餐可用模型之外的图片模型不应出现: %v", got)
	}
	if got := ids("?kind=video"); len(got) != 1 {
		t.Fatalf("视频模型: %v", got)
	}
	m.patchPlan(t, pid, map[string]any{"allowedModels": []string{}, "features": map[string]any{"imageGen": false}})
	if got := ids("?kind=image"); len(got) != 0 {
		t.Fatalf("关闭 imageGen 后列表应为空: %v", got)
	}
	if got := ids("?kind=video"); len(got) != 1 {
		t.Fatalf("videoGen 仍开启: %v", got)
	}
	// 路由分组解析对图片模型可用
	c, b := m.call("GET", api5+"/platform/route-groups/resolve?userId="+m.uid+"&model=img1", m.tok, nil)
	if c != 200 || !strings.Contains(string(b), `"upstream":"up-img1"`) {
		t.Fatalf("路由分组解析: %d %s", c, b)
	}
}

func TestMediaPresets(t *testing.T) {
	lib := builtinPresets()
	n := 0
	for _, r := range lib.rules {
		if r.Kind != "image_gen" && r.Kind != "video_gen" {
			if r.Media != nil {
				t.Fatalf("非图片 / 视频规则不应带 media: %s", r.ID)
			}
			continue
		}
		n++
		if r.Media == nil {
			t.Fatalf("规则 %s 缺少 media", r.ID)
		}
		cp := *r.Media
		if err := cp.validate(); err != nil {
			t.Fatalf("规则 %s 的 media 无效: %v", r.ID, err)
		}
	}
	if n < 50 {
		t.Fatalf("图片 / 视频规则数量异常: %d", n)
	}
	for name, adapter := range map[string]string{
		"gpt-image-1": adapterOpenAIImages, "dall-e-3": adapterOpenAIImages, "gemini-2.5-flash-image-preview": adapterGeminiNative,
		"google/gemini-3-pro-image-preview": adapterGeminiNative, "nano-banana-pro-preview": adapterGeminiNative, "imagen-4.0-generate-001": adapterOpenAIImages,
		"flux-1-dev": adapterOpenAIImages, "doubao-seedream-4-0-250828": adapterOpenAIImages, "qwen-image": adapterOpenAIImages,
		"doubao-seedance-1-0-pro-250528": adapterArkTasks, "doubao-seedance-1-0-lite-i2v-250428": adapterArkTasks, "sora-2": adapterOpenAIVideos,
		"veo-3.1-generate-preview": adapterOpenAIVideos, "kling-v2-6": adapterOpenAIVideos, "wan2.2-t2v-plus": adapterOpenAIVideos,
	} {
		p := matchPreset(name)
		if p == nil || p.Media == nil || p.Media.Adapter != adapter {
			t.Fatalf("%s 的 media: %+v", name, p)
		}
	}
	if p := matchPreset("gpt-image-1"); !p.Media.SupportsRefImages || len(p.Media.Sizes) == 0 || p.JSON()["media"] == nil {
		t.Fatalf("gpt-image-1: %+v", p.Media)
	}
	if p := matchPreset("doubao-seedance-1-0-lite-t2v-250428"); p.Media.SupportsRefImages {
		t.Fatal("t2v 不应支持参考图")
	}
	if p := matchPreset("gpt-4o"); p == nil || p.Media != nil {
		t.Fatalf("聊天模型不应带 media: %+v", p)
	}

	// 接口：model-presets?name=、fetch-models、import-models
	m := newMEnv(t)
	c, b := m.call("GET", api5+"/platform/model-presets?name=sora-2", m.tok, nil)
	if c != 200 || jsonOf[struct {
		Preset struct{ Media map[string]any }
	}](b).Preset.Media["adapter"] != "openai_videos" {
		t.Fatalf("model-presets?name: %d %s", c, b)
	}
	c, b = m.call("POST", api5+"/platform/channels/"+m.good+"/fetch-models", m.tok, nil)
	if c != 200 {
		t.Fatalf("fetch-models: %d %s", c, b)
	}
	got := map[string]string{}
	for _, it := range jsonOf[struct {
		Data []struct {
			UpstreamName string
			Preset       struct{ Media map[string]any }
		}
	}](b).Data {
		a, _ := it.Preset.Media["adapter"].(string)
		got[it.UpstreamName] = a
	}
	if got["gpt-image-1"] != "openai_images" || got["sora-2"] != "openai_videos" || got["doubao-seedance-1-0-pro-250528"] != "ark_tasks" || got["gemini-2.5-flash-image-preview"] != "gemini_native" {
		t.Fatalf("fetch-models 的 preset.media: %v", got)
	}
	c, b = m.call("POST", api5+"/platform/channels/"+m.good+"/import-models", m.tok, []map[string]any{{"upstreamName": "sora-2"}, {"upstreamName": "gpt-image-1"}})
	if c != 200 || len(jsonOf[struct{ Created []any }](b).Created) != 2 {
		t.Fatalf("import-models: %d %s", c, b)
	}
	found := map[string]string{}
	for _, it := range jsonOf[struct{ Data []map[string]any }](mustBody(m.call("GET", api5+"/platform/models", m.tok, nil))).Data {
		if mm, ok := it["media"].(map[string]any); ok {
			found[it["slug"].(string)], _ = mm["adapter"].(string)
		}
	}
	if found["sora-2"] != "openai_videos" || found["gpt-image-1"] != "openai_images" {
		t.Fatalf("导入后的 media: %v", found)
	}
}

// ---------- 图片 ----------

func TestGenerationImageFlow(t *testing.T) {
	m := newMEnv(t)
	start := m.balanceOf(m.uid)
	id := m.img(t, m.tok, "a red fox", map[string]any{"n": 9, "aspectRatio": "16:9", "quality": "hd"}) // n 夹取到 3，比例换算成尺寸
	g := m.wait(t, m.tok, id, "succeeded", "failed")
	if g.Status != "succeeded" || len(g.Outputs) != 3 || g.Progress != 100 || g.Credits != 6 || g.Kind != "image" || g.Model != "img1" || g.FinishedAt == nil {
		t.Fatalf("结果: %+v", g)
	}
	if g.Params["n"] != float64(3) || g.Params["size"] != "1792x1024" || g.Params["aspectRatio"] != "16:9" {
		t.Fatalf("参数: %+v", g.Params)
	}
	// 上游收到的请求：上游模型名、尺寸、n、质量
	var up recReq
	for _, r := range m.up.rec.all() {
		if r.Path == "/good/images/generations" {
			up = r
		}
	}
	b := up.json()
	if b["model"] != "up-img1" || b["size"] != "1792x1024" || b["n"] != float64(3) || b["quality"] != "hd" || b["response_format"] != "b64_json" || up.Header.Get("Authorization") != "Bearer sk-media-good" {
		t.Fatalf("上游请求: %s", up.Body)
	}
	o := g.Outputs[0]
	if o.Mime != "image/png" || o.Width != 64 || o.Height != 48 || o.Size == 0 || o.ThumbURL == nil || !strings.HasSuffix(o.URL, "/generations/"+id+"/outputs/0") {
		t.Fatalf("输出: %+v", o)
	}
	// 扣费：积分 6，写了流水与用量
	if got := start - m.balanceOf(m.uid); got != 6 {
		t.Fatalf("扣费 %d", got)
	}
	var n int
	_ = m.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM credit_ledger WHERE user_id=$1 AND reason='usage' AND ref_type='generation' AND ref_id=$2 AND delta=-6`, m.uid, id).Scan(&n)
	var u int
	_ = m.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM usage_records WHERE user_id=$1 AND model_slug='img1' AND credits=6`, m.uid).Scan(&u)
	if n != 1 || u != 1 {
		t.Fatalf("流水 %d 用量 %d", n, u)
	}
	// 下载原图 / 缩略图
	resp, body := m.rawGet(o.URL, m.tok, nil)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" || resp.Header.Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(body, m.up.png) {
		t.Fatalf("下载: %d %s", resp.StatusCode, resp.Header)
	}
	resp, body = m.rawGet(*o.ThumbURL, m.tok, nil)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/jpeg" || len(body) == 0 {
		t.Fatalf("缩略图: %d", resp.StatusCode)
	}
	if resp, _ = m.rawGet(o.URL, "", nil); resp.StatusCode != 401 {
		t.Fatalf("未登录: %d", resp.StatusCode)
	}
	if resp, _ = m.rawGet(api5+"/generations/"+id+"/outputs/9", m.tok, nil); resp.StatusCode != 404 {
		t.Fatalf("不存在的输出: %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(m.dir, id, "0.png")); err != nil {
		t.Fatalf("磁盘文件: %v", err)
	}

	// 默认模型（不传 model）与列表
	id2 := m.mustCreate(t, m.tok, map[string]any{"kind": "image", "prompt": "no model given"})
	if g2 := m.wait(t, m.tok, id2, "succeeded", "failed"); g2.Status != "succeeded" || g2.Model != "img1" || len(g2.Outputs) != 1 {
		t.Fatalf("默认模型: %+v", g2)
	}

	// 参数校验
	for _, tc := range []struct {
		body  map[string]any
		field string
	}{
		{map[string]any{"kind": "image", "model": "img1", "prompt": "x", "params": map[string]any{"size": "512x512"}}, "size"},
		{map[string]any{"kind": "image", "model": "img1", "prompt": "x", "params": map[string]any{"aspectRatio": "21:9"}}, "aspectRatio"},
		{map[string]any{"kind": "image", "model": "img1", "prompt": "x", "params": map[string]any{"quality": "ultra"}}, "quality"},
		{map[string]any{"kind": "image", "model": "img1", "prompt": "  "}, "prompt"},
		{map[string]any{"kind": "image", "model": "img1", "prompt": strings.Repeat("字", 4001)}, "prompt"},
		{map[string]any{"kind": "audio", "prompt": "x"}, "kind"},
		{map[string]any{"kind": "image", "model": "vid1", "prompt": "x"}, "model"},
		{map[string]any{"kind": "image", "model": "img1", "prompt": "x", "referenceFileIds": []string{"not-a-uuid"}}, "referenceFileIds"},
	} {
		c, b := m.create(m.tok, tc.body)
		wantErr(t, "参数 "+tc.field, c, b, 400, "generation.invalid")
		if jsonOf[struct{ Field string }](b).Field != tc.field {
			t.Fatalf("field 应为 %s: %s", tc.field, b)
		}
	}
	if c, b := m.create(m.tok, map[string]any{"kind": "image", "model": "nope", "prompt": "x"}); c != 400 || errCode(b) != "model.unavailable" {
		t.Fatalf("未知模型: %d %s", c, b)
	}
	if c, b := m.create("", map[string]any{"kind": "image", "prompt": "x"}); c != 401 {
		t.Fatalf("未登录: %d %s", c, b)
	}
	if c, b := m.create(m.tok, map[string]any{"kind": "image", "prompt": "x", "chatId": "00000000-0000-0000-0000-000000000001"}); c != 404 || errCode(b) != "chat.not_found" {
		t.Fatalf("chatId: %d %s", c, b)
	}

	// 参考图：走 /images/edits；别人的文件、不支持参考图的模型、超过张数被拒绝
	f1 := m.uploadPNG(t, m.tok)
	rid := m.mustCreate(t, m.tok, map[string]any{"kind": "image", "model": "img1", "prompt": "edit", "referenceFileIds": []string{f1}})
	if rg := m.wait(t, m.tok, rid, "succeeded", "failed"); rg.Status != "succeeded" {
		t.Fatalf("带参考图: %+v", rg)
	}
	if m.up.count("POST", "/good/images/edits") != 1 {
		t.Fatal("应调用 /images/edits")
	}
	bTok, _ := m.secondUser(t, "b@x.com", false)
	bf := m.uploadPNG(t, bTok)
	if c, b := m.create(m.tok, map[string]any{"kind": "image", "model": "img1", "prompt": "x", "referenceFileIds": []string{bf}}); c != 400 || jsonOf[struct{ Field string }](b).Field != "referenceFileIds" {
		t.Fatalf("他人文件: %d %s", c, b)
	}
	f2, f3 := m.uploadPNG(t, m.tok), m.uploadPNG(t, m.tok)
	if c, _ := m.create(m.tok, map[string]any{"kind": "image", "model": "img1", "prompt": "x", "referenceFileIds": []string{f1, f2, f3}}); c != 400 {
		t.Fatalf("超过 maxRefImages: %d", c)
	}
	m.model(t, "imgnoref", m.good, map[string]any{"capabilities": []string{"image_gen"}, "media": map[string]any{"adapter": "openai_images"}})
	if c, _ := m.create(m.tok, map[string]any{"kind": "image", "model": "imgnoref", "prompt": "x", "referenceFileIds": []string{f1}}); c != 400 {
		t.Fatalf("不支持参考图: %d", c)
	}
	// 输出复制成文件，可当参考图
	c, b2 := m.call("POST", api5+"/generations/"+id+"/outputs/1/to-file", m.tok, nil)
	tf := jsonOf[struct{ ID, Name, Mime string }](b2)
	if c != 201 || tf.ID == "" || tf.Mime != "image/png" || !strings.HasSuffix(tf.Name, ".png") {
		t.Fatalf("to-file: %d %s", c, b2)
	}
	if resp, body := m.rawGet(api5+"/files/"+tf.ID, m.tok, nil); resp.StatusCode != 200 || !bytes.Equal(body, m.up.png) {
		t.Fatalf("复制出的文件: %d", resp.StatusCode)
	}
	if id3 := m.mustCreate(t, m.tok, map[string]any{"kind": "image", "model": "img1", "prompt": "from output", "referenceFileIds": []string{tf.ID}}); id3 == "" {
		t.Fatal("输出文件当参考图")
	}

	// 列表：过滤、分页、游标
	all := jsonOf[struct {
		Data       []genT
		NextCursor *string
	}](mustBody(m.call("GET", api5+"/generations?kind=image&limit=2", m.tok, nil)))
	if len(all.Data) != 2 || all.NextCursor == nil {
		t.Fatalf("第一页: %+v", all)
	}
	seen := map[string]bool{all.Data[0].ID: true, all.Data[1].ID: true}
	cur := *all.NextCursor
	for cur != "" {
		pg := jsonOf[struct {
			Data       []genT
			NextCursor *string
		}](mustBody(m.call("GET", api5+"/generations?kind=image&limit=2&cursor="+cur, m.tok, nil)))
		for _, it := range pg.Data {
			if seen[it.ID] {
				t.Fatalf("分页重复: %s", it.ID)
			}
			seen[it.ID] = true
		}
		cur = ""
		if pg.NextCursor != nil {
			cur = *pg.NextCursor
		}
	}
	if len(seen) != 4 {
		t.Fatalf("分页应遍历全部记录: %d", len(seen))
	}
	if v := jsonOf[struct{ Data []genT }](mustBody(m.call("GET", api5+"/generations?kind=video", m.tok, nil))).Data; len(v) != 0 {
		t.Fatalf("kind=video: %d", len(v))
	}
	for _, q := range []string{"?kind=x", "?status=x", "?scope=x", "?cursor=!!"} {
		if c, _ := m.call("GET", api5+"/generations"+q, m.tok, nil); c != 400 {
			t.Fatalf("%s 应为 400: %d", q, c)
		}
	}
	// 他人看不到：B 的列表为空，直接取 404
	if v := jsonOf[struct{ Data []genT }](mustBody(m.call("GET", api5+"/generations", bTok, nil))).Data; len(v) != 0 {
		t.Fatalf("B 不应看到 A 的记录: %d", len(v))
	}
	if c, _ := m.call("GET", api5+"/generations/"+id, bTok, nil); c != 404 {
		t.Fatalf("B 取 A 的记录: %d", c)
	}
	if resp, _ := m.rawGet(o.URL, bTok, nil); resp.StatusCode != 404 {
		t.Fatalf("B 取 A 的输出: %d", resp.StatusCode)
	}
	if resp, _ := m.rawGet(*o.ThumbURL, bTok, nil); resp.StatusCode != 404 {
		t.Fatalf("B 取 A 的缩略图: %d", resp.StatusCode)
	}
	for _, ep := range [][2]string{{"POST", "/cancel"}, {"POST", "/retry"}, {"DELETE", ""}, {"POST", "/share"}} {
		if c, _ := m.call(ep[0], api5+"/generations/"+id+ep[1], bTok, map[string]any{"email": "a@x.com"}); c != 404 {
			t.Fatalf("B %s %s 应为 404: %d", ep[0], ep[1], c)
		}
	}
	if c, _ := m.call("POST", api5+"/generations/"+id+"/outputs/0/to-file", bTok, nil); c != 404 {
		t.Fatalf("B to-file: %d", c)
	}
}

func TestGenerationFailoverRetryCancelDelete(t *testing.T) {
	m := newMEnv(t)
	// 路由：bad 优先级更高但总是 500 → 切到 good
	mid := m.model(t, "imgfo", m.bad, map[string]any{"capabilities": []string{"image_gen"}, "media": imgMedia})
	m.routes(t, mid,
		map[string]any{"channelId": m.bad, "upstreamName": "bad-up", "priority": 10, "weight": 1},
		map[string]any{"channelId": m.good, "upstreamName": "good-up", "priority": 5, "weight": 1})
	id := m.mustCreate(t, m.tok, map[string]any{"kind": "image", "model": "imgfo", "prompt": "failover"})
	if g := m.wait(t, m.tok, id, "succeeded", "failed"); g.Status != "succeeded" {
		t.Fatalf("故障转移: %+v", g)
	}
	if m.up.count("POST", "/bad/images/generations") != 1 {
		t.Fatalf("bad 应被请求一次: %d", m.up.count("POST", "/bad/images/generations"))
	}
	// 只有坏渠道：失败，不扣费
	m.model(t, "imgbad", m.bad, map[string]any{"capabilities": []string{"image_gen"}, "media": imgMedia})
	before := m.balanceOf(m.uid)
	fid := m.mustCreate(t, m.tok, map[string]any{"kind": "image", "model": "imgbad", "prompt": "x"})
	fg := m.wait(t, m.tok, fid, "failed", "succeeded")
	if fg.Status != "failed" || !strings.Contains(fg.Error, "上游服务暂时不可用") || strings.Contains(fg.Error, "http") || fg.Credits != 0 || len(fg.Outputs) != 0 || m.balanceOf(m.uid) != before {
		t.Fatalf("失败: %+v 余额 %d→%d", fg, before, m.balanceOf(m.uid))
	}
	// 4xx（内容被拒）不换路由，错误原样带出
	rid := m.mustCreate(t, m.tok, map[string]any{"kind": "image", "model": "img1", "prompt": "reject-me"})
	rg := m.wait(t, m.tok, rid, "failed", "succeeded")
	if rg.Status != "failed" || !strings.Contains(rg.Error, "上游服务拒绝了这次请求") {
		t.Fatalf("被拒绝: %+v", rg)
	}
	// 重试：旧记录保留，新记录用同样参数
	c, b := m.call("POST", api5+"/generations/"+rid+"/retry", m.tok, nil)
	if c != 202 {
		t.Fatalf("retry: %d %s", c, b)
	}
	nid := jsonOf[struct{ ID string }](b).ID
	if nid == rid || m.get(t, m.tok, rid).Status != "failed" {
		t.Fatal("重试应创建新任务并保留旧任务")
	}
	ng := m.wait(t, m.tok, nid, "failed", "succeeded")
	if ng.Prompt != "reject-me" || ng.Model != "img1" {
		t.Fatalf("重试参数: %+v", ng)
	}
	// 进行中的任务不能重试
	bid := m.img(t, m.tok, "block-me please", nil)
	m.wait(t, m.tok, bid, "running")
	if c, b := m.call("POST", api5+"/generations/"+bid+"/retry", m.tok, nil); c != 409 || errCode(b) != "generation.not_finished" {
		t.Fatalf("进行中重试: %d %s", c, b)
	}
	// 取消：阻塞中的上游请求被中断；幂等；已成功的不能取消
	bal := m.balanceOf(m.uid)
	c, b = m.call("POST", api5+"/generations/"+bid+"/cancel", m.tok, nil)
	if c != 200 || jsonOf[struct{ Status string }](b).Status != "canceled" {
		t.Fatalf("cancel: %d %s", c, b)
	}
	if c, _ := m.call("POST", api5+"/generations/"+bid+"/cancel", m.tok, nil); c != 200 {
		t.Fatalf("重复取消应幂等: %d", c)
	}
	if c, b := m.call("POST", api5+"/generations/"+id+"/cancel", m.tok, nil); c != 409 || errCode(b) != "generation.not_cancelable" {
		t.Fatalf("取消已成功的: %d %s", c, b)
	}
	m.s.waitGenerations() // 等后台协程退出，确认它没有把状态改回去
	if g := m.get(t, m.tok, bid); g.Status != "canceled" || g.Credits != 0 || m.balanceOf(m.uid) != bal {
		t.Fatalf("取消后: %+v", g)
	}
	if v := jsonOf[struct{ Data []genT }](mustBody(m.call("GET", api5+"/generations?status=canceled", m.tok, nil))).Data; len(v) != 1 || v[0].ID != bid {
		t.Fatalf("status=canceled 过滤: %+v", v)
	}
	// 删除：记录与磁盘文件一起删除
	if _, err := os.Stat(filepath.Join(m.dir, id)); err != nil {
		t.Fatalf("文件应存在: %v", err)
	}
	if c, _ := m.call("DELETE", api5+"/generations/"+id, m.tok, nil); c != 204 {
		t.Fatalf("delete: %d", c)
	}
	if _, err := os.Stat(filepath.Join(m.dir, id)); !os.IsNotExist(err) {
		t.Fatalf("文件应被删除: %v", err)
	}
	if c, _ := m.call("GET", api5+"/generations/"+id, m.tok, nil); c != 404 {
		t.Fatalf("删除后: %d", c)
	}
	// 审计
	var n int
	_ = m.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action IN ('generation.create','generation.cancel','generation.delete')`).Scan(&n)
	if n < 6 {
		t.Fatalf("审计记录: %d", n)
	}
}

// ---------- 视频 ----------

func TestGenerationVideo(t *testing.T) {
	m := newMEnv(t)
	for _, tc := range []struct {
		params map[string]any
		field  string
	}{{map[string]any{"resolution": "4k"}, "resolution"}, {map[string]any{"aspectRatio": "1:1"}, "aspectRatio"}} {
		c, b := m.create(m.tok, map[string]any{"kind": "video", "model": "vid1", "prompt": "x", "params": tc.params})
		wantErr(t, "视频参数", c, b, 400, "generation.invalid")
		if jsonOf[struct{ Field string }](b).Field != tc.field {
			t.Fatalf("field: %s", b)
		}
	}
	start := m.balanceOf(m.uid)
	m.up.setHold(true)
	id := m.mustCreate(t, m.tok, map[string]any{"kind": "video", "model": "vid1", "prompt": "a runner at dawn",
		"params": map[string]any{"duration": 7, "resolution": "720p", "aspectRatio": "9:16", "seed": 5, "negativePrompt": "blur"}})
	// 轮询期间进度会写库
	deadline := time.Now().Add(5 * time.Second)
	var g genT
	for {
		g = m.get(t, m.tok, id)
		if g.Status == "running" && g.Progress > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("进度未更新: %+v", g)
		}
		time.Sleep(15 * time.Millisecond)
	}
	if g.Params["duration"] != float64(5) { // 7 秒夹取到最接近的 5
		t.Fatalf("时长夹取: %+v", g.Params)
	}
	m.up.setHold(false)
	g = m.wait(t, m.tok, id, "succeeded", "failed")
	if g.Status != "succeeded" || len(g.Outputs) != 1 || g.Credits != 5 || g.Progress != 100 {
		t.Fatalf("视频完成: %+v", g)
	}
	o := g.Outputs[0]
	if o.Mime != "video/mp4" || o.DurationSec != 5 || o.ThumbURL != nil || o.Size != int64(len(m.up.mp4)) {
		t.Fatalf("视频输出: %+v", o)
	}
	if start-m.balanceOf(m.uid) != 5 {
		t.Fatalf("扣费: %d", start-m.balanceOf(m.uid))
	}
	// 提交形状：参数文本
	var sub recReq
	for _, r := range m.up.rec.all() {
		if r.Path == "/good/contents/generations/tasks" && r.Method == "POST" {
			sub = r
		}
	}
	txt := sub.json()["content"].([]any)[0].(map[string]any)["text"].(string)
	for _, want := range []string{"a runner at dawn", "--ratio 9:16", "--dur 5", "--resolution 720p", "--seed 5", "Avoid: blur"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("提交文本缺少 %q: %q", want, txt)
		}
	}
	// Range 下载
	resp, body := m.rawGet(o.URL, m.tok, map[string]string{"Range": "bytes=10-109"})
	if resp.StatusCode != 206 || len(body) != 100 || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes 10-109/%d", len(m.up.mp4)) ||
		resp.Header.Get("Content-Type") != "video/mp4" || resp.Header.Get("Accept-Ranges") != "bytes" || !bytes.Equal(body, m.up.mp4[10:110]) {
		t.Fatalf("Range: %d %v", resp.StatusCode, resp.Header)
	}
	if resp, _ := m.rawGet(o.URL+"/thumb", m.tok, nil); resp.StatusCode != 404 {
		t.Fatalf("视频没有缩略图: %d", resp.StatusCode)
	}
	if resp, _ := m.rawGet(o.URL, m.tok, map[string]string{"Range": "bytes=99999-"}); resp.StatusCode != 416 {
		t.Fatalf("越界 Range: %d", resp.StatusCode)
	}

	// 上游返回失败：不扣费
	bal := m.balanceOf(m.uid)
	fid := m.mustCreate(t, m.tok, map[string]any{"kind": "video", "model": "vid1", "prompt": "failvid now"})
	fg := m.wait(t, m.tok, fid, "failed", "succeeded")
	if fg.Status != "failed" || !strings.Contains(fg.Error, "bad content") || m.balanceOf(m.uid) != bal {
		t.Fatalf("视频失败: %+v", fg)
	}

	// 超时：置为失败并通知上游取消
	videoMaxWait = 120 * time.Millisecond
	m.up.setHold(true)
	tid := m.mustCreate(t, m.tok, map[string]any{"kind": "video", "model": "vid1", "prompt": "never ends"})
	tg := m.wait(t, m.tok, tid, "failed", "succeeded")
	if tg.Status != "failed" || !strings.Contains(tg.Error, "超时") {
		t.Fatalf("超时: %+v", tg)
	}
	waitFor(t, "超时后取消上游任务", func() bool { return m.up.count("DELETE", "/good/contents/generations/tasks/") >= 1 })

	// 取消进行中的视频：通知上游
	videoMaxWait = 20 * time.Minute
	dels := m.up.count("DELETE", "/good/contents/generations/tasks/")
	cid := m.mustCreate(t, m.tok, map[string]any{"kind": "video", "model": "vid1", "prompt": "to cancel"})
	waitFor(t, "任务已提交", func() bool {
		var task *string
		_ = m.s.DB.QueryRow(context.Background(), `SELECT upstream_task_id FROM generations WHERE id=$1`, cid).Scan(&task)
		return task != nil
	})
	if c, _ := m.call("POST", api5+"/generations/"+cid+"/cancel", m.tok, nil); c != 200 {
		t.Fatalf("取消视频: %d", c)
	}
	waitFor(t, "取消上游任务", func() bool { return m.up.count("DELETE", "/good/contents/generations/tasks/") > dels })
	m.s.waitGenerations()
	if m.get(t, m.tok, cid).Status != "canceled" {
		t.Fatal("取消后状态")
	}

	// 提交阶段故障转移：bad 渠道优先
	mid := m.model(t, "vidfo", m.bad, map[string]any{"capabilities": []string{"video_gen"}, "media": vidMedia})
	m.routes(t, mid,
		map[string]any{"channelId": m.bad, "upstreamName": "bad-up", "priority": 10, "weight": 1},
		map[string]any{"channelId": m.good, "upstreamName": "good-up", "priority": 5, "weight": 1})
	m.up.setHold(false)
	vid := m.mustCreate(t, m.tok, map[string]any{"kind": "video", "model": "vidfo", "prompt": "fo"})
	if vg := m.wait(t, m.tok, vid, "succeeded", "failed"); vg.Status != "succeeded" {
		t.Fatalf("视频故障转移: %+v", vg)
	}
	// 参考图作首帧
	f1 := m.uploadPNG(t, m.tok)
	rid := m.mustCreate(t, m.tok, map[string]any{"kind": "video", "model": "vid1", "prompt": "from frame", "referenceFileIds": []string{f1}})
	m.wait(t, m.tok, rid, "succeeded", "failed")
	var last recReq
	for _, r := range m.up.rec.all() {
		if r.Path == "/good/contents/generations/tasks" && r.Method == "POST" {
			last = r
		}
	}
	if c := last.json()["content"].([]any); len(c) != 2 || c[1].(map[string]any)["role"] != "first_frame" {
		t.Fatalf("首帧: %s", last.Body)
	}
}

// ---------- 计费、套餐、默认模型 ----------

func TestGenerationBillingPlanAndDefaults(t *testing.T) {
	m := newMEnv(t)
	bTok, bID := m.secondUser(t, "b@x.com", false)
	// 余额不足：按预计费用预检
	c, b := m.create(bTok, map[string]any{"kind": "image", "model": "img1", "prompt": "x"})
	wantErr(t, "余额不足", c, b, 402, "billing.insufficient")
	m.grant(t, bID, 1)
	if c, b = m.create(bTok, map[string]any{"kind": "image", "model": "img1", "prompt": "x", "params": map[string]any{"n": 1}}); c != 402 { // 1 张需要 2 积分
		t.Fatalf("1 积分不够 1 张: %d %s", c, b)
	}
	m.grant(t, bID, 5)
	if id := m.mustCreate(t, bTok, map[string]any{"kind": "image", "model": "img1", "prompt": "x"}); m.wait(t, bTok, id, "succeeded").Credits != 2 {
		t.Fatal("扣费 2")
	}
	// 免费模型（无 unitPrice）不需要积分
	m.model(t, "imgfree", m.good, map[string]any{"capabilities": []string{"image_gen"}, "media": map[string]any{"adapter": "openai_images"}})
	cTok, _ := m.secondUser(t, "c@x.com", false)
	if id := m.mustCreate(t, cTok, map[string]any{"kind": "image", "model": "imgfree", "prompt": "free"}); m.wait(t, cTok, id, "succeeded").Credits != 0 {
		t.Fatal("免费模型")
	}

	// 套餐开关：imageGen / videoGen
	pid := m.mkPlan(t, map[string]any{"name": "Off", "isDefault": true, "features": map[string]any{"imageGen": false, "videoGen": false}})
	c, b = m.create(m.tok, map[string]any{"kind": "image", "model": "img1", "prompt": "x"})
	wantErr(t, "imageGen 关闭", c, b, 403, "plan.feature_disabled")
	if jsonOf[struct{ Feature string }](b).Feature != "imageGen" {
		t.Fatalf("feature: %s", b)
	}
	c, b = m.create(m.tok, map[string]any{"kind": "video", "model": "vid1", "prompt": "x"})
	wantErr(t, "videoGen 关闭", c, b, 403, "plan.feature_disabled")
	if jsonOf[struct{ Feature string }](b).Feature != "videoGen" {
		t.Fatalf("feature: %s", b)
	}
	mp := m.mePlan(t, m.tok)
	if mp.Features["imageGen"] || mp.Features["videoGen"] || !mp.Features["webSearch"] {
		t.Fatalf("/me/plan features: %+v", mp.Features)
	}
	// 每日次数
	m.patchPlan(t, pid, map[string]any{"features": map[string]any{"imageGen": true, "videoGen": true}, "limits": map[string]any{"maxGenerationsPerDay": 2}})
	m.wait(t, m.tok, m.img(t, m.tok, "one", nil), "succeeded")
	m.wait(t, m.tok, m.img(t, m.tok, "two", nil), "succeeded")
	c, b = m.create(m.tok, map[string]any{"kind": "image", "model": "img1", "prompt": "three"})
	wantErr(t, "每日上限", c, b, 403, "plan.limit_reached")
	if r := jsonOf[struct {
		Limit string
		Max   int
	}](b); r.Limit != "maxGenerationsPerDay" || r.Max != 2 {
		t.Fatalf("limit 字段: %s", b)
	}
	// 失败的不占每日次数
	_, pb := m.call("GET", api5+"/me/plan", m.tok, nil)
	usage := jsonOf[struct {
		Usage struct {
			GenerationsToday int
			MediaStorageMB   float64
		}
		Limits map[string]int
	}](pb)
	if usage.Usage.GenerationsToday != 2 || usage.Limits["maxGenerationsPerDay"] != 2 || usage.Usage.MediaStorageMB <= 0 {
		t.Fatalf("/me/plan usage: %s", pb)
	}
	// 总容量
	m.patchPlan(t, pid, map[string]any{"limits": map[string]any{"maxGenerationsPerDay": 0, "maxMediaStorageMB": 1}})
	_, _ = m.s.DB.Exec(context.Background(), `UPDATE generation_outputs SET size=3145728 WHERE idx=0 AND generation_id IN (SELECT id FROM generations WHERE user_id=$1)`, m.uid)
	c, b = m.create(m.tok, map[string]any{"kind": "image", "model": "img1", "prompt": "x"})
	wantErr(t, "容量上限", c, b, 403, "plan.limit_reached")
	if jsonOf[struct{ Limit string }](b).Limit != "maxMediaStorageMB" {
		t.Fatalf("limit: %s", b)
	}
	_, pb = m.call("GET", api5+"/me/plan", m.tok, nil)
	if got := jsonOf[struct {
		Usage struct{ MediaStorageMB float64 }
	}](pb).Usage.MediaStorageMB; got < 5.9 || got > 6.1 {
		t.Fatalf("mediaStorageMB: %v", got)
	}
	m.patchPlan(t, pid, map[string]any{"limits": map[string]any{"maxMediaStorageMB": 0}})
	// 并发：图片与视频共用套餐并发计数
	m.patchPlan(t, pid, map[string]any{"concurrency": 1})
	bid := m.img(t, m.tok, "block-me", nil)
	m.wait(t, m.tok, bid, "running")
	c, b = m.create(m.tok, map[string]any{"kind": "video", "model": "vid1", "prompt": "x"})
	wantErr(t, "并发", c, b, 429, "plan.concurrency")
	m.call("POST", api5+"/generations/"+bid+"/cancel", m.tok, nil)
	m.s.waitGenerations()
	m.wait(t, m.tok, m.mustCreate(t, m.tok, map[string]any{"kind": "video", "model": "vid1", "prompt": "after"}), "succeeded") // 释放后可提交
	// 管理端接受新字段并校验
	if c, b := m.patchPlan(t, pid, map[string]any{"limits": map[string]any{"maxGenerationsPerDay": -1}}); c != 400 || errCode(b) != "plan.invalid" {
		t.Fatalf("非法 limit: %d %s", c, b)
	}
	if c, b := m.patchPlan(t, pid, map[string]any{"features": map[string]any{"imageGeneration": true}}); c != 400 {
		t.Fatalf("未知开关: %d %s", c, b)
	}
	np := jsonOf[struct {
		Limits   map[string]int
		Features map[string]bool
	}](mustBody(m.call("POST", api5+"/platform/plans", m.tok, map[string]any{"name": "New", "limits": map[string]any{"maxGenerationsPerDay": 7, "maxMediaStorageMB": 9}, "features": map[string]any{"videoGen": false}})))
	if np.Limits["maxGenerationsPerDay"] != 7 || np.Limits["maxMediaStorageMB"] != 9 || np.Features["videoGen"] || !np.Features["imageGen"] {
		t.Fatalf("创建套餐: %+v", np)
	}

	// 默认模型
	m.model(t, "chat1", m.good, nil)
	tok := m.tok
	set := func(v map[string]any) (int, []byte) {
		return m.call("PUT", api5+"/me/preferences", tok, map[string]any{"defaultModels": v})
	}
	if c, b := set(map[string]any{"image": "chat1"}); c != 400 {
		t.Fatalf("聊天模型不能作为图片默认: %d %s", c, b)
	}
	if c, _ := set(map[string]any{"image": "vid1"}); c != 400 {
		t.Fatal("视频模型不能作为图片默认")
	}
	if c, _ := set(map[string]any{"video": "img1"}); c != 400 {
		t.Fatal("图片模型不能作为视频默认")
	}
	if c, _ := set(map[string]any{"chat": "img1"}); c != 400 {
		t.Fatal("图片模型不能作为聊天默认")
	}
	if c, b := set(map[string]any{"image": "imgfree", "video": "vid1"}); c != 204 && c != 200 {
		t.Fatalf("设置默认: %d %s", c, b)
	}
	dm := jsonOf[map[string]map[string]string](mustBody(m.call("GET", api5+"/me/default-models", tok, nil)))
	if dm["image"]["model"] != "imgfree" || dm["image"]["source"] != "user" || dm["video"]["model"] != "vid1" || dm["chat"]["model"] == "" {
		t.Fatalf("/me/default-models: %+v", dm)
	}
	id := m.mustCreate(t, tok, map[string]any{"kind": "image", "prompt": "uses my default"})
	if g := m.wait(t, tok, id, "succeeded"); g.Model != "imgfree" {
		t.Fatalf("应使用用户默认图片模型: %+v", g)
	}
	// 平台默认
	if c, b := m.call("PUT", api5+"/platform/settings/defaults", tok, map[string]string{"image": "chat1"}); c != 400 {
		t.Fatalf("平台默认校验: %d %s", c, b)
	}
	if c, b := m.call("PUT", api5+"/platform/settings/defaults", tok, map[string]string{"image": "img1", "video": "vid1"}); c != 204 {
		t.Fatalf("平台默认: %d %s", c, b)
	}
	if d := bootstrapOf(m.env)["defaults"].(map[string]any); d["image"] != "img1" || d["video"] != "vid1" {
		t.Fatalf("bootstrap.defaults: %+v", d)
	}
	set(map[string]any{"image": ""}) // 清除用户设置 → 平台默认
	if dm = jsonOf[map[string]map[string]string](mustBody(m.call("GET", api5+"/me/default-models", tok, nil))); dm["image"]["model"] != "img1" || dm["image"]["source"] != "platform" {
		t.Fatalf("平台默认生效: %+v", dm["image"])
	}
}

// ---------- 分享与访问 ----------

func TestGenerationShareAndAccess(t *testing.T) {
	m := newMEnv(t)
	bTok, bID := m.secondUser(t, "b@x.com", true) // B 与 A 同组织
	cTok, _ := m.secondUser(t, "c@x.com", false)  // C 在别的组织
	_ = cTok
	id := m.img(t, m.tok, "shared picture", map[string]any{"n": 1})
	g := m.wait(t, m.tok, id, "succeeded")
	o := g.Outputs[0]

	if v := jsonOf[struct{ Data []genT }](mustBody(m.call("GET", api5+"/generations?scope=shared", bTok, nil))).Data; len(v) != 0 {
		t.Fatalf("未分享前: %d", len(v))
	}
	// 分享校验
	if c, b := m.call("POST", api5+"/generations/"+id+"/share", m.tok, map[string]any{"email": "a@x.com"}); c != 400 || errCode(b) != "generation.share_self" {
		t.Fatalf("分享给自己: %d %s", c, b)
	}
	if c, b := m.call("POST", api5+"/generations/"+id+"/share", m.tok, map[string]any{"email": "c@x.com"}); c != 404 || errCode(b) != "generation.user_not_found" {
		t.Fatalf("分享给其它组织: %d %s", c, b)
	}
	if c, _ := m.call("POST", api5+"/generations/"+id+"/share", m.tok, map[string]any{"email": "nobody@x.com"}); c != 404 {
		t.Fatalf("分享给不存在的人: %d", c)
	}
	if c, _ := m.call("POST", api5+"/generations/"+id+"/share", m.tok, map[string]any{"email": ""}); c != 400 {
		t.Fatalf("空邮箱: %d", c)
	}
	c, b := m.call("POST", api5+"/generations/"+id+"/share", m.tok, map[string]any{"email": "B@x.com"})
	sh := jsonOf[struct{ ID, Email string }](b)
	if c != 200 || sh.ID == "" || sh.Email != "b@x.com" {
		t.Fatalf("分享: %d %s", c, b)
	}
	_, b = m.call("POST", api5+"/generations/"+id+"/share", m.tok, map[string]any{"email": "b@x.com"})
	if jsonOf[struct{ ID string }](b).ID != sh.ID { // 幂等
		t.Fatalf("重复分享应幂等: %s", b)
	}
	var cnt int
	_ = m.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM generation_shares`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("分享记录数: %d", cnt)
	}
	// 被分享者：可读、可下载（含 Range）、看不到花费，不能改动
	bg := m.get(t, bTok, id)
	if !bg.Shared || bg.ShareID != sh.ID || bg.Owner["email"] != "a@x.com" || bg.Credits != 0 || len(bg.Outputs) != 1 {
		t.Fatalf("被分享者视图: %+v", bg)
	}
	if resp, body := m.rawGet(o.URL, bTok, map[string]string{"Range": "bytes=0-7"}); resp.StatusCode != 206 || len(body) != 8 {
		t.Fatalf("B 下载 Range: %d", resp.StatusCode)
	}
	if resp, _ := m.rawGet(*o.ThumbURL, bTok, nil); resp.StatusCode != 200 {
		t.Fatalf("B 缩略图: %d", resp.StatusCode)
	}
	shared := jsonOf[struct{ Data []genT }](mustBody(m.call("GET", api5+"/generations?scope=shared", bTok, nil))).Data
	if len(shared) != 1 || shared[0].ID != id || !shared[0].Shared || shared[0].ShareID != sh.ID {
		t.Fatalf("shared 列表: %+v", shared)
	}
	if v := jsonOf[struct{ Data []genT }](mustBody(m.call("GET", api5+"/generations", bTok, nil))).Data; len(v) != 0 {
		t.Fatal("mine 不含被分享的")
	}
	for _, ep := range [][2]string{{"POST", "/cancel"}, {"POST", "/retry"}, {"DELETE", ""}, {"POST", "/share"}, {"GET", "/shares"}} {
		if c, _ := m.call(ep[0], api5+"/generations/"+id+ep[1], bTok, map[string]any{"email": "c@x.com"}); c != 404 {
			t.Fatalf("B %s%s: %d", ep[0], ep[1], c)
		}
	}
	// B 复制成自己的文件
	c, b = m.call("POST", api5+"/generations/"+id+"/outputs/0/to-file", bTok, nil)
	bf := jsonOf[struct{ ID string }](b)
	if c != 201 || bf.ID == "" {
		t.Fatalf("B to-file: %d %s", c, b)
	}
	if resp, _ := m.rawGet(api5+"/files/"+bf.ID, bTok, nil); resp.StatusCode != 200 {
		t.Fatal("B 的文件")
	}
	if resp, _ := m.rawGet(api5+"/files/"+bf.ID, m.tok, nil); resp.StatusCode != 404 {
		t.Fatal("A 不能读 B 的文件")
	}
	// 所有者查看分享列表并撤销
	sl := jsonOf[struct{ Data []struct{ ID, Email string } }](mustBody(m.call("GET", api5+"/generations/"+id+"/shares", m.tok, nil)))
	if len(sl.Data) != 1 || sl.Data[0].Email != "b@x.com" {
		t.Fatalf("shares: %+v", sl)
	}
	if c, _ := m.call("DELETE", api5+"/generations/"+id+"/share/"+sh.ID, m.tok, nil); c != 204 {
		t.Fatalf("撤销: %d", c)
	}
	if c, _ := m.call("GET", api5+"/generations/"+id, bTok, nil); c != 404 {
		t.Fatalf("撤销后 B 应 404: %d", c)
	}
	if c, _ := m.call("DELETE", api5+"/generations/"+id+"/share/"+sh.ID, m.tok, nil); c != 404 {
		t.Fatalf("重复撤销: %d", c)
	}
	// 接收方自己移除
	_, b = m.call("POST", api5+"/generations/"+id+"/share", m.tok, map[string]any{"email": "b@x.com"})
	sh2 := jsonOf[struct{ ID string }](b).ID
	if c, _ := m.call("DELETE", api5+"/generations/"+id+"/share/"+sh2, bTok, nil); c != 204 {
		t.Fatalf("接收方移除: %d", c)
	}
	if c, _ := m.call("GET", api5+"/generations/"+id, bTok, nil); c != 404 {
		t.Fatal("移除后")
	}
	// 他人（C）不能撤销别人的分享
	_, b = m.call("POST", api5+"/generations/"+id+"/share", m.tok, map[string]any{"email": "b@x.com"})
	sh3 := jsonOf[struct{ ID string }](b).ID
	if c, _ := m.call("DELETE", api5+"/generations/"+id+"/share/"+sh3, cTok, nil); c != 404 {
		t.Fatalf("C 撤销: %d", c)
	}
	// 删除记录后分享随之消失，B 的组织成员资格不影响
	_ = bID
	if c, _ := m.call("DELETE", api5+"/generations/"+id, m.tok, nil); c != 204 {
		t.Fatal("删除")
	}
	_ = m.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM generation_shares`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("分享应级联删除: %d", cnt)
	}
}

// ---------- 管理端 ----------

func TestGenerationAdmin(t *testing.T) {
	m := newMEnv(t)
	bTok, bID := m.secondUser(t, "b@x.com", false)
	m.grant(t, bID, 100)
	aid := m.img(t, m.tok, "admin one", nil)
	m.wait(t, m.tok, aid, "succeeded")
	bid := m.img(t, bTok, "user b", map[string]any{"n": 2})
	m.wait(t, bTok, bid, "succeeded")
	fid := m.mustCreate(t, bTok, map[string]any{"kind": "image", "model": "img1", "prompt": "reject-me"})
	m.wait(t, bTok, fid, "failed")
	vid := m.mustCreate(t, bTok, map[string]any{"kind": "video", "model": "vid1", "prompt": "vv"})
	m.wait(t, bTok, vid, "succeeded")

	type lt struct {
		Data       []genT
		NextCursor *string
	}
	list := func(q string) lt {
		c, b := m.call("GET", api5+"/platform/generations"+q, m.tok, nil)
		if c != 200 {
			t.Fatalf("admin list %s: %d %s", q, c, b)
		}
		return jsonOf[lt](b)
	}
	all := list("")
	if len(all.Data) != 4 {
		t.Fatalf("全站记录: %d", len(all.Data))
	}
	var one genT
	for _, it := range all.Data {
		if it.ID == bid {
			one = it
		}
	}
	if one.UserEmail != "b@x.com" || one.Credits != 4 || one.DurationSec == nil || one.Status != "succeeded" {
		t.Fatalf("管理端字段: %+v", one)
	}
	if v := list("?status=failed").Data; len(v) != 1 || v[0].ID != fid || v[0].Error == "" {
		t.Fatalf("status=failed: %+v", v)
	}
	if v := list("?kind=video").Data; len(v) != 1 || v[0].ID != vid {
		t.Fatalf("kind=video: %+v", v)
	}
	if v := list("?userId=" + m.uid).Data; len(v) != 1 || v[0].ID != aid {
		t.Fatalf("userId: %+v", v)
	}
	if v := list("?model=vid1").Data; len(v) != 1 {
		t.Fatalf("model: %+v", v)
	}
	p1 := list("?limit=3")
	if len(p1.Data) != 3 || p1.NextCursor == nil {
		t.Fatalf("分页: %+v", p1)
	}
	if p2 := list("?limit=3&cursor=" + *p1.NextCursor); len(p2.Data) != 1 || p2.NextCursor != nil {
		t.Fatalf("第二页: %+v", p2)
	}
	for _, q := range []string{"?status=x", "?kind=x", "?userId=zzz", "?cursor=!"} {
		if c, _ := m.call("GET", api5+"/platform/generations"+q, m.tok, nil); c != 400 {
			t.Fatalf("%s: %d", q, c)
		}
	}
	// 权限
	for _, p := range []string{"/platform/generations", "/platform/generations/stats"} {
		if c, _ := m.call("GET", api5+p, bTok, nil); c != 403 {
			t.Fatalf("非管理员 %s: %d", p, c)
		}
	}
	if c, _ := m.call("DELETE", api5+"/platform/generations/"+bid, bTok, nil); c != 403 {
		t.Fatal("非管理员删除")
	}
	// 统计
	st := jsonOf[struct {
		Days int
		Data []struct {
			Date, Model, Kind        string
			Total, Succeeded, Failed int
			SuccessRate              float64
			Credits                  int64
		}
		Totals struct {
			Total, Succeeded, Failed int
			SuccessRate              float64
			Credits                  int64
		}
	}](mustBody(m.call("GET", api5+"/platform/generations/stats?days=3", m.tok, nil)))
	if st.Days != 3 || st.Totals.Total != 4 || st.Totals.Succeeded != 3 || st.Totals.Failed != 1 || st.Totals.Credits != 2+4+5 {
		t.Fatalf("统计: %+v", st)
	}
	var img1 int
	for _, r := range st.Data {
		if r.Model == "img1" {
			img1 += r.Total
			if r.Date != time.Now().UTC().Format("2006-01-02") && r.Date != time.Now().UTC().Add(-time.Minute).Format("2006-01-02") {
				t.Fatalf("日期: %s", r.Date)
			}
			if r.Total == 3 && (r.Succeeded != 2 || r.Failed != 1 || r.SuccessRate < 0.66 || r.SuccessRate > 0.67) {
				t.Fatalf("img1 成功率: %+v", r)
			}
		}
	}
	if img1 != 3 {
		t.Fatalf("img1 次数: %d", img1)
	}
	// 删除
	if _, err := os.Stat(filepath.Join(m.dir, bid)); err != nil {
		t.Fatal(err)
	}
	if c, _ := m.call("DELETE", api5+"/platform/generations/"+bid, m.tok, nil); c != 204 {
		t.Fatal("管理员删除")
	}
	if _, err := os.Stat(filepath.Join(m.dir, bid)); !os.IsNotExist(err) {
		t.Fatal("文件应被删除")
	}
	if c, _ := m.call("DELETE", api5+"/platform/generations/"+bid, m.tok, nil); c != 404 {
		t.Fatal("重复删除")
	}
	if c, _ := m.call("GET", api5+"/generations/"+bid, bTok, nil); c != 404 {
		t.Fatal("用户侧也应消失")
	}
	var n int
	_ = m.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action='generation.delete' AND detail->>'by'='admin'`).Scan(&n)
	if n != 1 {
		t.Fatalf("审计: %d", n)
	}
}

// ---------- 重启恢复 ----------

func TestGenerationRecovery(t *testing.T) {
	m := newMEnv(t)
	ctx := context.Background()
	// 1) 排队中 / 运行中的图片：置为失败
	var imgID, vidNoTask string
	_ = m.s.DB.QueryRow(ctx, `INSERT INTO generations (org_id,user_id,kind,model_slug,prompt,status) VALUES ($1,$2,'image','img1','x','running') RETURNING id::text`, m.orgID, m.uid).Scan(&imgID)
	_ = m.s.DB.QueryRow(ctx, `INSERT INTO generations (org_id,user_id,kind,model_slug,prompt,status) VALUES ($1,$2,'video','vid1','x','queued') RETURNING id::text`, m.orgID, m.uid).Scan(&vidNoTask)
	// 2) 已有上游任务 id 的视频：继续轮询
	m.up.setHold(true)
	vid := m.mustCreate(t, m.tok, map[string]any{"kind": "video", "model": "vid1", "prompt": "survive restart"})
	waitFor(t, "任务已提交", func() bool {
		var task *string
		_ = m.s.DB.QueryRow(ctx, `SELECT upstream_task_id FROM generations WHERE id=$1`, vid).Scan(&task)
		return task != nil
	})
	// 模拟进程退出：结束后台协程但不改状态
	cf, _ := m.s.genCancels.Load(vid)
	cf.(context.CancelFunc)()
	m.s.waitGenerations()
	if g := m.get(t, m.tok, vid); g.Status != "running" {
		t.Fatalf("中断前状态: %s", g.Status)
	}
	m.up.setHold(false)
	m.s.recoverGenerations(ctx)
	if g := m.get(t, m.tok, imgID); g.Status != "failed" || g.Error != "服务重启，任务中断" {
		t.Fatalf("图片应置失败: %+v", g)
	}
	if g := m.get(t, m.tok, vidNoTask); g.Status != "failed" || g.Error != "服务重启，任务中断" {
		t.Fatalf("没有上游任务的视频应置失败: %+v", g)
	}
	g := m.wait(t, m.tok, vid, "succeeded", "failed")
	if g.Status != "succeeded" || len(g.Outputs) != 1 || g.Credits != 5 {
		t.Fatalf("视频应继续并完成: %+v", g)
	}
}

// ---------- 对话工具 ----------

type chatUp struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []map[string]any
}

func newChatUp(t *testing.T) *chatUp {
	u := &chatUp{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		u.mu.Lock()
		u.reqs = append(u.reqs, body)
		u.mu.Unlock()
		if stream, _ := body["stream"].(bool); !stream {
			writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "pong"}}}})
			return
		}
		tools := map[string]bool{}
		for _, t := range toolNamesOf(body) {
			tools[t] = true
		}
		lastUser, hasTool := "", false
		for _, mm := range body["messages"].([]any) {
			mmm := mm.(map[string]any)
			if mmm["role"] == "tool" {
				hasTool = true
			}
			if mmm["role"] == "user" {
				if s, ok := mmm["content"].(string); ok {
					lastUser = s
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s) }
		call := func(name, args string) {
			send(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"%s","arguments":%q}}]}}]}`, name, args))
			send(`{"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":1}}`)
			fmt.Fprint(w, "data: [DONE]\n\n")
		}
		switch {
		case !hasTool && tools["generate_image"] && strings.Contains(lastUser, "drawit"):
			call("generate_image", `{"prompt":"a red fox","n":1,"aspectRatio":"16:9"}`)
		case !hasTool && tools["generate_video"] && strings.Contains(lastUser, "makevid"):
			call("generate_video", `{"prompt":"waves","duration":5}`)
		default:
			send(`{"choices":[{"delta":{"content":"好的"}}]}`)
			send(`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
			fmt.Fprint(w, "data: [DONE]\n\n")
		}
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func toolNamesOf(body map[string]any) []string {
	var out []string
	ts, _ := body["tools"].([]any)
	for _, t := range ts {
		if f, _ := t.(map[string]any)["function"].(map[string]any); f != nil {
			out = append(out, f["name"].(string))
		}
	}
	return out
}

func (u *chatUp) last() map[string]any {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.reqs[len(u.reqs)-1]
}

func (u *chatUp) toolResult() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	for i := len(u.reqs) - 1; i >= 0; i-- {
		for _, mm := range u.reqs[i]["messages"].([]any) {
			if m := mm.(map[string]any); m["role"] == "tool" {
				s, _ := m["content"].(string)
				return s
			}
		}
	}
	return ""
}

func TestGenerationChatTools(t *testing.T) {
	m := newMEnv(t)
	cu := newChatUp(t)
	chCh := m.channel(t, "chat-up", cu.srv.URL)
	m.model(t, "chat1", chCh, nil)
	oldWait := toolImageWait
	t.Cleanup(func() { toolImageWait = oldWait })

	send := func(chat, text string) string {
		c, b := m.call("POST", api5+"/chats/"+chat+"/messages", m.tok, map[string]any{"text": text, "model": "chat1"})
		if c != 200 {
			t.Fatalf("发送: %d %s", c, b)
		}
		return string(b)
	}
	chat := newChat5(m.env, m.tok)
	out := send(chat, "drawit please")
	if !strings.Contains(out, "event: tool.call") || strings.Count(out, "event: media") != 2 {
		t.Fatalf("应有 tool.call 与两次 media 事件: %s", out)
	}
	var running, done bool
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"generationId"`) {
			var ev map[string]string
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev)
			if ev["kind"] != "image" || ev["generationId"] == "" {
				t.Fatalf("media 事件: %v", ev)
			}
			running = running || ev["status"] == "running"
			done = done || ev["status"] == "succeeded"
		}
	}
	if !running || !done {
		t.Fatalf("media 事件应先 running 后 succeeded: %s", out)
	}
	if !strings.Contains(out, "event: message.end") || strings.Contains(out, "event: error") {
		t.Fatalf("回复应正常结束: %s", out)
	}
	tr := cu.toolResult()
	var tres struct {
		GenerationID string
		Status       string
		Outputs      []struct {
			Idx int
			URL string
		}
		Note string
	}
	if json.Unmarshal([]byte(tr), &tres) != nil || tres.Status != "succeeded" || len(tres.Outputs) != 1 || !strings.Contains(tres.Note, "不要在回复里重复链接") ||
		!strings.HasSuffix(tres.Outputs[0].URL, "/generations/"+tres.GenerationID+"/outputs/0") {
		t.Fatalf("工具结果: %s", tr)
	}
	// 生成记录挂在该对话下；消息 content 持久化 media
	g := m.get(t, m.tok, tres.GenerationID)
	if g.Status != "succeeded" || g.ChatID == nil || *g.ChatID != chat || g.Params["aspectRatio"] != "16:9" || g.Credits != 2 {
		t.Fatalf("生成记录: %+v", g)
	}
	cj := jsonOf[struct {
		Messages []struct {
			Role    string
			Content struct {
				Media []struct{ GenerationID, Kind string }
			}
		}
	}](mustBody(m.call("GET", api5+"/chats/"+chat, m.tok, nil)))
	found := false
	for _, mm := range cj.Messages {
		if mm.Role == "assistant" && len(mm.Content.Media) == 1 && mm.Content.Media[0].GenerationID == tres.GenerationID && mm.Content.Media[0].Kind == "image" {
			found = true
		}
	}
	if !found {
		t.Fatalf("content.media 未持久化: %+v", cj)
	}
	// 系统提示里有工具说明
	hasGuide := false
	for _, rq := range cu.reqs {
		hasGuide = hasGuide || strings.Contains(systemOf(rq), "generate_image")
	}
	if !hasGuide {
		t.Fatal("系统提示应包含工具说明")
	}

	// 视频：异步，立即返回，不等待
	m.up.setHold(true)
	chat2 := newChat5(m.env, m.tok)
	out = send(chat2, "makevid please")
	tr = cu.toolResult()
	var vres struct{ GenerationID, Status, Note string }
	if json.Unmarshal([]byte(tr), &vres) != nil || vres.Status != "running" || !strings.Contains(vres.Note, "后台生成") || strings.Count(out, "event: media") != 1 || !strings.Contains(out, `"kind":"video"`) {
		t.Fatalf("视频工具: %s / %s", tr, out)
	}
	vg := m.get(t, m.tok, vres.GenerationID)
	if vg.Kind != "video" || (vg.Status != "queued" && vg.Status != "running") || vg.ChatID == nil || *vg.ChatID != chat2 {
		t.Fatalf("视频记录: %+v", vg)
	}
	m.up.setHold(false)
	if vg = m.wait(t, m.tok, vres.GenerationID, "succeeded"); len(vg.Outputs) != 1 {
		t.Fatalf("视频完成: %+v", vg)
	}

	// 超时：返回 running 与 generationId，生成继续在后台
	toolImageWait = 150 * time.Millisecond
	chat3 := newChat5(m.env, m.tok)
	gate := make(chan struct{})
	m.up.setGate(gate)
	send(chat3, "drawit slowly")
	var sres struct{ GenerationID, Status, Note string }
	if json.Unmarshal([]byte(cu.toolResult()), &sres); sres.Status != "running" || sres.GenerationID == "" || !strings.Contains(sres.Note, "图库") {
		t.Fatalf("超时结果: %s", cu.toolResult())
	}
	m.up.openGate()
	if sg := m.wait(t, m.tok, sres.GenerationID, "succeeded"); len(sg.Outputs) != 1 {
		t.Fatalf("后台完成: %+v", sg)
	}
	toolImageWait = oldWait

	// 工具失败：生成失败 → 工具返回错误，对话照常结束
	m.model(t, "imgbad", m.bad, map[string]any{"capabilities": []string{"image_gen"}, "media": imgMedia})
	m.call("PUT", api5+"/me/preferences", m.tok, map[string]any{"defaultModels": map[string]any{"image": "imgbad"}})
	chat4 := newChat5(m.env, m.tok)
	out = send(chat4, "drawit fail")
	if !strings.Contains(out, "event: tool.result") || !strings.Contains(out, `"status":"failed"`) || !strings.Contains(out, "图片生成失败") {
		t.Fatalf("失败路径: %s", out)
	}

	// 不注册：临时对话、套餐关闭、没有默认模型
	m.call("PUT", api5+"/me/preferences", m.tok, map[string]any{"defaultModels": map[string]any{"image": ""}})
	var tmp string
	_ = m.s.DB.QueryRow(context.Background(), `INSERT INTO chats (org_id,user_id,title,is_temporary) VALUES ($1,$2,'t',true) RETURNING id::text`, m.orgID, m.uid).Scan(&tmp)
	send(tmp, "hello")
	if tn := toolNamesOf(cu.last()); strings.Join(tn, ",") != "web_fetch" {
		t.Fatalf("临时对话不应有媒体工具（只有 web_fetch）: %v", tn)
	}
	send(newChat5(m.env, m.tok), "hello")
	if tn := toolNamesOf(cu.last()); !contains(tn, "generate_image") || !contains(tn, "generate_video") {
		t.Fatalf("普通对话应有媒体工具: %v", tn)
	}
	pid := m.mkPlan(t, map[string]any{"name": "NoMedia", "isDefault": true, "features": map[string]any{"imageGen": false}})
	send(newChat5(m.env, m.tok), "hello")
	if tn := toolNamesOf(cu.last()); contains(tn, "generate_image") || !contains(tn, "generate_video") {
		t.Fatalf("imageGen 关闭只去掉图片工具: %v", tn)
	}
	m.patchPlan(t, pid, map[string]any{"features": map[string]any{"imageGen": true, "videoGen": false}})
	send(newChat5(m.env, m.tok), "hello")
	if tn := toolNamesOf(cu.last()); !contains(tn, "generate_image") || contains(tn, "generate_video") {
		t.Fatalf("videoGen 关闭只去掉视频工具: %v", tn)
	}
	m.s.DB.Exec(context.Background(), `UPDATE models SET enabled=false WHERE 'image_gen' = ANY(capabilities)`)
	send(newChat5(m.env, m.tok), "hello")
	if tn := toolNamesOf(cu.last()); contains(tn, "generate_image") {
		t.Fatalf("没有图片模型时不应注册: %v", tn)
	}
}
