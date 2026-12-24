package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

type searchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

var searchHTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if len(via) > 0 && req.URL.Host != via[0].URL.Host { // 标准库只会去掉 Authorization，自定义的密钥头要自己去掉
		req.Header.Del("X-Subscription-Token")
	}
	return netguard.CheckRedirect(req, via)
}}

type provider struct {
	ID, Type, BaseURL string
	Keys              [][]byte
}

// activeProviders 按优先级返回启用且未超额的服务。
func (s *Server) activeProviders(ctx context.Context) []provider {
	rows, err := s.DB.Query(ctx,
		`SELECT id, type, base_url, keys_enc FROM search_providers
		 WHERE enabled AND (daily_limit=0 OR used_day IS DISTINCT FROM current_date OR used_count<daily_limit)
		 ORDER BY priority DESC, created_at`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []provider
	for rows.Next() {
		var p provider
		if rows.Scan(&p.ID, &p.Type, &p.BaseURL, &p.Keys) == nil {
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) searchConfigured(ctx context.Context) bool { return len(s.activeProviders(ctx)) > 0 }

// search 依次尝试各服务，成功即返回（失败自动切下一个）。
func (s *Server) search(ctx context.Context, query string) ([]searchResult, error) {
	var last error
	for _, p := range s.activeProviders(ctx) {
		key := ""
		if len(p.Keys) > 0 {
			k, err := s.Vault.Open(p.Keys[rand.IntN(len(p.Keys))])
			if err != nil {
				last = err
				continue
			}
			key = k
		}
		res, err := runSearch(ctx, p, key, query)
		_, _ = s.DB.Exec(ctx,
			`UPDATE search_providers SET used_count = CASE WHEN used_day = current_date THEN used_count+1 ELSE 1 END, used_day=current_date WHERE id=$1`, p.ID)
		if err != nil {
			last = errors.New(safeErrText(err)) // 会进入对话并保存：不能带上自建搜索服务的地址
			continue
		}
		return res, nil
	}
	if last == nil {
		last = errors.New("没有可用的搜索服务")
	}
	return nil, last
}

func trunc(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

func runSearch(ctx context.Context, p provider, key, query string) ([]searchResult, error) {
	var req *http.Request
	var err error
	base := strings.TrimRight(p.BaseURL, "/")
	switch p.Type {
	case "tavily":
		if base == "" {
			base = "https://api.tavily.com"
		}
		body, _ := json.Marshal(map[string]any{"query": query, "max_results": 5})
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, base+"/search", strings.NewReader(string(body)))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+key)
		}
	case "searxng":
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, base+"/search?format=json&q="+url.QueryEscape(query), nil)
	case "brave":
		if base == "" {
			base = "https://api.search.brave.com"
		}
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, base+"/res/v1/web/search?count=5&q="+url.QueryEscape(query), nil)
		if err == nil {
			req.Header.Set("X-Subscription-Token", key)
			req.Header.Set("Accept", "application/json")
		}
	default:
		return nil, fmt.Errorf("未知搜索服务类型 %s", p.Type)
	}
	if err != nil {
		return nil, err
	}
	resp, err := searchHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("搜索服务返回 %d", resp.StatusCode)
	}
	var out []searchResult
	switch p.Type {
	case "tavily", "searxng":
		var d struct {
			Results []struct{ Title, URL, Content string } `json:"results"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, err
		}
		for _, r := range d.Results {
			out = append(out, searchResult{r.Title, r.URL, trunc(r.Content, 500)})
		}
	case "brave":
		var d struct {
			Web struct {
				Results []struct{ Title, URL, Description string } `json:"results"`
			} `json:"web"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, err
		}
		for _, r := range d.Web.Results {
			out = append(out, searchResult{r.Title, r.URL, trunc(r.Description, 500)})
		}
	}
	if len(out) > 8 {
		out = out[:8]
	}
	return out, nil
}

// ---------- 管理接口 ----------

func (s *Server) listSearchProviders(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(),
		`SELECT id, type, name, base_url, cardinality(keys_enc), daily_limit, CASE WHEN used_day=current_date THEN used_count ELSE 0 END, priority, enabled
		 FROM search_providers ORDER BY priority DESC, created_at`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, typ, name, base string
		var keys, limit, used, prio int
		var en bool
		if rows.Scan(&id, &typ, &name, &base, &keys, &limit, &used, &prio, &en) == nil {
			out = append(out, map[string]any{"id": id, "type": typ, "name": name, "baseUrl": base, "keyCount": keys,
				"dailyLimit": limit, "usedToday": used, "priority": prio, "enabled": en})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) createSearchProvider(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Type       string   `json:"type"`
		Name       string   `json:"name"`
		BaseURL    string   `json:"baseUrl"`
		Keys       []string `json:"keys"`
		DailyLimit int      `json:"dailyLimit"`
		Priority   int      `json:"priority"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Type != "tavily" && in.Type != "searxng" && in.Type != "brave" {
		writeErr(w, http.StatusBadRequest, "search.invalid", "类型只能是 tavily / searxng / brave")
		return
	}
	if in.Type == "searxng" && strings.TrimSpace(in.BaseURL) == "" {
		writeErr(w, http.StatusBadRequest, "search.invalid", "SearXNG 需要填写地址")
		return
	}
	if in.Type != "searxng" && len(in.Keys) == 0 {
		writeErr(w, http.StatusBadRequest, "search.invalid", "需要至少一个 Key")
		return
	}
	if in.BaseURL != "" {
		if u, err := url.Parse(in.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			writeErr(w, http.StatusBadRequest, "search.invalid", "地址必须是 http(s) URL")
			return
		}
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = in.Type
	}
	enc := [][]byte{}
	for _, k := range in.Keys {
		if k = strings.TrimSpace(k); k != "" {
			enc = append(enc, s.Vault.Seal(k))
		}
	}
	var id string
	if err := s.DB.QueryRow(r.Context(),
		`INSERT INTO search_providers (type,name,base_url,keys_enc,daily_limit,priority) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
		in.Type, in.Name, strings.TrimSpace(in.BaseURL), enc, in.DailyLimit, in.Priority).Scan(&id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "search.create", "search_provider", id, map[string]any{"type": in.Type, "name": in.Name})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) patchSearchProvider(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Enabled    *bool `json:"enabled"`
		DailyLimit *int  `json:"dailyLimit"`
		Priority   *int  `json:"priority"`
	}
	if !decode(w, r, &in) {
		return
	}
	tag, err := s.DB.Exec(r.Context(),
		`UPDATE search_providers SET enabled=COALESCE($2,enabled), daily_limit=COALESCE($3,daily_limit), priority=COALESCE($4,priority) WHERE id=$1`,
		id, in.Enabled, in.DailyLimit, in.Priority)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "search.not_found", "搜索服务不存在")
		return
	}
	s.audit(r, "search.update", "search_provider", id, in)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteSearchProvider(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM search_providers WHERE id=$1`, id)
	s.audit(r, "search.delete", "search_provider", id, nil)
	w.WriteHeader(http.StatusNoContent)
}
