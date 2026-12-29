// worker：独立水平扩展的异步后台任务进程，负责消费分布式 async_jobs、图片/视频生成轮询与集群 Leader 维护。
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/config"
	"github.com/lunaris-ai/lunaris/server/internal/db"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/httpapi"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load()
	if err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	if cfg.DatabaseURL == "" {
		log.Error("worker 需要配置 LUNARIS_DATABASE_URL")
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	gateway.AllowPrivateNet(cfg.AllowPrivateNet)
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Error("连接数据库失败", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	if os.Getenv("LUNARIS_WORKER_SKIP_MIGRATE") != "1" {
		if err := db.Migrate(ctx, pool); err != nil {
			log.Error("数据库迁移失败", "err", err)
			os.Exit(1)
		}
	}

	vault, err := auth.NewVault(cfg.SecretKey)
	if err != nil {
		log.Error("初始化加密组件失败", "err", err)
		os.Exit(1)
	}

	concurrency, _ := strconv.Atoi(strings.TrimSpace(os.Getenv("LUNARIS_WORKER_CONCURRENCY")))
	if concurrency <= 0 {
		concurrency = 8
	}
	var queues []string
	if raw := strings.TrimSpace(os.Getenv("LUNARIS_WORKER_QUEUES")); raw != "" {
		for _, q := range strings.Split(raw, ",") {
			if q = strings.TrimSpace(q); q != "" {
				queues = append(queues, q)
			}
		}
	}

	srv := httpapi.NewWorkerServer(httpapi.Deps{
		Version:         cfg.Version,
		DB:              pool,
		Signer:          auth.NewSigner([]byte(cfg.JWTSecret)),
		Vault:           vault,
		AllowPrivateNet: cfg.AllowPrivateNet,
		SourceURL:       cfg.SourceURL,
		NodeRole:        "worker",
		ClusterName:     os.Getenv("LUNARIS_CLUSTER_NAME"),
		NodeRegion:      os.Getenv("LUNARIS_REGION"),
	})

	healthAddr := strings.TrimSpace(os.Getenv("LUNARIS_WORKER_HEALTH_ADDR"))
	if healthAddr == "" {
		healthAddr = "0.0.0.0:8081"
	}
	healthSrv := &http.Server{
		Addr:              healthAddr,
		Handler:           srv.NewHealthHandler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		log.Info("worker 健康探针启动", "addr", healthAddr)
		if err := healthSrv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			log.Warn("worker 健康探针退出", "err", err)
		}
	}()

	log.Info("lunaris worker 启动", "version", cfg.Version, "concurrency", concurrency, "queues", queues)
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.RunWorkerMode(ctx, queues, concurrency)
	}()

	<-ctx.Done()
	log.Info("收到停止信号，开始优雅摘流并等待在途异步任务完成")
	srv.BeginDrain()
	<-done
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = healthSrv.Shutdown(shutCtx)
	log.Info("lunaris worker 已安全退出")
}
