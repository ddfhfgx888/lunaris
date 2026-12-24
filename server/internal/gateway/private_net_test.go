package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 每种协议、流式与非流式都经过内网防护，错误能用 errors.Is 识别。
func TestStreamBlocksPrivateNet(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++; w.WriteHeader(500) }))
	defer srv.Close()
	defer AllowPrivateNet(true)
	for _, allow := range []bool{false, true} {
		AllowPrivateNet(allow)
		for _, p := range []string{ProviderOpenAI, ProviderGemini, ProviderAnthropic, ProviderAzure, ProviderBedrock} {
			for _, noStream := range []bool{false, true} {
				hits = 0
				out := make(chan Event, 16)
				go Stream(context.Background(), Request{BaseURL: srv.URL, APIKey: "test-key", Model: "m", Provider: p, NoStream: noStream,
					Cfg: ProviderCfg{Region: "us-east-1"}, Messages: []Message{{Role: "user", Content: "hi"}}}, out)
				var err error
				for ev := range out {
					if ev.Err != nil {
						err = ev.Err
					}
				}
				if errors.Is(err, netguard.ErrBlocked) == allow || (hits > 0) != allow {
					t.Errorf("%s noStream=%v allow=%v: err=%v hits=%d", p, noStream, allow, err, hits)
				}
			}
		}
	}
}
