package httpapi

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Code 会话的“上传压缩包”入口：POST /files 上传 zip / tar.gz → POST /chats 带 code.archiveFileId。
//
// 现有的沙箱 agent 没有“解压”接口，所以解压分两步：
//  1. 后端在进程内逐条校验压缩包（路径、类型、数量、大小、压缩比），把合格的条目重新打成一个只含普通文件与目录的干净 tar.gz；
//  2. 把这个 tar.gz 分块写进沙箱，由沙箱里的 tar 解到会话目录。
//
// 因此即使沙箱端的 tar 有差异，进入它的也只有后端规范化过的条目，不会出现 ..、绝对路径、链接或设备文件。

// archiveLimits 是解压限制；做成变量只是为了让测试能调小。
type archiveLimitsT struct {
	Entries int   // 条目数上限（含被忽略的）
	File    int64 // 单文件解压后大小
	Total   int64 // 全部解压后大小
}

var archiveLimits = archiveLimitsT{Entries: 20000, File: 50 << 20, Total: 500 << 20}

const (
	archiveMaxRatio   = 100 // 整体压缩比（解压后 / 压缩包）超过它，且解压后超过 archiveRatioFloor，视为异常
	archiveRatioFloor = 10 << 20
	archiveMaxSegment = 255
	archiveMaxPath    = 1024
	archiveMaxDepth   = 40
)

type archiveError struct {
	status int
	code   string
	msg    string
}

func (e *archiveError) Error() string { return e.msg }

func archInvalid(format string, a ...any) *archiveError {
	return &archiveError{400, "code.archive_invalid", fmt.Sprintf(format, a...)}
}

func archTooLarge(format string, a ...any) *archiveError {
	return &archiveError{413, "code.archive_too_large", fmt.Sprintf(format, a...)}
}

// archiveStats 描述规范化之后的结果。
type archiveStats struct {
	Files, Dirs int
	Bytes       int64 // 解压后的总字节数
	Stripped    bool  // 是否去掉了唯一的顶层目录
}

type archEntry struct {
	name string // 规范化后的相对路径，不带结尾 /
	dir  bool
	size int64
	exec bool
	mod  time.Time
	idx  int // 在源压缩包里的序号
}

var driveRe = regexp.MustCompile(`^[A-Za-z]:`)

func quoteName(s string) string { return fmt.Sprintf("%q", trunc(s, 80)) }

