package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type socialProvider string

func (s *Server) socialSettings(r *http.Request) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"github", "wechat", "qq"} {
		var g googleSettings
		s.loadSetting(r.Context(), "oauth."+k, &g)
		if g.AllowedDomains == nil {
			g.AllowedDomains = []string{}
		}
		out[k] = map[string]any{"enabled": g.Enabled, "clientId": g.ClientID, "clientSecretSet": g.ClientSecretEnc != "", "allowedDomains": g.AllowedDomains, "redirectUri": g.RedirectURI, "defaultRedirectUri": defaultRedirectURI(r, k)}
	}
	return out
}
func (p socialProvider) config(ctx context.Context, s *Server) (oauthConf, bool) {
	var g googleSettings
	if !s.loadSetting(ctx, "oauth."+string(p), &g) || !g.Enabled || g.ClientID == "" {
		return oauthConf{}, false
	}
	secret, ok := s.unseal(g.ClientSecretEnc)
	return oauthConf{g.ClientID, secret, g.AllowedDomains, g.RedirectURI}, ok && secret != ""
}
func (p socialProvider) authURL(c oauthConf, redirect, state, nonce, challenge string) string {
	q := url.Values{"client_id": {c.ClientID}, "redirect_uri": {redirect}, "state": {state}, "response_type": {"code"}}
	switch p {
	case "wechat":
		q.Del("client_id")
		q.Set("appid", c.ClientID)
		q.Set("scope", "snsapi_login")
		return "https://open.weixin.qq.com/connect/qrconnect?" + q.Encode() + "#wechat_redirect"
	case "qq":
		return "https://graph.qq.com/oauth2.0/authorize?" + q.Encode()
	default:
		q.Set("scope", "read:user user:email")
		q.Set("code_challenge", challenge)
		q.Set("code_challenge_method", "S256")
		return "https://github.com/login/oauth/authorize?" + q.Encode()
	}
}

func (p socialProvider) exchange(ctx context.Context, s *Server, c oauthConf, code, redirect, verifier, nonce string) (oauthIdentity, error) {
	var none oauthIdentity
	bad := errors.New("invalid social provider response")
	client := s.googleHTTP()
	fetch := func(endpoint string, form url.Values, bearer string, out any) bool {
		method := "GET"
		var body io.Reader
		if form != nil {
			method = "POST"
			body = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
		if err != nil {
			return false
		}
		req.Header.Set("Accept", "application/json")
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(out) == nil
	}
	q := url.Values{"client_id": {c.ClientID}, "client_secret": {c.ClientSecret}, "redirect_uri": {redirect}, "code": {code}}
	var t struct {
		Token  string `json:"access_token"`
		OpenID string `json:"openid"`
		Client string `json:"client_id"`
	}
	switch p {
	case "wechat":
		v := url.Values{"appid": {c.ClientID}, "secret": {c.ClientSecret}, "code": {code}, "grant_type": {"authorization_code"}}
		if !fetch("https://api.weixin.qq.com/sns/oauth2/access_token?"+v.Encode(), nil, "", &t) || t.Token == "" || t.OpenID == "" {
			return none, bad
		}
		return oauthIdentity{Subject: c.ClientID + ":" + t.OpenID}, nil
	case "qq":
		q.Set("grant_type", "authorization_code")
		q.Set("fmt", "json")
		if !fetch("https://graph.qq.com/oauth2.0/token?"+q.Encode(), nil, "", &t) || t.Token == "" {
			return none, bad
		}
		if !fetch("https://graph.qq.com/oauth2.0/me?fmt=json&access_token="+url.QueryEscape(t.Token), nil, "", &t) || t.Client != c.ClientID || t.OpenID == "" {
			return none, bad
		}
		return oauthIdentity{Subject: c.ClientID + ":" + t.OpenID}, nil
	case "github":
		q.Set("code_verifier", verifier)
		if !fetch("https://github.com/login/oauth/access_token", q, "", &t) || t.Token == "" {
			return none, bad
		}
		var user struct{ ID int64 }
		var emails []struct {
			Email             string
			Verified, Primary bool
		}
		if !fetch("https://api.github.com/user", nil, t.Token, &user) || user.ID <= 0 || !fetch("https://api.github.com/user/emails", nil, t.Token, &emails) {
			return none, bad
		}
		for _, e := range emails {
			if e.Primary && e.Verified && e.Email != "" {
				return oauthIdentity{strconv.FormatInt(user.ID, 10), strings.ToLower(e.Email), true}, nil
			}
		}
	}
	return none, bad
}
