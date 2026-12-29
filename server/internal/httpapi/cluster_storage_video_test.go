package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewVideoAdaptersSubmitPollFetch(t *testing.T) {
	// 1. Gemini Veo (:predictLongRunning -> poll operation -> fetch with x-goog-api-key)
	var veoSrv *httptest.Server
	veoSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "veo-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, ":predictLongRunning"):
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/veo-op-1"})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/operations/veo-op-1"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"done": true,
				"response": map[string]any{
					"generateVideoResponse": map[string]any{
						"generatedSamples": []any{
							map[string]any{"video": map[string]any{"uri": veoSrv.URL + "/download/veo.mp4"}},
						},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/download/veo.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("fake-veo-mp4"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer veoSrv.Close()

	veoCfg := &mediaCfg{Adapter: adapterGeminiVeo, Durations: []int{4, 8}, Resolutions: []string{"720p", "1080p"}}
	if err := veoCfg.validate(); err != nil {
		t.Fatalf("veo validate: %v", err)
	}
	cl := &mediaClient{base: veoSrv.URL, key: "veo-key", allowPrivate: true, cfg: veoCfg}
	tid, err := cl.submitVideo(context.Background(), videoReq{Model: "veo-3", Prompt: "a cat in space", Duration: 8, AspectRatio: "16:9"})
	if err != nil || tid != "operations/veo-op-1" {
		t.Fatalf("veo submit: tid=%q err=%v", tid, err)
	}
	st, err := cl.pollVideo(context.Background(), tid)
	if err != nil || st.Status != "succeeded" || st.URL == "" {
		t.Fatalf("veo poll: st=%+v err=%v", st, err)
	}
	rc, ct, err := cl.fetchVideo(context.Background(), tid, st)
	if err != nil || ct != "video/mp4" {
		t.Fatalf("veo fetch: ct=%q err=%v", ct, err)
	}
	body, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(body) != "fake-veo-mp4" {
		t.Fatalf("veo body=%q", string(body))
	}

	// 2. Kling Videos (text2video + poll + fetch)
	var klingSrv *httptest.Server
	klingSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/videos/text2video":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"task_id": "kling-99"}})
		case r.Method == http.MethodGet && r.URL.Path == "/videos/text2video/kling-99":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"task_status": "succeed",
					"task_result": map[string]any{
						"videos": []any{map[string]any{"url": klingSrv.URL + "/v.mp4", "duration": "5.0"}},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("fake-kling-mp4"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer klingSrv.Close()

	klingCl := &mediaClient{base: klingSrv.URL, key: "kling-key", allowPrivate: true, cfg: &mediaCfg{Adapter: adapterKlingVideos}}
	ktid, err := klingCl.submitVideo(context.Background(), videoReq{Model: "kling-v2-6", Prompt: "sunrise", Duration: 5, Resolution: "1080p"})
	if err != nil || ktid != "text2video:kling-99" {
		t.Fatalf("kling submit: tid=%q err=%v", ktid, err)
	}
	kst, err := klingCl.pollVideo(context.Background(), ktid)
	if err != nil || kst.Status != "succeeded" || kst.Duration != 5 {
		t.Fatalf("kling poll: st=%+v err=%v", kst, err)
	}

	// 3. Runway Videos (text_to_video + poll + cancel)
	var rwSrv *httptest.Server
	rwSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/text_to_video":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "rw-7"})
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/rw-7":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "SUCCEEDED", "progress": 1.0, "output": []string{rwSrv.URL + "/rw.mp4"}})
		case r.Method == http.MethodDelete && r.URL.Path == "/tasks/rw-7":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer rwSrv.Close()

	rwCl := &mediaClient{base: rwSrv.URL, key: "rw-key", allowPrivate: true, cfg: &mediaCfg{Adapter: adapterRunwayVideos}}
	rtid, err := rwCl.submitVideo(context.Background(), videoReq{Model: "gen4_turbo", Prompt: "ocean", Duration: 5, AspectRatio: "16:9"})
	if err != nil || rtid != "rw-7" {
		t.Fatalf("runway submit: tid=%q err=%v", rtid, err)
	}
	rst, err := rwCl.pollVideo(context.Background(), rtid)
	if err != nil || rst.Status != "succeeded" || rst.Progress != 100 || !strings.HasSuffix(rst.URL, "/rw.mp4") {
		t.Fatalf("runway poll: st=%+v err=%v", rst, err)
	}
	if err := rwCl.cancelVideo(context.Background(), rtid); err != nil {
		t.Fatalf("runway cancel: %v", err)
	}
}

func TestHealthzAndReadyzDrain(t *testing.T) {
	srv, handler, _ := NewServerWithBackground(Deps{Version: "test-1.0", NodeRole: "api", ClusterName: "prod-us", NodeRegion: "us-west"})

	// Liveness probe
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status=%d", rec.Code)
	}

	// Readiness probe (setup mode with nil DB) -> 200
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/v1/readyz", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("readyz status=%d", rec2.Code)
	}

	// After BeginDrain() -> /readyz must immediately return 503 for load balancers
	srv.BeginDrain()
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/api/v1/readyz", nil))
	if rec3.Code != http.StatusServiceUnavailable {
		t.Fatalf("draining readyz expected 503, got %d", rec3.Code)
	}
}
