package httpapi

import (
	"context"
	"encoding/json"
	"path"
	"regexp"
	"sort"
	"strings"
)


func secretish(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "key") || strings.Contains(n, "token") || strings.Contains(n, "auth") || strings.Contains(n, "secret") || strings.Contains(n, "password")
}

// registryToInstall 把 MCP 注册表 server.json 转成安装描述。能直接用的优先选远程（http / sse），否则选软件包（命令类，标注需要本机）。
func registryToInstall(rs *registryServer) (catalogInstall, []string) {
	var warns []string
	for _, rm := range rs.Remotes {
		tr := ""
		switch strings.ToLower(rm.Type) {
		case "streamable-http", "http":
			tr = "http"
		case "sse":
			tr = "sse"
		default:
			continue
		}
		in := catalogInstall{Type: "remote", Transport: tr, URL: rm.URL, Auth: "none"}
		for _, m := range catalogHolder.FindAllStringSubmatch(rm.URL, -1) {
			f := catalogField{Key: m[1], Label: m[1], Required: true}
			if v, ok := rm.Variables[m[1]]; ok {
				f.Description = shortText(v.Description, 200)
			}
			in.Params = append(in.Params, f)
		}
		required := false
		for _, h := range rm.Headers {
			if h.Value != "" && !strings.Contains(h.Value, "{") {
				warns = append(warns, "忽略了固定值的请求头 "+h.Name)
				continue
			}
			tpl := "{value}"
			if h.Value != "" {
				tpl = anyPlaceholder.ReplaceAllString(h.Value, "{value}")
			}
			in.Headers = append(in.Headers, catalogHeader{Name: h.Name, Label: h.Name, Description: shortText(h.Description, 200), Template: tpl,
				Required: h.IsRequired, Secret: h.IsSecret || secretish(h.Name)})
			required = required || h.IsRequired
		}
		switch {
		case required:
			in.Auth = "token"
		case len(in.Headers) > 0:
			in.Auth = "optional-token"
		}
		return in, warns
	}
	for _, pk := range rs.Packages {
		in := catalogInstall{Type: "command"}
		ident := pk.Identifier
		switch strings.ToLower(pk.RegistryType) {
		case "npm":
			if pk.Version != "" {
				ident += "@" + pk.Version
			}
			in.Command, in.Args, in.Requires = "npx", []string{"-y", ident}, []string{"node"}
		case "pypi":
			in.Command, in.Args, in.Requires = "uvx", []string{ident}, []string{"uv"}
		case "oci", "docker":
			in.Command, in.Args, in.Requires = "docker", []string{"run", "-i", "--rm", ident}, []string{"docker"}
		default:
			continue
		}
		for _, e := range pk.Env {
			if !envKeyRe.MatchString(e.Name) {
				warns = append(warns, "忽略了名称不规范的环境变量 "+shortText(e.Name, 40))
				continue
			}
			in.Env = append(in.Env, catalogField{Key: e.Name, Label: e.Name, Description: shortText(e.Description, 200), Required: e.IsRequired, Secret: e.IsSecret || secretish(e.Name)})
		}
		return in, warns
	}
	return catalogInstall{}, append(warns, "没有可识别的远程地址或软件包")
}

type readmeServer struct {
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
	URL       string            `json:"url"`
	ServerURL string            `json:"serverUrl"`
	Headers   map[string]string `json:"headers"`
	Type      string            `json:"type"`
}

var fenceRe = regexp.MustCompile("(?s)```(?:json|jsonc)?[ \\t]*\\r?\\n(.*?)```")

