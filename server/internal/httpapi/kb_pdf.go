// PDF 文本提取：PDFium 编译成 WebAssembly 后在进程内运行（不需要 cgo 和系统依赖）。
// 解析器关在 wasm 沙箱里，不挂载任何目录、限制内存，恶意文件最多让这一次提取失败。
package httpapi

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/klippa-app/go-pdfium"
	pdferrors "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

const (
	kbMaxPDFPages    = 3000
	kbPDFMemoryPages = 8192 // wasm 页 64KiB，即最多 512MB
	kbPDFTimeout     = 3 * time.Minute
)

var (
	errKBPDF         = errors.New("PDF 打不开，文件可能已损坏")
	errKBPDFPassword = errors.New("PDF 有密码保护，请去掉密码后重新上传")
	errKBPDFScan     = errors.New("PDF 里没有可提取的文字（扫描件或纯图片，暂不支持 OCR）")

	// 第一次用到时才编译模块；只开一个实例，PDF 逐个处理，内存占用可控。
	kbPDFPool = sync.OnceValues(func() (pdfium.Pool, error) {
		return webassembly.Init(webassembly.Config{
			MaxTotal: 1,
			FSConfig: wazero.NewFSConfig(), // 默认会挂载整个根目录，这里什么都不给
			Stdout:   io.Discard,
			Stderr:   io.Discard,
			RuntimeConfig: wazero.NewRuntimeConfig().
				WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
				WithMemoryLimitPages(kbPDFMemoryPages).
				WithCloseOnContextDone(true),
			Context: context.Background(),
		})
	})
)

func pdfText(data []byte) (out string, err error) {
	// wasm 内部出错（如超出内存上限）不能带垮服务
	defer func() {
		if recover() != nil {
			out, err = "", errKBPDF
		}
	}()
	pool, err := kbPDFPool()
	if err != nil {
		return "", errors.New("PDF 解析器启动失败")
	}
	inst, err := pool.GetInstance(kbPDFTimeout)
	if err != nil {
		return "", errors.New("PDF 解析器繁忙，请稍后重新处理")
	}
	defer inst.Close()
	doc, err := inst.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		if errors.Is(err, pdferrors.ErrPassword) {
			return "", errKBPDFPassword
		}
		return "", errKBPDF
	}
	defer inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	n, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return "", errKBPDF
	}
	if n.PageCount > kbMaxPDFPages {
		return "", errKBTooBig
	}
	var b strings.Builder
	runes, deadline := 0, time.Now().Add(kbPDFTimeout)
	for i := range n.PageCount {
		if time.Now().After(deadline) {
			return "", errKBTooBig
		}
		page, err := inst.GetPageText(&requests.GetPageText{Page: requests.Page{ByIndex: &requests.PageByIndex{Document: doc.Document, Index: i}}})
		if err != nil {
			return "", errKBPDF
		}
		t := strings.TrimSpace(strings.ReplaceAll(page.Text, "￾", ""))
		if t == "" {
			continue
		}
		if runes += utf8.RuneCountInString(t); runes > kbMaxTextRunes {
			return "", errKBTooBig
		}
		b.WriteString(t)
		b.WriteString("\n\n")
	}
	if b.Len() == 0 {
		return "", errKBPDFScan
	}
	return b.String(), nil
}
