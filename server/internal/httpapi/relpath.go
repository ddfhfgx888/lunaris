package httpapi

import (
	"path"
	"strings"
)

// cleanRelPath 把上传时带来的相对路径整理成安全的“目录/文件名”形式；
// 空、绝对路径、含 .. 或过长的一律返回空串（调用方改用普通文件名）。
func cleanRelPath(p string) string {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	if p == "" || strings.HasPrefix(p, "/") || len(p) > 200 {
		return ""
	}
	c := path.Clean(p)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") || strings.Contains(c, "/../") {
		return ""
	}
	for _, seg := range strings.Split(c, "/") {
		if seg == "" || strings.ContainsAny(seg, "\x00") {
			return ""
		}
	}
	return c
}
