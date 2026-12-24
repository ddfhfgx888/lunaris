// media-worker：独立的视频媒体处理节点（见 api/CHANGES.md 第 73 节、docs/DEPLOY.md）。
//
// 部署在国内 storage-vm / media-vm 上，经 WireGuard 主动向后端领任务（后端不需要能连进来），
// 本机跑 ffmpeg / ffprobe 抽音轨与关键帧，把产物交回后端；转写、摘要、计费、存储都在后端完成。
//
// 环境变量：
//
//	LUNARIS_MEDIA_SERVER       后端地址（经 WireGuard，例如 http://10.8.0.1:8080），必填
//	LUNARIS_MEDIA_TOKEN        管理端“媒体设置 → 生成 worker 令牌”得到的令牌，必填
//	LUNARIS_MEDIA_NAME         节点名（默认主机名）
//	LUNARIS_MEDIA_CONCURRENCY  同时处理的任务数（默认 2）
//	LUNARIS_MEDIA_THREADS      每个 ffmpeg 的线程数（默认 2）
//	LUNARIS_FFMPEG / LUNARIS_FFPROBE  命令路径（默认在 PATH 里找 ffmpeg / ffprobe）
//	LUNARIS_MEDIA_TMP          临时目录的父目录（默认系统临时目录）
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/media"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	server, token := os.Getenv("LUNARIS_MEDIA_SERVER"), os.Getenv("LUNARIS_MEDIA_TOKEN")
	if server == "" || token == "" {
		fmt.Fprintln(os.Stderr, "需要设置 LUNARIS_MEDIA_SERVER 与 LUNARIS_MEDIA_TOKEN")
		os.Exit(2)
	}
	host, _ := os.Hostname()
	name := env("LUNARIS_MEDIA_NAME", host)
	conc, _ := strconv.Atoi(env("LUNARIS_MEDIA_CONCURRENCY", "2"))
	threads, _ := strconv.Atoi(env("LUNARIS_MEDIA_THREADS", "2"))
	look := func(p string) string {
		if lp, err := exec.LookPath(p); err == nil {
			return lp
		}
		return ""
	}
	tools := media.Tools{FFmpeg: look(env("LUNARIS_FFMPEG", "ffmpeg")), FFprobe: look(env("LUNARIS_FFPROBE", "ffprobe")),
		Threads: threads, Nice: true, TempDir: os.Getenv("LUNARIS_MEDIA_TMP")}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	fv, pv := tools.Detect(dctx)
	cancel()
	if fv == "" || pv == "" {
		log.Fatalf("没有找到可用的 ffmpeg / ffprobe（ffmpeg=%q ffprobe=%q），请先安装：apt install ffmpeg", tools.FFmpeg, tools.FFprobe)
	}
	log.Printf("lunaris media-worker %s 启动：后端 %s，并发 %d；%s / %s", name, server, conc, fv, pv)
	w := &media.Worker{Server: server, Token: token, Name: name, Extractor: tools, Concurrency: conc}
	if err := w.Run(ctx); err != nil {
		log.Fatal(err)
	}
	log.Print("已停止")
}
