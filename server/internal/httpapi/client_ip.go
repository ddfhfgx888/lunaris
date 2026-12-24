package httpapi

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// 客户端 IP 用于登录 / 验证码 / 初始化等频率限制与审计日志，不能相信任何人都能写的请求头：
// 只有直接连过来的对端是受信代理时才看 X-Forwarded-For，并从右往左取第一个不是受信代理的地址（左边的内容可能是客户端伪造的）。
// True-Client-IP / X-Real-IP 一律不看：Caddy 会把客户端自带的这两个头原样转发。

// ParseTrustedProxies 解析 LUNARIS_TRUSTED_PROXIES：逗号分隔的 IP / CIDR，或 subnet（本机各网卡所在网段，容器镜像默认）。
// 回环地址总是受信（同机的 nginx / Caddy）。
func ParseTrustedProxies(v string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, p := range strings.Split(v, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if p == "subnet" {
			addrs, err := net.InterfaceAddrs()
			if err != nil {
				return nil, err
			}
			for _, a := range addrs {
				if pf, err := netip.ParsePrefix(a.String()); err == nil {
					out = append(out, pf.Masked())
				}
			}
			continue
		}
		if ip, err := netip.ParseAddr(p); err == nil {
			ip = ip.Unmap()
			out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		pf, err := netip.ParsePrefix(p)
		if err != nil {
			return nil, fmt.Errorf("LUNARIS_TRUSTED_PROXIES 里的 %q 不是有效的 IP、CIDR 或 subnet", p)
		}
		out = append(out, pf.Masked())
	}
	return out, nil
}

func parseHostIP(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	}
	ip, err := netip.ParseAddr(strings.Trim(s, "[]"))
	return ip.Unmap().WithZone(""), err == nil
}

// realIP 把 RemoteAddr 换成客户端 IP（不带端口）。
func realIP(trusted []netip.Prefix) func(http.Handler) http.Handler {
	isProxy := func(ip netip.Addr) bool {
		if ip.IsLoopback() {
			return true
		}
		for _, p := range trusted {
			if p.Contains(ip) {
				return true
			}
		}
		return false
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip, ok := parseHostIP(r.RemoteAddr)
			if ok {
				chain := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
				for i := len(chain) - 1; i >= 0 && isProxy(ip); i-- {
					hop, valid := parseHostIP(chain[i])
					if !valid {
						break
					}
					ip = hop
				}
				r.RemoteAddr = ip.String()
			}
			next.ServeHTTP(w, r)
		})
	}
}
