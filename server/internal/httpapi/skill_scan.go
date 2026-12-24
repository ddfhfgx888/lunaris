package httpapi

import "regexp"

// 安全扫描：只做静态提示，不阻止上传。技能脚本只会在云端沙箱里运行。
var skillRisks = []struct {
	re   *regexp.Regexp
	note string
}{
	{regexp.MustCompile(`(?i)\b(curl|wget)\b[^\n]*https?://`), "脚本会访问外部网址"},
	{regexp.MustCompile(`(?i)rm\s+-rf\s+/|mkfs|dd\s+if=`), "包含高危的删除或磁盘命令"},
	{regexp.MustCompile(`(?i)base64\s+(-d|--decode)|eval\s*\(|exec\s*\(`), "包含动态执行或编码后的代码"},
	{regexp.MustCompile(`(?i)(api[_-]?key|secret|password|token)\s*[:=]\s*['"][^'"]{8,}`), "疑似写死了密钥或密码"},
}

func scanSkillText(name string, b []byte) []string {
	var out []string
	for _, r := range skillRisks {
		if r.re.Match(b) {
			out = append(out, name+"："+r.note)
		}
	}
	return out
}
