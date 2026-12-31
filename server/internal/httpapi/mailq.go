package httpapi

import (
	"context"
	"html"
	"log"
	"net"
	"strconv"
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

// mailHTML：高质感暖石色邮件外壳（table 布局 + 全内联 CSS，兼容 Gmail / Apple Mail / Outlook / QQ 邮箱）。body 须已转义。
func mailHTML(brand, title, body string) string {
	return mailHTMLWithOpts(brand, title, body, "", "这是一封系统邮件，请勿直接回复。如果不是你本人操作，请忽略本邮件。")
}

func mailHTMLWithOpts(brand, title, body, badge, footer string) string {
	if strings.TrimSpace(brand) == "" {
		brand = "Lunaris"
	}
	badgeHTML := ""
	if strings.TrimSpace(badge) != "" {
		badgeHTML = `<span style="display:inline-block;padding:4px 10px;border-radius:999px;background:#F6ECE7;color:#B45331;font-size:11px;font-weight:600;letter-spacing:0.4px;margin-bottom:14px">` + htmlEsc(badge) + `</span>`
	}
	return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light"><title>` + htmlEsc(title) + `</title></head>` +
		`<body style="margin:0;padding:0;background-color:#F5F3EE;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI','PingFang SC','Hiragino Sans GB','Microsoft YaHei',sans-serif;color:#1C1917;-webkit-font-smoothing:antialiased">` +
		`<table role="presentation" width="100%" cellspacing="0" cellpadding="0" border="0" style="background-color:#F5F3EE;padding:36px 16px">` +
		`<tr><td align="center">` +
		`<table role="presentation" width="100%" cellspacing="0" cellpadding="0" border="0" style="max-width:560px;background-color:#FFFFFF;border:1px solid #E7E2D8;border-radius:20px;overflow:hidden;box-shadow:0 8px 28px rgba(28,25,23,0.06)">` +
		`<tr><td style="height:4px;background:linear-gradient(90deg,#C96442 0%,#DF8965 55%,#E9C6B2 100%);font-size:0;line-height:0">&nbsp;</td></tr>` +
		`<tr><td style="padding:28px 32px 0 32px">` +
		`<table role="presentation" cellspacing="0" cellpadding="0" border="0"><tr>` +
		`<td style="width:32px;height:32px;border-radius:9px;background:#FAF8F4;border:1px solid #E5DFD5;text-align:center;vertical-align:middle;font-family:Georgia,'Times New Roman',serif;font-weight:700;font-size:17px;color:#1C1917">L<span style="color:#C96442">.</span></td>` +
		`<td style="padding-left:10px;font-family:Georgia,'Times New Roman',serif;font-size:20px;font-weight:600;letter-spacing:-0.2px;color:#1C1917">` + htmlEsc(brand) + `</td>` +
		`</tr></table>` +
		`</td></tr>` +
		`<tr><td style="padding:22px 32px 28px 32px">` +
		badgeHTML +
		`<h1 style="margin:0 0 14px 0;font-family:Georgia,'PingFang SC','Microsoft YaHei',serif;font-size:22px;line-height:1.35;font-weight:600;color:#1C1917">` + htmlEsc(title) + `</h1>` +
		`<div style="font-size:15px;line-height:1.75;color:#3F3B36">` + body + `</div>` +
		`</td></tr>` +
		`<tr><td style="padding:18px 32px 24px 32px;background-color:#FAF8F4;border-top:1px solid #EFECE6">` +
		`<div style="font-size:12px;line-height:1.65;color:#78716C">` + htmlEsc(footer) + `</div>` +
		`<div style="margin-top:8px;font-size:11px;color:#A8A29E">© ` + htmlEsc(brand) + ` · Powered by Lunaris Cloud</div>` +
		`</td></tr>` +
		`</table>` +
		`</td></tr></table></body></html>`
}

// supportThreadMailHTML：邮件客服（AI 自动回复 / 转人工确认 / 人工坐席回信）专属精美模板。
func supportThreadMailHTML(brand string, ticketNo int64, subject, senderLabel, queueLabel, bodyText, footerNote string) string {
	badge := "工单 #" + strconv.FormatInt(ticketNo, 10)
	if strings.TrimSpace(queueLabel) != "" {
		badge += " · " + queueLabel
	}
	safeLines := strings.ReplaceAll(htmlEsc(strings.TrimSpace(bodyText)), "\n", "<br>")
	body := `<div style="margin:0 0 16px 0;padding:12px 14px;border-radius:12px;background:#FAF8F4;border:1px solid #ECE7DE">` +
		`<div style="font-size:12px;color:#78716C;margin-bottom:4px">处理方</div>` +
		`<div style="font-size:14px;font-weight:600;color:#1C1917">` + htmlEsc(senderLabel) + `</div>` +
		`</div>` +
		`<div style="padding:18px 20px;border-radius:14px;background:#FFFFFF;border:1px solid #EAE5DC;font-size:15px;line-height:1.8;color:#292524">` + safeLines + `</div>` +
		`<p style="margin:18px 0 0 0;font-size:13px;color:#78716C">直接回复本邮件即可在同一工单线程中继续沟通，无需重新开单。</p>`
	if strings.TrimSpace(footerNote) == "" {
		footerNote = "您收到此邮件是因为您联系了 " + brand + " 客户支持（support@lunariscloud.com）。"
	}
	return mailHTMLWithOpts(brand, subject, body, badge, footerNote)
}

var codePurposeText = map[string]string{
	"register": "注册账号", "login": "登录", "reset": "重置密码", "verify": "验证邮箱",
}

// codeMail 生成精美验证码邮件。resetLink 非空时附主按钮链接（链接里不含验证码）。
func codeMail(brand, to, purpose, code, resetLink string) mailer.Message {
	what := codePurposeText[purpose]
	if what == "" {
		what = "安全验证"
	}
	subject := brand + " " + what + "验证码：" + code
	text := "你正在" + what + "，验证码是：" + code + "\n\n10 分钟内有效，只能使用一次。请勿把验证码告诉任何人。\n"
	body := `<p style="margin:0 0 16px 0">你正在进行 <strong>` + htmlEsc(what) + `</strong> 操作，请使用以下 6 位一次性安全验证码完成验证：</p>` +
		`<table role="presentation" width="100%" cellspacing="0" cellpadding="0" border="0" style="margin:18px 0 20px 0"><tr><td align="center" style="padding:22px 16px;background-color:#FAF8F4;border:1px solid #E7E1D6;border-radius:14px">` +
		`<div style="font-family:ui-monospace,'SFMono-Regular',Menlo,Consolas,monospace;font-size:34px;font-weight:700;letter-spacing:10px;color:#1C1917;padding-left:10px">` + htmlEsc(code) + `</div>` +
		`<div style="margin-top:8px;font-size:12px;color:#78716C">10 分钟内有效 · 仅限单次使用</div>` +
		`</td></tr></table>` +
		`<p style="margin:0;font-size:13.5px;color:#57534E">为了保护你的账号安全，请勿将此验证码泄露给任何人。</p>`
	if resetLink != "" {
		text += "\n打开重置页面：" + resetLink + "\n"
		body += `<div style="margin-top:22px"><a href="` + htmlEsc(resetLink) + `" style="display:inline-block;padding:11px 22px;border-radius:999px;background-color:#1C1917;color:#FFFFFF;font-size:14px;font-weight:600;text-decoration:none">打开重置密码页面</a></div>`
	}
	text += "\n如果不是你本人操作，请忽略本邮件。\n— " + brand
	return mailer.Message{To: to, Subject: subject, Text: text, HTML: mailHTMLWithOpts(brand, what+"验证码", body, "安全验证", "这是一封系统安全邮件，请勿直接回复。如果不是你本人操作，请忽略本邮件。")}
}
