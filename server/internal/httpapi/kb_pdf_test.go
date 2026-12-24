package httpapi

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"
)

// testPDF 手工拼一个单页 PDF：CID 字体 + ToUnicode，和常见中文 PDF 的取字方式一致。text 为空时页面没有文字。
func testPDF(text string) []byte {
	var codes, cmap strings.Builder
	for i, r := range utf16.Encode([]rune(text)) {
		fmt.Fprintf(&codes, "%04X", i+1)
		fmt.Fprintf(&cmap, "1 beginbfchar <%04X> <%04X> endbfchar\n", i+1, r)
	}
	content := "BT /F1 12 Tf 20 700 Td <" + codes.String() + "> Tj ET"
	if text == "" {
		content = "0 0 100 100 re f"
	}
	uni := "/CIDInit /ProcSet findresource begin 12 dict begin begincmap /CMapName /T def /CMapType 2 def\n" +
		"1 begincodespacerange <0000> <FFFF> endcodespacerange\n" + cmap.String() + "endcmap CMapName currentdict /CMap defineresource pop end end"
	stream := func(s string) string { return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(s), s) }
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
		stream(content),
		"<< /Type /Font /Subtype /Type0 /BaseFont /T /Encoding /Identity-H /DescendantFonts [6 0 R] /ToUnicode 7 0 R >>",
		"<< /Type /Font /Subtype /CIDFontType2 /BaseFont /T /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /DW 1000 >>",
		stream(uni),
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func TestKBExtractPDF(t *testing.T) {
	got, err := kbExtract("手册.PDF", testPDF("火箭点火前要三人确认。"))
	if err != nil || got != "火箭点火前要三人确认。" {
		t.Fatalf("中文 PDF 提取: %q %v", got, err)
	}
	if _, err := kbExtract("a.pdf", testPDF("")); !errors.Is(err, errKBPDFScan) {
		t.Fatalf("没有文字的 PDF: %v", err)
	}
	for _, bad := range []string{"%PDF", "not a pdf"} {
		if _, err := kbExtract("a.pdf", []byte(bad)); !errors.Is(err, errKBPDF) {
			t.Fatalf("损坏的 PDF %q: %v", bad, err)
		}
	}
	// 前面失败过之后，解析器还能继续用
	if got, err = kbExtract("b.pdf", testPDF("第二份")); err != nil || got != "第二份" {
		t.Fatalf("再次提取: %q %v", got, err)
	}
}
