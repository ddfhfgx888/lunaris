package httpapi

import "testing"

// GET /invites/{code} 公开校验接口：同 IP 每分钟最多 30 次，超限 429。
func TestPublicInviteRateLimit(t *testing.T) {
	e, _, _ := m5Setup(t)
	for i := 0; i < publicInviteRPM; i++ {
		if c, _ := e.call("GET", api5+"/invites/NOPE1234", "", nil); c != 200 {
			t.Fatalf("第 %d 次应 200: %d", i+1, c)
		}
	}
	if c, b := e.call("GET", api5+"/invites/NOPE1234", "", nil); c != 429 || jsonOf[map[string]any](b)["code"] != "rate.limited" {
		t.Fatalf("超限应 429: %d %s", c, b)
	}
}
