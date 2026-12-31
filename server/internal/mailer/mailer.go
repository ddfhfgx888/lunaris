// Package mailer：基于标准库 net/smtp 的轻量 SMTP 发信（STARTTLS / SSL / 明文），不引入第三方依赖。
// 连接由调用方提供的拨号函数建立（生产用 netguard.Dial，拒绝内网地址）。
package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// Config 是发信所需的 SMTP 配置。Encryption：starttls | ssl | none。
type Config struct {
	Host        string
	Port        int
	Encryption  string
	Username    string
	Password    string
	FromName    string
	FromAddress string
	ReplyTo     string
}

// Message 是一封邮件。Text 必填，HTML 可空。
type Message struct {
	To          string
	Subject     string
	Text        string
	HTML        string
	FromAddress string            // 可选覆盖默认发件人邮箱（如 support@lunariscloud.com）
	FromName    string            // 可选覆盖默认发件人名称
	ReplyTo     string            // 可选覆盖默认 Reply-To
	MessageID   string            // 可选固定 Message-ID（留空自动生成）
	InReplyTo   string            // 可选邮件线程 In-Reply-To
	References  []string          // 可选邮件线程 References
	Headers     map[string]string // 可选附加邮件头（自动校验无换行）
}

// Dialer 建立到 SMTP 服务器的 TCP 连接。
type Dialer func(ctx context.Context, network, addr string) (net.Conn, error)

// Timeout 是单次发信（连接 + 会话）的总时限。
var Timeout = 30 * time.Second

var errHeader = errors.New("邮件头含非法字符")

func clean(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n") {
		return "", errHeader
	}
	return strings.TrimSpace(s), nil
}

// Validate 检查配置是否完整、地址是否合法（不连接服务器）。
func (c Config) Validate() error {
	if strings.TrimSpace(c.Host) == "" || strings.ContainsAny(c.Host, " /\r\n") {
		return errors.New("SMTP 主机不正确")
	}
	if c.Port <= 0 || c.Port > 65535 {
		return errors.New("SMTP 端口不正确")
	}
	switch c.Encryption {
	case "starttls", "ssl", "none":
	default:
		return errors.New("加密方式只能是 starttls / ssl / none")
	}
	if _, err := mail.ParseAddress(c.FromAddress); err != nil {
		return errors.New("发件人地址不正确")
	}
	if c.ReplyTo != "" {
		if _, err := mail.ParseAddress(c.ReplyTo); err != nil {
			return errors.New("回复地址不正确")
		}
	}
	if _, err := clean(c.FromName); err != nil {
		return errors.New("发件人名称不能含换行")
	}
	return nil
}

// Send 发送一封邮件。错误信息不包含正文。
func Send(ctx context.Context, cfg Config, m Message, dial Dialer) error {
	_, err := SendWithID(ctx, cfg, m, dial)
	return err
}

// SendWithID 发送一封邮件并返回实际写入的 RFC5322 Message-ID（便于持久化串联后续回信线程）。
func SendWithID(ctx context.Context, cfg Config, m Message, dial Dialer) (string, error) {
	if strings.TrimSpace(m.FromAddress) != "" {
		cfg.FromAddress = strings.TrimSpace(m.FromAddress)
	}
	if strings.TrimSpace(m.FromName) != "" {
		cfg.FromName = strings.TrimSpace(m.FromName)
	}
	if strings.TrimSpace(m.ReplyTo) != "" {
		cfg.ReplyTo = strings.TrimSpace(m.ReplyTo)
	}
	if err := cfg.Validate(); err != nil {
		return "", err
	}
	to, err := mail.ParseAddress(m.To)
	if err != nil {
		return "", errors.New("收件人地址不正确")
	}
	msgID, raw, err := build(cfg, to.Address, m)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	host := strings.TrimSpace(cfg.Host)
	conn, err := dial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(cfg.Port)))
	if err != nil {
		return "", fmt.Errorf("连接 SMTP 服务器失败：%w", err)
	}
	dl, _ := ctx.Deadline()
	_ = conn.SetDeadline(dl)
	tlsCfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if cfg.Encryption == "ssl" {
		tc := tls.Client(conn, tlsCfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			conn.Close()
			return "", fmt.Errorf("TLS 握手失败：%w", err)
		}
		conn = tc
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return "", fmt.Errorf("SMTP 握手失败：%w", err)
	}
	defer c.Close()
	if err := c.Hello(heloName(cfg.FromAddress)); err != nil {
		return "", fmt.Errorf("EHLO 失败：%w", err)
	}
	if cfg.Encryption == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return "", errors.New("服务器不支持 STARTTLS（可改用 SSL 端口 465）")
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return "", fmt.Errorf("STARTTLS 失败：%w", err)
		}
	}
	if cfg.Username != "" {
		ok, params := c.Extension("AUTH")
		if !ok {
			return "", errors.New("服务器不支持登录认证（AUTH）")
		}
		var a smtp.Auth
		if strings.Contains(strings.ToUpper(params), "PLAIN") {
			a = smtp.PlainAuth("", cfg.Username, cfg.Password, host)
		} else if strings.Contains(strings.ToUpper(params), "LOGIN") {
			a = &loginAuth{cfg.Username, cfg.Password, host}
		} else {
			return "", errors.New("服务器只支持不认识的认证方式：" + params)
		}
		if err := c.Auth(a); err != nil {
			return "", fmt.Errorf("SMTP 登录失败：%w", err)
		}
	}
	if err := c.Mail(cfg.FromAddress); err != nil {
		return "", fmt.Errorf("MAIL FROM 被拒绝：%w", err)
	}
	if err := c.Rcpt(to.Address); err != nil {
		return "", fmt.Errorf("收件人被拒绝：%w", err)
	}
	w, err := c.Data()
	if err != nil {
		return "", fmt.Errorf("DATA 失败：%w", err)
	}
	if _, err := w.Write(raw); err != nil {
		return "", fmt.Errorf("写入邮件失败：%w", err)
	}
	if err := w.Close(); err != nil {
		return "", fmt.Errorf("服务器拒收邮件：%w", err)
	}
	_ = c.Quit()
	return msgID, nil
}

