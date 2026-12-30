// backend：API 服务（单进程）。
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/config"
	"github.com/lunaris-ai/lunaris/server/internal/db"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/httpapi"
	"github.com/lunaris-ai/lunaris/server/internal/setup"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load()
	if err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 一次性初始化令牌：只在实例尚未初始化时打印
	tb := make([]byte, 16)
	if _, err := rand.Read(tb); err != nil {
		log.Error("生成令牌失败", "err", err)
		os.Exit(1)
	}
	token := hex.EncodeToString(tb)

	trusted, err := httpapi.ParseTrustedProxies(os.Getenv("LUNARIS_TRUSTED_PROXIES"))
	if err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}

	var handler atomic.Pointer[http.Handler]
	var activeSrv atomic.Pointer[httpapi.Server]
	bgDone := make(chan struct{})
	var bgStarted atomic.Bool
	set := func(h http.Handler, site bool) {
		h = setup.Web(cfg.WebDir, h, site)
		handler.Store(&h)
	}

	// start 打开数据库、迁移并切换到完整服务。persist（可为 nil）在切换前执行：配置没存下来就不能开始用新密钥加密数据，否则重启后解不开
	start := func(c config.Config, persist func() error) error {
		gateway.AllowPrivateNet(c.AllowPrivateNet)
		deps := httpapi.Deps{Version: c.Version, AllowPrivateNet: c.AllowPrivateNet, TrustedProxies: trusted, SourceURL: c.SourceURL,
			NodeRole:             os.Getenv("LUNARIS_NODE_ROLE"),
			ClusterName:          os.Getenv("LUNARIS_CLUSTER_NAME"),
			NodeRegion:           os.Getenv("LUNARIS_REGION"),
			TitleFollowChatModel: os.Getenv("LUNARIS_AUTO_TITLE") != "off",
			RequireSetup:         os.Getenv("LUNARIS_SETUP") != "off", SetupToken: token}
		pool, err := db.Open(ctx, c.DatabaseURL)
		if err != nil {
			return err
		}
		if err := db.Migrate(ctx, pool); err != nil {
			pool.Close()
			return err
		}
		var users int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil {
			pool.Close()
			return err
		}
		// 已有数据的库配上新生成的加密密钥会解不开保存过的渠道密钥
		if c.SecretsGenerated && users > 0 {
			pool.Close()
			return errors.New("数据库里已有数据，但没有原来的 LUNARIS_SECRET_KEY（用来解密已保存的渠道密钥）。请设回原值，或放回备份里的配置文件 " + c.ConfigFile + "，然后重启。没有做任何改动")
		}
		vault, err := auth.NewVault(c.SecretKey)
		if err != nil {
			pool.Close()
			return err
		}
		deps.DB, deps.Signer, deps.Vault = pool, auth.NewSigner([]byte(c.JWTSecret)), vault
		if persist != nil {
			if err := persist(); err != nil {
				pool.Close()
				return err
			}
		}
		srvObj, h, background := httpapi.NewServerWithBackground(deps)
		activeSrv.Store(srvObj)
		if bgStarted.CompareAndSwap(false, true) {
			go func() {
				defer close(bgDone)
				background(ctx)
			}()
		}
		set(httpapi.WithSite(deps, c.WebDir, h), true)
		if deps.RequireSetup && users == 0 {
			log.Warn("实例尚未初始化：打开网页完成向导", "setupToken", token)
		}
		return nil
	}

	if cfg.DatabaseURL != "" {
		if err := start(cfg, cfg.Persist); err != nil {
			log.Error("启动失败", "err", err)
			os.Exit(1)
		}
	} else {
		log.Warn("未配置数据库：进入初始化模式，打开网页完成向导", "setupToken", token, "configFile", cfg.ConfigFile)
		set(setup.Handler(token, func(reqCtx context.Context, url string, test bool) error {
			pool, err := db.Open(reqCtx, url)
			if err != nil {
				return err
			}
			defer pool.Close()
			if err := pool.Ping(reqCtx); err != nil {
				return err
			}
			if test {
				return nil
			}
			f, err := config.ReadFile(cfg.ConfigFile)
			if err != nil {
				return err
			}
			f.DatabaseURL = url
			generated := f.SecretKey == "" && cfg.SecretKey == ""
			if cfg.JWTSecret != "" {
				f.JWTSecret = cfg.JWTSecret
			}
			if cfg.SecretKey != "" {
				f.SecretKey = cfg.SecretKey
			}
			f.EnsureSecrets()
			c := cfg
			c.DatabaseURL, c.JWTSecret, c.SecretKey, c.SecretsGenerated = url, f.JWTSecret, f.SecretKey, generated
			// 先能启动再落盘，连错库不会把服务卡在坏配置上
			return start(c, func() error { return f.Save(cfg.ConfigFile) })
		}), false)
	}

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*handler.Load()).ServeHTTP(w, r) }),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		log.Info("backend 启动", "addr", cfg.Addr, "version", cfg.Version)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			log.Error("服务退出", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	// 集群摘流：先让 /readyz 返回 503，待负载均衡器摘除本节点后再优雅停机
	if s := activeSrv.Load(); s != nil {
		s.BeginDrain()
	}
	if d, err := time.ParseDuration(os.Getenv("LUNARIS_DRAIN_DELAY")); err == nil && d > 0 {
		log.Info("优雅摘流等待负载均衡器切换", "delay", d.String())
		time.Sleep(d)
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
	if bgStarted.Load() {
		select {
		case <-bgDone:
		case <-time.After(15 * time.Second):
			log.Warn("后台任务排空超时，继续退出")
		}
	}
}
