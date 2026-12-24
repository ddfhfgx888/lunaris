package httpapi

import (
	"context"
	"html"
	"log"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/mailer"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 发信队列：验证码等邮件异步发送，失败按 mailRetryDelays 重试；日志只记类型、打码后的收件人与错误，不记验证码与正文。
// 队列在进程内存里（单实例部署足够；重启时未发出的邮件丢失，用户可重新获取验证码）。

var mailRetryDelays = []time.Duration{5 * time.Second, 30 * time.Second} // 共 3 次尝试；测试会改小

const (
	mailQueueSize    = 256
	mailGlobalPerMin = 120 // 全站每分钟最多发出的邮件数（防止被滥用刷信）
)

type mailerMessage = mailer.Message

type mailJob struct {
	kind string // code:register / code:reset / … 只用于日志
	msg  mailer.Message
}

type mailQueue struct {
	once sync.Once
	ch   chan mailJob
	wg   sync.WaitGroup
}

func (s *Server) mailDial(ctx context.Context, network, addr string) (net.Conn, error) {
	return netguard.Dial(ctx, network, addr, s.AllowPrivateNet)
}

func (s *Server) sendMailNow(ctx context.Context, cfg mailer.Config, m mailer.Message) error {
	return mailer.Send(ctx, cfg, m, s.mailDial)
}

// enqueueMail 把邮件放进队列；队列满或超过全站频率时丢弃并记日志（调用方对外响应不变）。
func (s *Server) enqueueMail(kind string, m mailer.Message) {
	s.mailq.once.Do(func() {
		s.mailq.ch = make(chan mailJob, mailQueueSize)
		go s.mailWorker()
	})
	if ok, _ := s.limiter.allow("mail:global", mailGlobalPerMin); !ok {
		log.Printf("邮件未发送（%s → %s）：超过全站每分钟发信上限", kind, maskEmail(m.To))
		return
	}
	s.mailq.wg.Add(1)
	select {
	case s.mailq.ch <- mailJob{kind, m}:
	default:
		s.mailq.wg.Done()
		log.Printf("邮件未发送（%s → %s）：发信队列已满", kind, maskEmail(m.To))
	}
}

func (s *Server) mailWorker() {
	for j := range s.mailq.ch {
		s.deliver(j)
		s.mailq.wg.Done()
	}
}

func (s *Server) deliver(j mailJob) {
	for attempt := 0; ; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), mailer.Timeout+5*time.Second)
		cfg, _, ok := s.emailCfg(ctx)
		var err error
		if !ok {
			err = errMailDisabled
		} else {
			err = s.sendMailNow(ctx, cfg, j.msg)
		}
		cancel()
		if err == nil {
			return
		}
		if err == errMailDisabled || attempt >= len(mailRetryDelays) {
			log.Printf("邮件发送失败（%s → %s，第 %d 次，放弃）：%v", j.kind, maskEmail(j.msg.To), attempt+1, err)
			return
		}
		log.Printf("邮件发送失败（%s → %s，第 %d 次，稍后重试）：%v", j.kind, maskEmail(j.msg.To), attempt+1, err)
		time.Sleep(mailRetryDelays[attempt])
	}
}

type mailErr string

func (e mailErr) Error() string { return string(e) }

const errMailDisabled = mailErr("邮件服务未启用或配置不完整")

// maskEmail：a***@example.com，日志与审计里用。
func maskEmail(e string) string {
	i := strings.LastIndex(e, "@")
	if i <= 0 {
		return "***"
	}
	return e[:1] + "***" + e[i:]
}

func htmlEsc(s string) string { return html.EscapeString(s) }

// mailHTML：简单的邮件 HTML 外壳（内联样式，兼容主流邮箱客户端）。body 须已转义。
func mailHTML(brand, title, body string) string {
	return `<!doctype html><html><body style="margin:0;padding:24px;background:#f5f5f4;font-family:-apple-system,'Segoe UI','PingFang SC','Microsoft YaHei',sans-serif;color:#191919">` +
		`<div style="max-width:480px;margin:0 auto;background:#fff;border:1px solid #e5e5e5;border-radius:12px;padding:28px">` +
		`<div style="font-size:18px;font-weight:600;margin-bottom:16px">` + htmlEsc(brand) + `</div>` +
		`<div style="font-size:16px;font-weight:600;margin-bottom:12px">` + htmlEsc(title) + `</div>` +
		`<div style="font-size:14px;line-height:1.7">` + body + `</div>` +
		`<div style="margin-top:24px;font-size:12px;color:#737373">这是一封系统邮件，请勿直接回复。如果不是你本人操作，请忽略本邮件。</div>` +
		`</div></body></html>`
}

var codePurposeText = map[string]string{
	"register": "注册账号", "login": "登录", "reset": "重置密码", "verify": "验证邮箱",
}

// codeMail 生成验证码邮件。resetLink 非空时附“打开重置页面”的链接（链接里不含验证码）。
func codeMail(brand, to, purpose, code, resetLink string) mailer.Message {
	what := codePurposeText[purpose]
	subject := brand + " " + what + "验证码：" + code
	text := "你正在" + what + "，验证码是：" + code + "\n\n10 分钟内有效，只能使用一次。请勿把验证码告诉任何人。\n"
	body := `<p>你正在` + htmlEsc(what) + `，验证码是：</p>` +
		`<p style="font-size:28px;font-weight:700;letter-spacing:6px;margin:12px 0">` + htmlEsc(code) + `</p>` +
		`<p>10 分钟内有效，只能使用一次。请勿把验证码告诉任何人。</p>`
	if resetLink != "" {
		text += "\n打开重置页面：" + resetLink + "\n"
		body += `<p><a href="` + htmlEsc(resetLink) + `" style="color:#c96442">打开重置密码页面</a></p>`
	}
	text += "\n如果不是你本人操作，请忽略本邮件。\n— " + brand
	return mailer.Message{To: to, Subject: subject, Text: text, HTML: mailHTML(brand, what+"验证码", body)}
}
