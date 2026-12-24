package httpapi

import (
	"bytes"
	"context"
	"errors"
	"log"
	"mime"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 听写 / 朗读的上游失败处理：同一路由重试一次 → 回退到其它同能力模型 → 统一的中文友好错误。
// 上游原文（响应体、URL）只写服务端日志，不返回给客户端。

var (
	audioRetryBackoff = 500 * time.Millisecond // 重试前的短退避；测试里调小
	audioTotalTimeout = 4 * time.Minute        // 重试 + 回退的总时限
)

const (
	msgTranscribeDown = "语音识别暂时不可用，请稍后重试"
	msgSpeechDown     = "语音朗读暂时不可用，请稍后重试"
	msgBadAudio       = "音频格式不支持或已损坏"
	msgBadSpeechText  = "这段文字暂时无法朗读，请换一段再试"
)

// audioUserFault：上游以 400/413/415/422 拒绝，说明是请求内容本身的问题，换模型也没用。
func audioUserFault(err error) bool {
	var ue *gateway.UpstreamError
	if errors.As(err, &ue) {
		switch ue.Status {
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
			return true
		}
	}
	return false
}

// logAudioErr 把上游错误写进服务端日志（截断，并抹掉密钥）。
func logAudioErr(kind, slug string, err error, keys ...string) {
	msg := trunc(strings.Join(strings.Fields(err.Error()), " "), 300)
	for _, k := range keys {
		if k != "" {
			msg = strings.ReplaceAll(msg, k, "***")
		}
	}
	log.Printf("%s 上游失败 model=%s: %s", kind, slug, msg)
}

// audioAttempt 对模型 m 的路由发起一次调用（内部已按渠道优先级换路由）。
type audioAttempt func(m *transcribeModel, rc routeCand, apiKey string) error

// runAudioFallback 先用选中的模型（可重试的失败在短退避后再试一次），仍失败则依次回退到其它具备同能力、
// 套餐允许、有可用路由、余额足够的模型。返回实际成功的模型；全部失败时返回首个模型的错误。
func (s *Server) runAudioFallback(ctx context.Context, kind, userID, orgID string, cands []transcribeModel,
	first *transcribeModel, firstRoutes []routeCand, try audioAttempt) (*transcribeModel, error) {
	ctx, cancel := context.WithTimeout(ctx, audioTotalTimeout)
	defer cancel()
	run := func(m *transcribeModel, routes []routeCand) error {
		var lastKey string
		return s.tryRoutes(ctx, routes, func(rc routeCand, key string) error {
			lastKey = key
			err := try(m, rc, key)
			if err != nil {
				logAudioErr(kind, m.Slug, err, lastKey)
			}
			return err
		})
	}
	err := run(first, firstRoutes)
	if err == nil {
		return first, nil
	}
	firstErr := err
	if audioUserFault(err) || ctx.Err() != nil {
		return nil, firstErr
	}
	if gateway.IsRetryable(err) {
		select {
		case <-time.After(audioRetryBackoff):
		case <-ctx.Done():
			return nil, firstErr
		}
		if err = run(first, firstRoutes); err == nil {
			return first, nil
		}
		if audioUserFault(err) || ctx.Err() != nil {
			return nil, err
		}
		firstErr = err
	}
	// 回退：whisper 这类稳定的模型优先，其余保持原顺序
	others := slices.DeleteFunc(slices.Clone(cands), func(m transcribeModel) bool { return m.Slug == first.Slug })
	slices.SortStableFunc(others, func(a, b transcribeModel) int {
		wa, wb := strings.Contains(strings.ToLower(a.Slug), "whisper-1"), strings.Contains(strings.ToLower(b.Slug), "whisper-1")
		switch {
		case wa && !wb:
			return -1
		case wb && !wa:
			return 1
		}
		return 0
	})
	for _, o := range others {
		if ctx.Err() != nil {
			break
		}
		m, routes := s.pickAudioModel(ctx, []transcribeModel{o}, userID, orgID, kind, o.Slug)
		if m == nil {
			continue
		}
		if m.Price > 0 && s.billGate(ctx, userID, orgID, max(1, microOf(m.Price))) != nil {
			continue
		}
		if run(m, routes) == nil {
			return m, nil
		}
	}
	return nil, firstErr
}

// ---------- 音频格式 ----------

// 上游 Whisper 类按扩展名识别格式，可直接使用的扩展名 → 规范 MIME。
var audioExtMime = map[string]string{
	"flac": "audio/flac", "m4a": "audio/mp4", "mp3": "audio/mpeg", "mp4": "audio/mp4", "mpeg": "audio/mpeg",
	"mpga": "audio/mpeg", "oga": "audio/ogg", "ogg": "audio/ogg", "wav": "audio/wav", "webm": "audio/webm",
}

// 已知但上游不支持（服务端也没有转码）的格式。
var audioUnsupportedExt = map[string]bool{"amr": true, "awb": true, "3gp": true, "3gpp": true, "3g2": true, "aac": true, "adts": true, "caf": true, "wma": true}

var audioMimeExt = map[string]string{
	"audio/webm": "webm", "video/webm": "webm",
	"audio/ogg": "ogg", "application/ogg": "ogg", "audio/opus": "ogg", "audio/x-opus": "ogg",
	"audio/wav": "wav", "audio/x-wav": "wav", "audio/wave": "wav", "audio/vnd.wave": "wav",
	"audio/mpeg": "mp3", "audio/mp3": "mp3", "audio/mpeg3": "mp3", "audio/x-mpeg-3": "mp3", "audio/x-mpeg": "mp3",
	"audio/mp4": "m4a", "audio/x-m4a": "m4a", "audio/m4a": "m4a", "audio/mp4a-latm": "m4a", "video/mp4": "mp4",
	"audio/flac": "flac", "audio/x-flac": "flac",
	"audio/aac": "aac", "audio/x-aac": "aac", "audio/aacp": "aac",
	"audio/amr": "amr", "audio/amr-wb": "amr", "audio/3gpp": "3gp", "audio/3gpp2": "3gp", "video/3gpp": "3gp", "video/3gpp2": "3gp",
}

var errUnsupportedAudio = errors.New("unsupported audio")

// audioFormat 判断上传的音频能否交给上游：返回转发给上游的文件名与 MIME。
// 依据文件内容（amr / 3gp 等明确不支持的格式即使被改名也能识别）、扩展名、MIME（可带参数，如 audio/webm;codecs=opus）。
// 不支持的格式返回 errUnsupportedAudio 与应展示给用户的提示。
func audioFormat(filename, contentType string, audio []byte) (name, mimeType, userMsg string, err error) {
	const unsupportedMsg = "暂不支持该录音格式，请使用 m4a 或 wav 录音"
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(filepath.Base(strings.ReplaceAll(filename, `\`, "/")))), ".")
	mt := ""
	if contentType != "" {
		if v, _, perr := mime.ParseMediaType(contentType); perr == nil {
			mt = strings.ToLower(v)
		} else {
			mt = strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
		}
	}
	if sniffedUnsupported(audio) || audioUnsupportedExt[ext] || audioUnsupportedExt[audioMimeExt[mt]] {
		return "", "", unsupportedMsg, errUnsupportedAudio
	}
	chosen := ""
	if _, ok := audioExtMime[ext]; ok {
		chosen = ext
	} else if e, ok := audioMimeExt[mt]; ok {
		chosen = e
	} else if e := sniffAudio(audio); e != "" {
		chosen = e
	}
	if _, ok := audioExtMime[chosen]; !ok {
		return "", "", "不支持的音频格式，请使用 m4a、wav、mp3、webm 或 ogg", errUnsupportedAudio
	}
	stem := strings.TrimSuffix(filepath.Base(strings.ReplaceAll(filename, `\`, "/")), filepath.Ext(filename))
	if stem == "" || stem == "." || stem == "/" {
		stem = "audio"
	}
	name = filepath.Base(strings.ReplaceAll(filename, `\`, "/"))
	if ext != chosen {
		name = stem + "." + chosen
	}
	return name, audioExtMime[chosen], "", nil
}

// sniffedUnsupported：内容明确是 amr / 3gp / ADTS-aac。
func sniffedUnsupported(b []byte) bool {
	if bytes.HasPrefix(b, []byte("#!AMR")) {
		return true
	}
	if len(b) >= 12 && string(b[4:8]) == "ftyp" {
		brand := string(b[8:12])
		if strings.HasPrefix(brand, "3g") || brand == "3gp4" {
			return true
		}
	}
	return len(b) >= 2 && b[0] == 0xFF && (b[1]&0xF6) == 0xF0 // ADTS AAC：同步字 0xFFFx，layer=00
}

// sniffAudio 在扩展名与 MIME 都认不出时，按魔数猜一个可用格式。
func sniffAudio(b []byte) string {
	switch {
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE":
		return "wav"
	case bytes.HasPrefix(b, []byte("OggS")):
		return "ogg"
	case bytes.HasPrefix(b, []byte{0x1A, 0x45, 0xDF, 0xA3}):
		return "webm"
	case bytes.HasPrefix(b, []byte("fLaC")):
		return "flac"
	case bytes.HasPrefix(b, []byte("ID3")) || (len(b) >= 2 && b[0] == 0xFF && b[1]&0xE0 == 0xE0):
		return "mp3"
	case len(b) >= 12 && string(b[4:8]) == "ftyp":
		return "m4a"
	}
	return ""
}
