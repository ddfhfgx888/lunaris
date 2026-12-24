package httpapi

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSupportAvatarProxySigning(t *testing.T) {
	now := time.Unix(1796570000, 0)
	target := "https://nekos.best/api/v2/neko/example.png"
	signed := signAvatarProxyURL(target, now)
	u, err := url.Parse(signed)
	if err != nil {
		t.Fatalf("parse signed url: %v", err)
	}
	q := u.Query()
	exp, _ := strconv.ParseInt(q.Get("exp"), 10, 64)
	if !verifyAvatarProxySig(q.Get("u"), exp, q.Get("sig"), now.Add(time.Minute)) {
		t.Fatal("expected valid signature within TTL")
	}
	if verifyAvatarProxySig(q.Get("u")+"?tamper=1", exp, q.Get("sig"), now.Add(time.Minute)) {
		t.Fatal("expected tampered URL to fail signature verification")
	}
	if verifyAvatarProxySig(q.Get("u"), exp, q.Get("sig"), now.Add(avatarProxyTTL+time.Second)) {
		t.Fatal("expected expired signature to fail")
	}
}

func TestValidateExternalAvatarURL(t *testing.T) {
	bad := []string{
		"",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"ftp://example.com/a.png",
		"https://user:pass@example.com/a.png",
		"not-a-url",
	}
	for _, u := range bad {
		if _, err := validateExternalAvatarURL(u); err == nil {
			t.Errorf("expected error for invalid url %q", u)
		}
	}
	if _, err := validateExternalAvatarURL("https://nekos.best/api/v2/neko/1.png"); err != nil {
		t.Errorf("expected valid url, got %v", err)
	}
}

func TestParseCustomGalleryPayload(t *testing.T) {
	raw := []byte(`{"results":[{"url":"https://cdn.example.com/a.png","artist_name":"Alice"},{"url":"https://cdn.example.com/b.jpg"}]}`)
	items := parseCustomGalleryPayload(raw, "application/json", "https://api.example.com/avatars")
	if len(items) != 2 || items[0].Artist != "Alice" {
		t.Fatalf("unexpected parsed items: %+v", items)
	}

	rawArr := []byte(`["https://cdn.example.com/1.webp","javascript:bad","https://cdn.example.com/2.png"]`)
	items2 := parseCustomGalleryPayload(rawArr, "application/json", "https://api.example.com/list")
	if len(items2) != 2 {
		t.Fatalf("expected 2 valid urls from array, got %+v", items2)
	}

	itemsImg := parseCustomGalleryPayload([]byte("pngdata"), "image/png", "https://api.example.com/random.png")
	if len(itemsImg) != 1 || itemsImg[0].URL != "https://api.example.com/random.png" {
		t.Fatalf("expected direct image item, got %+v", itemsImg)
	}
}

func TestBuiltinSupportTemplates(t *testing.T) {
	if len(builtinSupportTemplates) < 10 {
		t.Fatalf("expected at least 10 preset templates, got %d", len(builtinSupportTemplates))
	}
	seen := map[string]bool{}
	for _, tpl := range builtinSupportTemplates {
		if tpl.Title == "" || tpl.Shortcut == "" || tpl.Content == "" {
			t.Fatalf("invalid preset template: %+v", tpl)
		}
		if !strings.HasPrefix(tpl.Shortcut, "/") {
			t.Errorf("shortcut %q should start with /", tpl.Shortcut)
		}
		if seen[tpl.Shortcut] {
			t.Errorf("duplicate shortcut %q", tpl.Shortcut)
		}
		seen[tpl.Shortcut] = true
	}
}
