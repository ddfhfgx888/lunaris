// Package netguard 提供防 SSRF 的 HTTP 客户端：连接时检查解析后的 IP，拒绝内网与元数据地址。
package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"
)

var ErrBlocked = errors.New("目标地址不被允许（内网、回环或元数据地址）")

var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("224.0.0.0/4"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/128"), netip.MustParsePrefix("::1/128"), netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("fec0::/10"), netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("64:ff9b:1::/48"), // 本地 NAT64 前缀，只在内网使用
}

var (
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	v4compat  = netip.MustParsePrefix("::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
)

// embeddedV4 取出 IPv6 写法里带的 IPv4 地址（IPv4 兼容 ::a.b.c.d、NAT64、6to4）；没有则 ok=false。
func embeddedV4(ip netip.Addr) (v4 netip.Addr, ok bool) {
	if !ip.Is6() {
		return netip.Addr{}, false
	}
	b, o := ip.As16(), 12
	switch {
	case nat64.Contains(ip), v4compat.Contains(ip):
	case sixToFour.Contains(ip):
		o = 2
	default:
		return netip.Addr{}, false
	}
	return netip.AddrFrom4([4]byte{b[o], b[o+1], b[o+2], b[o+3]}), true
}

func IsBlocked(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("") // 带 zone 的地址（::1%lo）不会被任何前缀匹配，先去掉
	for _, p := range blocked {
		if p.Contains(ip) {
			return true
		}
	}
	if v4, ok := embeddedV4(ip); ok {
		return IsBlocked(v4)
	}
	return false
}

// Dialer 返回在真正连接前逐个检查目标 IP 的拨号器：域名解析、多地址回退与零值 net.Dialer 相同，只是内网 / 回环 / 元数据地址返回 ErrBlocked。
// allowPrivate 在每次拨号时求值。供需要长期复用连接的客户端（模型网关）使用。
func Dialer(allowPrivate func() bool) *net.Dialer {
	return &net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		if allowPrivate() {
			return nil
		}
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if IsBlocked(ap.Addr()) {
			return ErrBlocked
		}
		return nil
	}}
}

// redirectKeep 是重定向到其它主机时保留的请求头；其余（各家的密钥头、自定义头、Referer）一律去掉。
var redirectKeep = map[string]bool{"Accept": true, "Accept-Language": true, "Content-Type": true, "Range": true, "User-Agent": true}

// CheckRedirect 最多跟随 3 次重定向。Go 跨主机时只会去掉 Authorization / Cookie，
// X-Api-Key 这类密钥头会原样带过去，Referer 还会带上原地址的查询串；换了主机或从 https 降级时只保留普通请求头。
func CheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 {
		return errors.New("重定向过多")
	}
	from, to := via[0].URL, req.URL
	fh, th := strings.ToLower(from.Hostname()), strings.ToLower(to.Hostname())
	if (th == fh || strings.HasSuffix(th, "."+fh)) && !(from.Scheme == "https" && to.Scheme != "https") {
		return nil
	}
	for k := range req.Header {
		if !redirectKeep[k] {
			delete(req.Header, k)
		}
	}
	return nil
}

// Client 返回一个只允许连接公网地址的客户端；allowPrivate 仅用于本地开发与测试。
func Client(timeout time.Duration, allowPrivate bool) *http.Client {
	return ClientWithHeaderTimeout(timeout, allowPrivate, 30*time.Second)
}

// Dial 是带公网检查的拨号：解析后任一地址为内网 / 回环 / 元数据即拒绝（allowPrivate 仅用于本地开发与测试），
// 并直接用已检查过的 IP 连接，避免解析结果在检查后被替换（DNS rebinding）。SMTP 等非 HTTP 出站也用它。
func Dial(ctx context.Context, network, addr string, allowPrivate bool) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if !allowPrivate && IsBlocked(ip) {
			return nil, ErrBlocked
		}
	}
	if len(ips) == 0 {
		return nil, errors.New("无法解析主机")
	}
	return d.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
}

// ClientWithHeaderTimeout 同 Client，但可以指定“等响应头”的时间：图片生成这类非流式请求要等生成完才有响应头，默认 30 秒不够。
func ClientWithHeaderTimeout(timeout time.Duration, allowPrivate bool, headerTimeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: sharedTransport(allowPrivate, headerTimeout), CheckRedirect: CheckRedirect}
}

type transportKey struct {
	allowPrivate  bool
	headerTimeout time.Duration
}

var transports sync.Map // transportKey → *http.Transport

// sharedTransport 同样设置的客户端共用一个连接池。每次新建的话，空闲连接和它的协程没有人关闭，会一直累积。
// 调用方用到的 headerTimeout 只有几种固定值，不会无限增长。
func sharedTransport(allowPrivate bool, headerTimeout time.Duration) *http.Transport {
	k := transportKey{allowPrivate, headerTimeout}
	if t, ok := transports.Load(k); ok {
		return t.(*http.Transport)
	}
	t, _ := transports.LoadOrStore(k, &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return Dial(ctx, network, addr, allowPrivate)
		},
		ForceAttemptHTTP2:     true,
		ResponseHeaderTimeout: headerTimeout,
		TLSHandshakeTimeout:   10 * time.Second,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
	})
	return t.(*http.Transport)
}

var strictExtra = []netip.Prefix{
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("100::/64"),
}

// IsBlockedStrict 比 IsBlocked 更严：额外拒绝文档/保留网段，并检查嵌入 IPv4 的 IPv6 形式
// （IPv4 兼容 ::a.b.c.d、NAT64 64:ff9b::/96、6to4 2002::/16），防止用这些写法绕过内网检查。
func IsBlockedStrict(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || IsBlocked(ip) {
		return true
	}
	for _, p := range strictExtra {
		if p.Contains(ip) {
			return true
		}
	}
	if v4, ok := embeddedV4(ip); ok {
		return IsBlockedStrict(v4)
	}
	return false
}
