package httpapi

import "testing"

func TestGeminiEndpointStripsVersion(t *testing.T) {
	for base, want := range map[string]string{
		"https://gw.example.com":          "https://gw.example.com/v1beta/m",
		"https://gw.example.com/":         "https://gw.example.com/v1beta/m",
		"https://gw.example.com/v1":       "https://gw.example.com/v1beta/m",
		"https://gw.example.com/v1/":      "https://gw.example.com/v1beta/m",
		"https://gw.example.com/v1beta":   "https://gw.example.com/v1beta/m",
		"https://gw.example.com/proxy/v1": "https://gw.example.com/proxy/v1beta/m",
	} {
		c := &mediaClient{base: base}
		if got := c.geminiEndpoint("/v1beta/m"); got != want {
			t.Errorf("%s → %s，想要 %s", base, got, want)
		}
	}
}
