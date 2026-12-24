// sandbox-agent：沙箱节点守护进程，运行在 Hyper-V 的 Debian VM 内，管理 Docker 容器。
//
// 环境变量：
//
//	LUNARIS_AGENT_ADDR      监听地址，默认 0.0.0.0:7070（只应在 WireGuard/内网接口上可达）
//	LUNARIS_AGENT_TOKEN     必填，后端调用时使用的 Bearer 令牌
//	LUNARIS_SANDBOX_IMAGE   默认镜像，默认 lunaris-sandbox:latest
//	LUNARIS_SANDBOX_USER    容器内运行用户，默认 1000:1000
//	LUNARIS_AGENT_TLS_CERT / _KEY / _CLIENT_CA  配置后启用 TLS，并在配置了 CLIENT_CA 时要求客户端证书（mTLS）
//	LUNARIS_SANDBOX_EGRESS_NET   可选：“无网络”的沙箱改为加入该 Docker 内部网络（--internal），只能访问下面的 Lunaris 转发
//	LUNARIS_SANDBOX_INTERNET_NET 可选：“允许出网”的沙箱加入的受防火墙保护的网络，默认 lunaris-egress（需带标签 lunaris.egress=guarded）
//	LUNARIS_SANDBOX_DNS          可选：联网沙箱用的公共解析器，逗号分隔的公网 IP，默认 1.1.1.1,8.8.8.8
//	LUNARIS_SANDBOX_DNS_TCP      可选：1 = 联网沙箱用 TCP 查询域名（路由器拦截对外 UDP 53 时）
//	LUNARIS_GATEWAY_LISTEN       可选：Lunaris 转发的监听地址（应为上述内部网络的网关地址，如 10.88.0.1:7071）
//	LUNARIS_GATEWAY_UPSTREAM     可选：转发目标，即 Lunaris 后端根地址（如经 WireGuard 的 http://10.77.0.1:8080）
//	LUNARIS_GATEWAY_PUBLIC_URL   可选：容器内看到的转发地址（默认 http://<LUNARIS_GATEWAY_LISTEN>），注入会话进程的 LUNARIS_GATEWAY_URL
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/sandbox"
)

func getenv(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	token := os.Getenv("LUNARIS_AGENT_TOKEN")
	if len(token) < 16 {
		log.Error("必须设置 LUNARIS_AGENT_TOKEN（至少 16 字符）")
		os.Exit(1)
	}
	dns, err := sandbox.ParseDNS(os.Getenv("LUNARIS_SANDBOX_DNS"))
	if err != nil {
		log.Error("LUNARIS_SANDBOX_DNS 无效", "err", err)
		os.Exit(1)
	}
	rt := &sandbox.Docker{DNS: dns, DNSOverTCP: os.Getenv("LUNARIS_SANDBOX_DNS_TCP") == "1",
		DefaultImage: getenv("LUNARIS_SANDBOX_IMAGE", "lunaris-sandbox:latest"), User: getenv("LUNARIS_SANDBOX_USER", "1000:1000"),
		EgressNet: os.Getenv("LUNARIS_SANDBOX_EGRESS_NET"), InternetNet: os.Getenv("LUNARIS_SANDBOX_INTERNET_NET")}
	opt := sandbox.AgentOptions{}
	var gw *http.Server
	if listen, up := os.Getenv("LUNARIS_GATEWAY_LISTEN"), os.Getenv("LUNARIS_GATEWAY_UPSTREAM"); listen != "" && up != "" {
		h, err := sandbox.NewGatewayProxy(up)
		if err != nil || h == nil {
			log.Error("LUNARIS_GATEWAY_UPSTREAM 无效", "err", err)
			os.Exit(1)
		}
		opt.GatewayURL = getenv("LUNARIS_GATEWAY_PUBLIC_URL", "http://"+listen)
		gw = &http.Server{Addr: listen, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	}
	srv := &http.Server{
		Addr:              getenv("LUNARIS_AGENT_ADDR", "0.0.0.0:7070"),
		Handler:           sandbox.NewAgentHandlerWith(rt, token, opt),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if gw != nil {
		go func() {
			log.Info("Lunaris 转发启动", "addr", gw.Addr)
			if err := gw.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				log.Error("Lunaris 转发退出", "err", err)
				os.Exit(1)
			}
		}()
	}
	cert, key, ca := os.Getenv("LUNARIS_AGENT_TLS_CERT"), os.Getenv("LUNARIS_AGENT_TLS_KEY"), os.Getenv("LUNARIS_AGENT_TLS_CLIENT_CA")
	if ca != "" {
		pem, err := os.ReadFile(ca)
		pool := x509.NewCertPool()
		if err != nil || !pool.AppendCertsFromPEM(pem) {
			log.Error("无法读取客户端 CA", "err", err)
			os.Exit(1)
		}
		srv.TLSConfig = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, MinVersion: tls.VersionTLS13}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		log.Info("sandbox-agent 启动", "addr", srv.Addr, "tls", cert != "")
		var err error
		if cert != "" {
			err = srv.ListenAndServeTLS(cert, key)
		} else {
			err = srv.ListenAndServe()
		}
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("服务退出", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	if gw != nil {
		_ = gw.Shutdown(sctx)
	}
}
