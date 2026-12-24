// 知识库文档的文本提取与切块。
package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	kbMaxTextRunes = 1_000_000
	kbMaxZipPart   = 30 << 20 // 单个压缩部件解压上限（防解压炸弹）
	kbMaxZipTotal  = 60 << 20
	kbChunkRunes   = 800
	kbOverlapRunes = 100
)

var (
	errKBFormat = errors.New("不支持的文件格式（支持 txt、md、csv、代码、html、pdf、docx、xlsx、pptx）")
	errKBEmpty  = errors.New("没有提取到文字内容")
	errKBTooBig = errors.New("文档内容过大")

	htmlDropRe = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	htmlTagRe  = regexp.MustCompile(`(?s)<[^>]*>`)
	blankRe    = regexp.MustCompile(`\n{3,}`)
)

// kbSupported 在上传时就拒绝读不了的格式。
func kbSupported(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return textExts[ext] || ext == ".docx" || ext == ".xlsx" || ext == ".pptx" || ext == ".pdf" || ext == ".htm"
}

func kbExtract(name string, data []byte) (string, error) {
	var text string
	var err error
	switch ext := strings.ToLower(filepath.Ext(name)); ext {
	case ".pdf":
		text, err = pdfText(data)
	case ".docx", ".xlsx", ".pptx":
		text, err = officeText(ext, data)
	default:
		if !kbSupported(name) || !utf8.Valid(data) {
			return "", errKBFormat
		}
		text = strings.TrimPrefix(string(data), "\uFEFF")
		if ext == ".html" || ext == ".htm" {
			text = htmlTagRe.ReplaceAllString(htmlDropRe.ReplaceAllString(text, " "), " ")
		}
	}
	if err != nil {
		return "", err
	}
	// PostgreSQL text 不接受 NUL
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\x00", ""), "\r\n", "\n")
	text = strings.TrimSpace(blankRe.ReplaceAllString(text, "\n\n"))
	if text == "" {
		return "", errKBEmpty
	}
	if utf8.RuneCountInString(text) > kbMaxTextRunes {
		return "", errKBTooBig
	}
	return text, nil
}

// officeText 从 docx / xlsx / pptx 的 XML 部件里取文字。
func officeText(ext string, data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errKBFormat
	}
	parts := map[string]*zip.File{}
	var names []string
	for _, f := range zr.File {
		parts[f.Name] = f
		n := f.Name
		if (ext == ".docx" && n == "word/document.xml") ||
			(ext == ".pptx" && strings.HasPrefix(n, "ppt/slides/slide") && strings.HasSuffix(n, ".xml")) ||
			(ext == ".xlsx" && strings.HasPrefix(n, "xl/worksheets/") && strings.HasSuffix(n, ".xml")) {
			names = append(names, n)
		}
	}
	// slide2 排在 slide10 前面
	slices.SortFunc(names, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	total := 0
	read := func(f *zip.File) ([]byte, error) {
		rc, err := f.Open()
		if err != nil {
			return nil, errKBFormat
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, kbMaxZipPart+1))
		if err != nil {
			return nil, errKBFormat
		}
		total += len(b)
		if len(b) > kbMaxZipPart || total > kbMaxZipTotal {
			return nil, errKBTooBig
		}
		return b, nil
	}
	var shared []string
	if ext == ".xlsx" {
		if f := parts["xl/sharedStrings.xml"]; f != nil {
			b, err := read(f)
			if err != nil {
				return "", err
			}
			shared = sharedStrings(b)
		}
	}
	var out strings.Builder
	for _, n := range names {
		b, err := read(parts[n])
		if err != nil {
			return "", err
		}
		d := xml.NewDecoder(bytes.NewReader(b))
		inText, cellType := false, ""
		for {
			tok, err := d.Token()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				switch t.Name.Local {
				case "t", "v":
					inText = true
				case "c":
					cellType = ""
					for _, a := range t.Attr {
						if a.Name.Local == "t" {
							cellType = a.Value
						}
					}
				case "tab":
					out.WriteByte('\t')
				case "br":
					out.WriteByte('\n')
				}
			case xml.EndElement:
				switch t.Name.Local {
				case "t", "v":
					inText = false
					if ext == ".xlsx" {
						out.WriteByte('\t')
					}
				case "p", "row":
					out.WriteByte('\n')
				}
			case xml.CharData:
				if !inText {
					continue
				}
				if cellType == "s" {
					if i, err := strconv.Atoi(string(t)); err == nil && i >= 0 && i < len(shared) {
						out.WriteString(shared[i])
						continue
					}
				}
				out.Write(t)
			}
			if out.Len() > kbMaxTextRunes*4 {
				return "", errKBTooBig
			}
		}
		out.WriteString("\n\n")
	}
	return out.String(), nil
}

func sharedStrings(b []byte) []string {
	var sst struct {
		SI []struct {
			T string `xml:"t"`
			R []struct {
				T string `xml:"t"`
			} `xml:"r"`
		} `xml:"si"`
	}
	_ = xml.Unmarshal(b, &sst)
	out := make([]string, len(sst.SI))
	for i, si := range sst.SI {
		s := si.T
		for _, r := range si.R {
			s += r.T
		}
		out[i] = s
	}
	return out
}

// kbChunk 按段落 / 行 / 句号边界切块，相邻块重叠一小段，避免答案正好落在切口上。
func kbChunk(text string) []string {
	r := []rune(text)
	var out []string
	for start := 0; start < len(r); {
		end := start + kbChunkRunes
		if end >= len(r) {
			end = len(r)
		} else {
			// 在后半段里找最靠后的自然边界
			best := 0
			for i := end; i > start+kbChunkRunes/2; i-- {
				c := r[i-1]
				if c == '\n' {
					best = i
					break
				}
				if best == 0 && strings.ContainsRune("。！？.!?；;", c) {
					best = i
				}
			}
			if best > 0 {
				end = best
			}
		}
		if c := strings.TrimSpace(string(r[start:end])); c != "" {
			out = append(out, c)
		}
		if end == len(r) {
			break
		}
		start = end - kbOverlapRunes
	}
	return out
}