// readmeInstalls 从 README 的 json 代码块里找 mcpServers / servers 配置。值（可能是示例密钥）一律丢弃，只保留名称。
func readmeInstalls(text string) map[string]catalogInstall {
	out := map[string]catalogInstall{}
	for _, m := range fenceRe.FindAllStringSubmatch(text, -1) {
		if !strings.Contains(m[1], "mcpServers") && !strings.Contains(m[1], `"servers"`) {
			continue
		}
		var doc struct {
			McpServers map[string]readmeServer `json:"mcpServers"`
			Servers    map[string]readmeServer `json:"servers"`
		}
		if json.Unmarshal([]byte(m[1]), &doc) != nil {
			continue
		}
		all := map[string]readmeServer{}
		for k, v := range doc.McpServers {
			all[k] = v
		}
		for k, v := range doc.Servers {
			all[k] = v
		}
		for name, sv := range all {
			if len(out) >= 10 {
				return out
			}
			u := sv.URL
			if u == "" {
				u = sv.ServerURL
			}
			var in catalogInstall
			switch {
			case u != "":
				tr := "http"
				if strings.EqualFold(sv.Type, "sse") || strings.HasSuffix(strings.TrimRight(u, "/"), "/sse") {
					tr = "sse"
				}
				in = catalogInstall{Type: "remote", Transport: tr, URL: u, Auth: "none"}
				for h, v := range sv.Headers {
					tpl := "{value}"
					if strings.HasPrefix(v, "Bearer ") {
						tpl = "Bearer {value}"
					}
					in.Headers = append(in.Headers, catalogHeader{Name: h, Label: h, Template: tpl, Required: true, Secret: true})
					in.Auth = "token"
				}
				sort.Slice(in.Headers, func(i, j int) bool { return in.Headers[i].Name < in.Headers[j].Name })
			case sv.Command != "":
				in = catalogInstall{Type: "command", Command: sv.Command, Args: sv.Args}
				switch sv.Command {
				case "npx", "node", "bunx":
					in.Requires = []string{"node"}
				case "uvx", "uv":
					in.Requires = []string{"uv"}
				case "docker":
					in.Requires = []string{"docker"}
				default:
					in.Requires = []string{"local"}
				}
				for k := range sv.Env {
					if envKeyRe.MatchString(k) {
						in.Env = append(in.Env, catalogField{Key: k, Label: k, Required: true, Secret: true})
					}
				}
				sort.Slice(in.Env, func(i, j int) bool { return in.Env[i].Key < in.Env[j].Key })
			default:
				continue
			}
			out[name] = in
		}
	}
	return out
}

func (s *Server) mcpCandidates(ctx context.Context, t *ghTarget, commit string, blobs map[string]ghTreeEntry, repoLic, author string, inCat map[string]bool, under func(string) bool) []scanCandidate {
	var out []scanCandidate
	home := "https://github.com/" + t.full()
	mk := func(name, desc, srcPath string) catalogItem {
		return catalogItem{Kind: "mcp", Name: shortText(name, 80), Description: shortText(strings.Join(strings.Fields(desc), " "), 500), Category: "other", Author: author,
			License: repoLic, Homepage: home, Source: catalogSource{Repo: t.full(), Path: srcPath, Ref: commit, URL: home}}
	}
	finish := func(it catalogItem, in catalogInstall, warns []string) {
		it.Install = in
		if it.Description == "" {
			it.Description = "来自 " + t.full() + " 的 MCP 服务（" + it.Name + "），请补充说明"
		}
		c := scanCandidate{Warnings: append([]string{}, warns...), LicenseFrom: "repo", LicenseOK: isAllowedLicense(it.License)}
		if !c.LicenseOK {
			c.Warnings = append(c.Warnings, "仓库许可证未识别或不在允许列表内，请核对后再加入")
		}
		finishCandidate(&c, it, inCat)
		out = append(out, c)
	}
	// 1) server.json（MCP 官方注册表格式）
	var sj []string
	for p, e := range blobs {
		if path.Base(p) == "server.json" && under(p) && e.Mode != "120000" {
			sj = append(sj, p)
		}
	}
	sort.Strings(sj)
	if len(sj) > 10 {
		sj = sj[:10]
	}
	for _, p := range sj {
		b, err := s.ghRaw(ctx, t, commit, p)
		if err != nil {
			continue
		}
		var rs registryServer
		if json.Unmarshal(b, &rs) != nil || (len(rs.Remotes) == 0 && len(rs.Packages) == 0) {
			continue
		}
		short := rs.Name
		if i := strings.LastIndex(short, "/"); i >= 0 {
			short = short[i+1:]
		}
		title := rs.Title
		if title == "" {
			title = short
		}
		dir := path.Dir(p)
		if dir == "." {
			dir = ""
		}
		it := mk(title, rs.Description, dir)
		it.ID = slugify(t.Owner + "-" + short)
		in, warns := registryToInstall(&rs)
		finish(it, in, warns)
	}
	// 2) README 里的 mcpServers 配置（没有 server.json 时的兜底）
	if len(out) == 0 {
		for _, name := range []string{"README.md", "readme.md", "Readme.md"} {
			p := path.Join(t.Path, name)
			if _, ok := blobs[p]; !ok {
				continue
			}
			b, err := s.ghRaw(ctx, t, commit, p)
			if err != nil {
				break
			}
			ins := readmeInstalls(string(b))
			names := make([]string, 0, len(ins))
			for n := range ins {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				it := mk(n, "", t.Path)
				it.ID = slugify(t.Owner + "-" + n)
				finish(it, ins[n], []string{"配置取自 README 的示例，请核对地址、请求头与环境变量"})
			}
			break
		}
	}
	return out
}