func heloName(from string) string {
	if i := strings.LastIndex(from, "@"); i >= 0 && i+1 < len(from) {
		return from[i+1:]
	}
	return "localhost"
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func build(cfg Config, to string, m Message) (string, []byte, error) {
	subject, err := clean(m.Subject)
	if err != nil {
		return "", nil, err
	}
	name, _ := clean(cfg.FromName)
	from := (&mail.Address{Name: name, Address: cfg.FromAddress}).String()
	msgID, err := clean(m.MessageID)
	if err != nil {
		return "", nil, err
	}
	if msgID == "" {
		msgID = "<" + randHex(16) + "@" + heloName(cfg.FromAddress) + ">"
	} else if !strings.HasPrefix(msgID, "<") {
		msgID = "<" + msgID + ">"
	}
	var b bytes.Buffer
	hdr := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	hdr("From", from)
	hdr("To", to)
	if cfg.ReplyTo != "" {
		hdr("Reply-To", cfg.ReplyTo)
	}
	hdr("Subject", mime.BEncoding.Encode("utf-8", subject))
	hdr("Date", time.Now().Format(time.RFC1123Z))
	hdr("Message-ID", msgID)
	if irt, err := clean(m.InReplyTo); err == nil && irt != "" {
		if !strings.HasPrefix(irt, "<") {
			irt = "<" + irt + ">"
		}
		hdr("In-Reply-To", irt)
	}
	if len(m.References) > 0 {
		refs := make([]string, 0, len(m.References))
		for _, r := range m.References {
			if rc, err := clean(r); err == nil && rc != "" {
				if !strings.HasPrefix(rc, "<") {
					rc = "<" + rc + ">"
				}
				refs = append(refs, rc)
			}
		}
		if len(refs) > 0 {
			hdr("References", strings.Join(refs, " "))
		}
	}
	for k, v := range m.Headers {
		ck, err1 := clean(k)
		cv, err2 := clean(v)
		if err1 == nil && err2 == nil && ck != "" && cv != "" {
			hdr(ck, cv)
		}
	}
	hdr("MIME-Version", "1.0")
	part := func(ct, body string) {
		b.WriteString("Content-Type: " + ct + "; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
		enc := base64.StdEncoding.EncodeToString([]byte(body))
		for len(enc) > 76 {
			b.WriteString(enc[:76] + "\r\n")
			enc = enc[76:]
		}
		b.WriteString(enc + "\r\n")
	}
	if m.HTML == "" {
		part("text/plain", m.Text)
		return msgID, b.Bytes(), nil
	}
	boundary := "lx-" + randHex(12)
	hdr("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
	b.WriteString("\r\n--" + boundary + "\r\n")
	part("text/plain", m.Text)
	b.WriteString("--" + boundary + "\r\n")
	part("text/html", m.HTML)
	b.WriteString("--" + boundary + "--\r\n")
	return msgID, b.Bytes(), nil
}

// loginAuth：部分服务器（如 Exchange / Outlook）只提供 AUTH LOGIN。与 PlainAuth 一样只在 TLS 或本机连接上发送口令。
type loginAuth struct{ user, pass, host string }

func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && server.Name != "localhost" && server.Name != "127.0.0.1" && server.Name != "::1" {
		return "", nil, errors.New("unencrypted connection")
	}
	if server.Name != a.host {
		return "", nil, errors.New("wrong host name")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(from []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(string(from))) {
	case "username:":
		return []byte(a.user), nil
	case "password:":
		return []byte(a.pass), nil
	}
	return nil, errors.New("意外的 LOGIN 质询")
}
