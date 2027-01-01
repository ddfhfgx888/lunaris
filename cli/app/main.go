package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"lunaris-cli/internal/agent"
	"lunaris-cli/internal/client"
	"lunaris-cli/internal/config"
	"lunaris-cli/internal/mcp"
	"lunaris-cli/internal/serve"
	"lunaris-cli/internal/tui"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "错误：", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "serve":
			return runServe(args[1:])
		case "login":
			return runMain(append([]string{"--setup"}, args[1:]...))
		case "logout":
			return runLogout()
		case "version", "-v", "--version":
			fmt.Printf("Lunaris Code CLI v%s (OpenCode Engine)\n", config.Version)
			return nil
		case "run":
			return runMain(args[1:])
		}
	}
	return runMain(args)
}

func runLogout() error {
	cfg := config.LoadAuth()
	cli := client.New(cfg)
	if err := cli.Revoke(context.Background()); err != nil {
		return err
	}
	fmt.Println("已退出登录并清除本机凭据。")
	return nil
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	hostFlag := fs.String("host", "127.0.0.1", "监听地址")
	portFlag := fs.Int("port", 4096, "监听端口（0 为随机空闲端口）")
	tokenFlag := fs.String("token", os.Getenv("LUNARIS_SERVE_TOKEN"), "Bearer 鉴权令牌")
	siteFlag := fs.String("site", "", "Lunaris 服务端地址")
	dirFlag := fs.String("dir", "", "工作目录")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := config.LoadAuth()
	if *siteFlag != "" {
		h, err := client.ValidateHost(*siteFlag)
		if err != nil {
			return err
		}
		if cfg.Host != h {
			cfg = config.AuthConfig{Host: h, Permission: "ask", Brand: "Lunaris"}
		}
	}
	cwd := *dirFlag
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	cwd, _ = filepath.Abs(cwd)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mcpMgr := mcp.NewManager()
	if !agent.HasOpenCode() {
		mcpMgr.ConnectAll(ctx, cwd)
	}
	defer mcpMgr.Close()

	srv := serve.New(client.New(cfg), mcpMgr, *tokenFlag)
	_, err := srv.ListenAndServe(ctx, fmt.Sprintf("%s:%d", *hostFlag, *portFlag))
	return err
}

func runMain(args []string) error {
	fs := flag.NewFlagSet("lunaris", flag.ContinueOnError)
	hostFlag := fs.String("host", "", "Lunaris 站点根地址（HTTPS）")
	dirFlag := fs.String("dir", "", "项目工作目录")
	modelFlag := fs.String("model", "", "模型 ID")
	modeFlag := fs.String("mode", "", "权限模式：plan | ask | auto | turbo")
	askFlag := fs.Bool("ask", false, "等价于 --mode ask")
	thinkingFlag := fs.String("thinking", "", "推理强度：none | low | medium | high | max")
	setupFlag := fs.Bool("setup", false, "打开登录与站点配置向导")
	modelsFlag := fs.Bool("models", false, "列出当前可用模型")
	versionFlag := fs.Bool("version", false, "显示版本信息")
	fs.Usage = func() {
		fmt.Println("Lunaris Code CLI v" + config.Version + "（OpenCode 全屏 TUI 引擎）")
		fmt.Println("用法：")
		fmt.Println("  lunaris                         启动全屏 TUI（未登录自动进入登录页）")
		fmt.Println("  lunaris login / --setup         登录或切换 Lunaris 账号与站点")
		fmt.Println("  lunaris logout                  退出并吊销本机设备令牌")
		fmt.Println("  lunaris serve [--port 4096]     启动 OpenCode 兼容本地无头服务（供桌面端/远程连接）")
		fmt.Println("  lunaris run \"你的任务\"           单轮非交互执行")
		fmt.Println("选项：")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *versionFlag {
		fmt.Printf("Lunaris Code CLI v%s (OpenCode Engine)\n", config.Version)
		return nil
	}

	cfg := config.LoadAuth()
	if *hostFlag != "" {
		h, err := client.ValidateHost(*hostFlag)
		if err != nil {
			return err
		}
		if cfg.Host != h {
			cfg = config.AuthConfig{Host: h, Permission: "ask", Brand: "Lunaris"}
		}
	}
	if *modelFlag != "" {
		cfg.Model = *modelFlag
	}
	if *modeFlag != "" {
		cfg.Permission = *modeFlag
	} else if *askFlag {
		cfg.Permission = "ask"
	}
	if *thinkingFlag != "" {
		cfg.Thinking = *thinkingFlag
	}

	cwd := *dirFlag
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	cwd, err := filepath.Abs(cwd)
	if err != nil {
		return err
	}

	cli := client.New(cfg)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *modelsFlag {
		if !cfg.HasSession() {
			return fmt.Errorf("尚未登录，请先运行 lunaris 完成设备授权登录")
		}
		list, err := cli.Models(ctx)
		if err != nil {
			return err
		}
		for _, m := range list {
			fmt.Printf("%-32s  %s\n", m.ID, m.Name)
		}
		return nil
	}

	mcpMgr := mcp.NewManager()
	if !agent.HasOpenCode() {
		mcpMgr.ConnectAll(ctx, cwd)
	}
	defer mcpMgr.Close()

	// Headless single-turn execution when a prompt is passed on CLI args
	task := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if task != "" && !*setupFlag {
		if !cfg.HasSession() {
			return fmt.Errorf("尚未登录，请先运行 lunaris 完成设备授权登录")
		}
		if cfg.Model == "" {
			if list, err := cli.Models(ctx); err == nil && len(list) > 0 {
				cfg.Model = list[0].ID
			}
		}
		sess := config.NewSession(cwd, cfg.Model, cfg.Permission, cfg.Thinking)
		eng := agent.New(cli, mcpMgr)
		skills := config.DiscoverSkills(cwd)
		return eng.RunTurn(ctx, sess, task, cfg.Brand, skills, func(ev agent.Event) {
			switch ev.Type {
			case agent.EvText:
				fmt.Print(ev.Delta)
			case agent.EvToolStart:
				fmt.Fprintf(os.Stderr, "\n[%s] %s\n", ev.Label, ev.Summary)
			case agent.EvError:
				fmt.Fprintf(os.Stderr, "\n错误：%s\n", ev.Error)
			case agent.EvDone:
				fmt.Println()
			}
		}, nil)
	}

	return tui.Run(cli, mcpMgr, cwd, *setupFlag)
}
