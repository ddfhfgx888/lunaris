package httpapi

import "net/http"

// listDownloads: GET /downloads —— 公开接口，官网首页和各端“下载其它客户端”共用。
// 每个平台返回当前稳定版的版本号、大小、下载地址；macOS 若同时发布了 intel 渠道，会附带 variants 供用户按芯片选择。
func (s *Server) listDownloads(w http.ResponseWriter, r *http.Request) {
	type variant struct {
		Arch   string `json:"arch"`
		Label  string `json:"label"`
		URL    string `json:"url"`
		Size   int64  `json:"size,omitempty"`
		SHA256 string `json:"sha256,omitempty"`
	}
	type item struct {
		Platform    string    `json:"platform"`
		Version     string    `json:"version"`
		Notes       string    `json:"notes,omitempty"`
		URL         string    `json:"url"`
		Size        int64     `json:"size,omitempty"`
		SHA256      string    `json:"sha256,omitempty"`
		PublishedAt any       `json:"publishedAt,omitempty"`
		Variants    []variant `json:"variants,omitempty"`
	}
	out := []item{}
	for _, p := range []string{"windows", "macos", "android"} {
		x, err := s.latestRelease(r, p, "stable")
		if err != nil || (x.FileName == "" && x.DownloadURL == "") {
			continue
		}
		it := item{Platform: p, Version: x.Version, Notes: x.Notes, URL: s.releaseURL(r, x), Size: x.Size, SHA256: x.SHA256}
		if x.PublishedAt != nil {
			it.PublishedAt = x.PublishedAt
		}
		if p == "macos" {
			vs := []variant{{Arch: "arm64", Label: "Apple Silicon (M 系列)", URL: s.releaseURL(r, x), Size: x.Size, SHA256: x.SHA256}}
			if intel, err := s.latestRelease(r, "macos", "intel"); err == nil && (intel.FileName != "" || intel.DownloadURL != "") {
				vs = append(vs, variant{Arch: "x64", Label: "Intel 芯片", URL: s.releaseURL(r, intel), Size: intel.Size, SHA256: intel.SHA256})
			}
			it.Variants = vs
		}
		out = append(out, it)
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	writeJSON(w, http.StatusOK, map[string]any{"clients": out, "sourceUrl": s.SourceURL})
}
