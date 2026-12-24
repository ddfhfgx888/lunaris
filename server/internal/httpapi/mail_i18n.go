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
	text := what + " verification code: " + code + "\n\nValid for 10 minutes and usable once. Never share it with anyone.\n"
	body := `<p>` + htmlEsc(what) + ` verification code:</p>` +
		`<p style="font-size:28px;font-weight:700;letter-spacing:6px;margin:12px 0">` + htmlEsc(code) + `</p>` +
		`<p>Valid for 10 minutes and usable once. Never share it with anyone.</p>`
	if resetLink != "" {
		text += "\nOpen the reset page: " + resetLink + "\n"
		body += `<p><a href="` + htmlEsc(resetLink) + `" style="color:#c96442">Open the password reset page</a></p>`
	}
	text += "\nIf this wasn't you, ignore this email.\n— " + brand
	return mailer.Message{To: to, Subject: brand + " verification code: " + code, Text: text, HTML: englishMailHTML(brand, "Verification code", body)}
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
