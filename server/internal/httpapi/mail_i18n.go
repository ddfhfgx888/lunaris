package httpapi

import (
	"strings"

	"github.com/lunaris-ai/lunaris/server/internal/mailer"
)

// 系统邮件的英文版。语言跟随触发请求的 Accept-Language。

var codePurposeTextEN = map[string]string{
	"register": "Sign up", "login": "Sign in", "reset": "Reset password", "verify": "Verify email",
}

func localizedCodeMail(english bool, brand, to, purpose, code, resetLink string) mailer.Message {
	if !english {
		return codeMail(brand, to, purpose, code, resetLink)
	}
	what := codePurposeTextEN[purpose]
	if what == "" {
		what = "Security verification"
	}
	text := what + " verification code: " + code + "\n\nValid for 10 minutes and usable once. Never share it with anyone.\n"
	body := `<p style="margin:0 0 16px 0">Use the 6-digit one-time code below to complete your <strong>` + htmlEsc(what) + `</strong> request:</p>` +
		`<table role="presentation" width="100%" cellspacing="0" cellpadding="0" border="0" style="margin:18px 0 20px 0"><tr><td align="center" style="padding:22px 16px;background-color:#FAF8F4;border:1px solid #E7E1D6;border-radius:14px">` +
		`<div style="font-family:ui-monospace,'SFMono-Regular',Menlo,Consolas,monospace;font-size:34px;font-weight:700;letter-spacing:10px;color:#1C1917;padding-left:10px">` + htmlEsc(code) + `</div>` +
		`<div style="margin-top:8px;font-size:12px;color:#78716C">Expires in 10 minutes · Single use</div>` +
		`</td></tr></table>` +
		`<p style="margin:0;font-size:13.5px;color:#57534E">Never share this code with anyone. If you did not request it, you can safely ignore this email.</p>`
	if resetLink != "" {
		text += "\nOpen the reset page: " + resetLink + "\n"
		body += `<div style="margin-top:22px"><a href="` + htmlEsc(resetLink) + `" style="display:inline-block;padding:11px 22px;border-radius:999px;background-color:#1C1917;color:#FFFFFF;font-size:14px;font-weight:600;text-decoration:none">Reset Password</a></div>`
	}
	text += "\nIf this wasn't you, ignore this email.\n— " + brand
	return mailer.Message{To: to, Subject: brand + " verification code: " + code, Text: text, HTML: mailHTMLWithOpts(brand, what+" verification code", body, "Security Verification", "This is an automated message; please do not reply. If this wasn't you, ignore it.")}
}

func localizedRegisteredMail(english bool, brand, to string) mailerMessage {
	if !english {
		return noticeRegisteredMail(brand, to)
	}
	text := "Someone (possibly you) tried to sign up to " + brand + " with this email, but it is already registered.\n\nJust sign in; if you forgot the password, choose \"Forgot password?\" on the sign-in page.\nIf this wasn't you, ignore this email.\n— " + brand
	return mailerMessage{To: to, Subject: brand + ": this email is already registered", Text: text,
		HTML: englishMailHTML(brand, "This email is already registered", "<p>Someone (possibly you) tried to sign up with this email, but it is already registered.</p><p>Just sign in; if you forgot the password, choose \"Forgot password?\" on the sign-in page.</p>")}
}

// englishMailHTML 复用同一个外壳，只换掉页脚。
func englishMailHTML(brand, title, body string) string {
	return strings.Replace(mailHTML(brand, title, body), "这是一封系统邮件，请勿直接回复。如果不是你本人操作，请忽略本邮件。",
		"This is an automated message; please do not reply. If this wasn't you, ignore it.", 1)
}