// cleanArchiveName 规范化压缩包里的条目名。skip=true 表示静默忽略（__MACOSX、.DS_Store、目录自身）。
func cleanArchiveName(raw string) (name string, skip bool, err *archiveError) {
	if raw == "" {
		return "", true, nil
	}
	if !utf8.ValidString(raw) {
		return "", false, archInvalid("压缩包里有文件名不是 UTF-8 编码（%s），请用支持 UTF-8 的工具重新打包", quoteName(strings.ToValidUTF8(raw, "?")))
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", false, archInvalid("压缩包里有文件名含控制字符（%s）", quoteName(raw))
		}
	}
	if strings.Contains(raw, `\`) {
		return "", false, archInvalid("压缩包里有文件名含反斜杠（%s），请用标准的 zip 工具打包", quoteName(raw))
	}
	if strings.HasPrefix(raw, "/") || driveRe.MatchString(raw) {
		return "", false, archInvalid("压缩包里有绝对路径或带盘符的文件名（%s）", quoteName(raw))
	}
	var segs []string
	for _, seg := range strings.Split(raw, "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			return "", false, archInvalid("压缩包里有试图跳出目录的路径（%s）", quoteName(raw))
		}
		if len(seg) > archiveMaxSegment {
			return "", false, archInvalid("压缩包里有文件名过长（超过 %d 字节）", archiveMaxSegment)
		}
		if seg == "__MACOSX" {
			return "", true, nil
		}
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return "", true, nil
	}
	if segs[len(segs)-1] == ".DS_Store" {
		return "", true, nil
	}
	if len(segs) > archiveMaxDepth {
		return "", false, archInvalid("压缩包里有目录层级过深的文件（超过 %d 层）", archiveMaxDepth)
	}
	name = strings.Join(segs, "/")
	if len(name) > archiveMaxPath {
		return "", false, archInvalid("压缩包里有路径过长的文件（超过 %d 字节）", archiveMaxPath)
	}
	return name, false, nil
}

// planArchive 对已收集的条目做整体检查，并决定是否去掉唯一的顶层目录。
func planArchive(in []archEntry, compressedLen int) ([]archEntry, bool, *archiveError) {
	var total int64
	files := map[string]bool{}
	dirs := map[string]bool{}
	for _, e := range in {
		if !e.dir {
			if e.size > archiveLimits.File {
				return nil, false, archTooLarge("压缩包里的文件 %s 解压后超过 %dMB 的单文件上限", quoteName(e.name), archiveLimits.File>>20)
			}
			total += e.size
			if total > archiveLimits.Total {
				return nil, false, archTooLarge("压缩包解压后总大小超过 %dMB 的上限", archiveLimits.Total>>20)
			}
		}
		if e.dir {
			dirs[e.name] = true
		} else {
			if files[e.name] {
				return nil, false, archInvalid("压缩包里有重复的文件 %s", quoteName(e.name))
			}
			files[e.name] = true
		}
	}
	if total > archiveRatioFloor && total > int64(compressedLen)*archiveMaxRatio {
		return nil, false, archInvalid("压缩包的压缩比异常（疑似压缩炸弹），已拒绝")
	}
	for f := range files {
		if dirs[f] {
			return nil, false, archInvalid("压缩包里 %s 既是文件又是目录", quoteName(f))
		}
		for i := 0; i < len(f); i++ {
			if f[i] == '/' && files[f[:i]] {
				return nil, false, archInvalid("压缩包里 %s 既是文件又是目录", quoteName(f[:i]))
			}
		}
	}
	for d := range dirs {
		for i := 0; i < len(d); i++ {
			if d[i] == '/' && files[d[:i]] {
				return nil, false, archInvalid("压缩包里 %s 既是文件又是目录", quoteName(d[:i]))
			}
		}
	}
	// 只有一个顶层目录（常见于 GitHub 下载、Finder 压缩）→ 去掉这一层
	stripped := false
	if len(in) > 0 {
		top := strings.SplitN(in[0].name, "/", 2)[0]
		same := true
		for _, e := range in {
			if strings.SplitN(e.name, "/", 2)[0] != top || (e.name == top && !e.dir) {
				same = false
				break
			}
		}
		if same {
			stripped = true
			out := in[:0:0]
			for _, e := range in {
				if e.name == top {
					continue
				}
				e.name = e.name[len(top)+1:]
				out = append(out, e)
			}
			in = out
		}
	}
	nfiles := 0
	for _, e := range in {
		if !e.dir {
			nfiles++
		}
	}
	if nfiles == 0 {
		return nil, false, archInvalid("压缩包里没有可用的文件")
	}
	return in, stripped, nil
}

// limitedStream 限制 tar.gz 解压流的总字节数，防压缩炸弹。
type limitedStream struct {
	r io.Reader
	n int64
}

var errStreamTooBig = errors.New("stream too big")

func (l *limitedStream) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, errStreamTooBig
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.r.Read(p)
	l.n -= int64(n)
	return n, err
}

func tarStreamBudget() int64 {
	return archiveLimits.Total + int64(archiveLimits.Entries)*2048 + (1 << 20)
}

// buildSanitizedTar 校验压缩包并把合格内容写成干净的 tar.gz（写入 dst）。
// 只认文件内容：zip 魔数 PK\x03\x04，或 gzip 魔数 1f 8b（tar.gz / tgz）。
func buildSanitizedTar(data []byte, dst io.Writer) (archiveStats, *archiveError) {
	switch {
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		return sanitizeZip(data, dst)
	case bytes.HasPrefix(data, []byte("PK\x05\x06")):
		return archiveStats{}, archInvalid("压缩包是空的")
	case bytes.HasPrefix(data, []byte{0x1f, 0x8b}):
		return sanitizeTarGz(data, dst)
	}
	return archiveStats{}, archInvalid("这不是 zip 或 tar.gz 压缩包（按文件内容判断，不看扩展名）")
}

func tarHeader(e archEntry) *tar.Header {
	mod := e.mod
	if mod.IsZero() || mod.Year() < 1980 {
		mod = time.Now()
	}
	h := &tar.Header{Name: e.name, ModTime: mod.Truncate(time.Second)}
	switch {
	case e.dir:
		h.Typeflag, h.Name, h.Mode = tar.TypeDir, e.name+"/", 0o755
	case e.exec:
		h.Typeflag, h.Size, h.Mode = tar.TypeReg, e.size, 0o755
	default:
		h.Typeflag, h.Size, h.Mode = tar.TypeReg, e.size, 0o644
	}
	return h
}

func sanitizeZip(data []byte, dst io.Writer) (archiveStats, *archiveError) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return archiveStats{}, archInvalid("压缩包已损坏或格式不受支持")
	}
	if len(zr.File) > archiveLimits.Entries {
		return archiveStats{}, archTooLarge("压缩包里的条目超过 %d 个", archiveLimits.Entries)
	}
	var entries []archEntry
	for i, f := range zr.File {
		mode := f.Mode()
		name, skip, aerr := cleanArchiveName(f.Name)
		if aerr != nil {
			return archiveStats{}, aerr
		}
		if skip {
			continue
		}
		if mode&os.ModeSymlink != 0 {
			return archiveStats{}, archInvalid("压缩包里有符号链接（%s），出于安全不允许，请去掉后重新打包", quoteName(f.Name))
		}
		isDir := mode.IsDir() || strings.HasSuffix(f.Name, "/")
		if !isDir && !mode.IsRegular() {
			return archiveStats{}, archInvalid("压缩包里有特殊文件（%s），出于安全不允许", quoteName(f.Name))
		}
		if f.Flags&0x1 != 0 {
			return archiveStats{}, archInvalid("不支持加密的压缩包")
		}
		if !isDir && f.UncompressedSize64 > uint64(archiveLimits.File) {
			return archiveStats{}, archTooLarge("压缩包里的文件 %s 解压后超过 %dMB 的单文件上限", quoteName(f.Name), archiveLimits.File>>20)
		}
		entries = append(entries, archEntry{name: name, dir: isDir, size: int64(f.UncompressedSize64), exec: mode&0o111 != 0, mod: f.Modified, idx: i})
	}
	plan, stripped, aerr := planArchive(entries, len(data))
	if aerr != nil {
		return archiveStats{}, aerr
	}
	gz, _ := gzip.NewWriterLevel(dst, gzip.BestSpeed)
	tw := tar.NewWriter(gz)
	st := archiveStats{Stripped: stripped}
	for _, e := range plan {
		if err := tw.WriteHeader(tarHeader(e)); err != nil {
			return st, archInvalid("压缩包内容无法处理")
		}
		if e.dir {
			st.Dirs++
			continue
		}
		rc, err := zr.File[e.idx].Open()
		if err != nil {
			return st, archInvalid("压缩包已损坏或格式不受支持")
		}
		// 只读声明的大小，再多读一个字节确认没有更多内容：声明与实际不符一律拒绝，边解压边累计，不信任头部
		n, err := io.Copy(tw, io.LimitReader(rc, e.size))
		var extra [1]byte
		m, rerr := rc.Read(extra[:])
		_ = rc.Close()
		if err != nil || n != e.size || m != 0 || (rerr != nil && rerr != io.EOF) {
			return st, archInvalid("压缩包里的文件 %s 已损坏或大小与声明不符", quoteName(e.name))
		}
		st.Files++
		st.Bytes += n
	}
	if tw.Close() != nil || gz.Close() != nil {
		return st, archInvalid("压缩包内容无法处理")
	}
	return st, nil
}

func sanitizeTarGz(data []byte, dst io.Writer) (archiveStats, *archiveError) {
	open := func() (*tar.Reader, error) {
		gr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return tar.NewReader(&limitedStream{r: gr, n: tarStreamBudget()}), nil
	}
	tarErr := func(err error) *archiveError {
		if errors.Is(err, errStreamTooBig) {
			return archTooLarge("压缩包解压后超过 %dMB 的上限", archiveLimits.Total>>20)
		}
		return archInvalid("压缩包已损坏或格式不受支持")
	}
	// 第一遍：只读头部，收集并校验条目
	tr, err := open()
	if err != nil {
		return archiveStats{}, archInvalid("压缩包已损坏或格式不受支持")
	}
	var entries []archEntry
	count := 0
	for i := 0; ; i++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return archiveStats{}, tarErr(err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if count++; count > archiveLimits.Entries {
			return archiveStats{}, archTooLarge("压缩包里的条目超过 %d 个", archiveLimits.Entries)
		}
		name, skip, aerr := cleanArchiveName(h.Name)
		if aerr != nil {
			return archiveStats{}, aerr
		}
		if skip {
			continue
		}
		isDir := false
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeRegA:
		case tar.TypeDir:
			isDir = true
		case tar.TypeSymlink, tar.TypeLink:
			return archiveStats{}, archInvalid("压缩包里有符号链接或硬链接（%s），出于安全不允许，请去掉后重新打包", quoteName(h.Name))
		default:
			return archiveStats{}, archInvalid("压缩包里有特殊文件（%s），出于安全不允许", quoteName(h.Name))
		}
		if !isDir && h.Size > archiveLimits.File {
			return archiveStats{}, archTooLarge("压缩包里的文件 %s 解压后超过 %dMB 的单文件上限", quoteName(h.Name), archiveLimits.File>>20)
		}
		entries = append(entries, archEntry{name: name, dir: isDir, size: h.Size, exec: h.Mode&0o111 != 0, mod: h.ModTime, idx: i})
	}
	plan, stripped, aerr := planArchive(entries, len(data))
	if aerr != nil {
		return archiveStats{}, aerr
	}
	byIdx := make(map[int]archEntry, len(plan))
	for _, e := range plan {
		byIdx[e.idx] = e
	}
	// 第二遍：按同样的顺序复制内容
	tr, err = open()
	if err != nil {
		return archiveStats{}, archInvalid("压缩包已损坏或格式不受支持")
	}
	gz, _ := gzip.NewWriterLevel(dst, gzip.BestSpeed)
	tw := tar.NewWriter(gz)
	st := archiveStats{Stripped: stripped}
	for i := 0; ; i++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return st, tarErr(err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		e, ok := byIdx[i]
		if !ok {
			continue
		}
		if err := tw.WriteHeader(tarHeader(e)); err != nil {
			return st, archInvalid("压缩包内容无法处理")
		}
		if e.dir {
			st.Dirs++
			continue
		}
		n, err := io.CopyN(tw, tr, e.size)
		if err != nil || n != e.size {
			return st, tarErr(err)
		}
		st.Files++
		st.Bytes += n
	}
	if tw.Close() != nil || gz.Close() != nil {
		return st, archInvalid("压缩包内容无法处理")
	}
	return st, nil
}
