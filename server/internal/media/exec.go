// Package media 是视频理解的媒体处理器：ffprobe 探测 → 抽音轨按段切分 → 场景检测 + 均匀采样抽帧。
//
// 安全约束（见 api/CHANGES.md 第 73 节）：
//   - 只调用管理员配置路径上的 ffmpeg / ffprobe（检测不到则视频功能关闭），参数全部由本包按固定模板拼接，绝不透传用户输入；
//   - 输入一律是本包写进临时目录的本地文件，所有调用都带 -protocol_whitelist file 与 -format_whitelist（只允许常见音视频容器），
//     并用 -f 固定探测出的解复用器，防 HLS / concat 之类引用外部 URL 或其它本地文件；
//   - 每次调用有超时、输出大小上限（-fs）、线程数上限，Linux 上以 nice 降低优先级；子进程只拿到最小环境变量；
//   - 临时目录用后即删（成功或失败都删）。
package media

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Tools 是外部命令的位置与运行限制。零值不可用：FFmpeg / FFprobe 必须是可执行文件的路径（或 PATH 中的命令名）。
type Tools struct {
	FFmpeg, FFprobe string
	// Threads：传给 ffmpeg 的 -threads（0 = 2）
	Threads int
	// Nice：Linux 上用 nice -n 10 启动子进程（找不到 nice 时忽略）
	Nice bool
	// TempDir：临时目录的父目录（空 = 系统临时目录）
	TempDir string
	// ExtraEnv：额外传给子进程的环境变量（仅测试用：假 ffmpeg 靠它识别自己的角色）
	ExtraEnv []string
}

// capBuffer 只保留前 max 字节，防止子进程的输出撑爆内存。
type capBuffer struct {
	buf bytes.Buffer
	max int
	mu  sync.Mutex
}

func (c *capBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := c.max - c.buf.Len(); room > 0 {
		if len(p) > room {
			c.buf.Write(p[:room])
		} else {
			c.buf.Write(p)
		}
	}
	return len(p), nil
}

func (c *capBuffer) Bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.buf.Bytes())
}

var errTimeout = errors.New("timeout")

// minimalEnv 只保留运行所需的环境变量（不把后端的数据库地址、密钥等泄露给子进程）。
func (t Tools) minimalEnv() []string {
	var env []string
	for _, k := range []string{"PATH", "SystemRoot", "TEMP", "TMP", "TMPDIR", "LANG"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return append(env, t.ExtraEnv...)
}

// run 执行一条命令：dir 为工作目录（输出文件用相对名写在这里），超时后杀进程。
// stdout 最多保留 outMax 字节，stderr 最多 256KB（errMax>0 时用 errMax）。
func (t Tools) run(ctx context.Context, bin string, args []string, dir string, timeout time.Duration, outMax, errMax int) (stdout, stderr []byte, err error) {
	if bin == "" {
		return nil, nil, errors.New("命令未配置")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	name, full := bin, args
	if t.Nice && runtime.GOOS == "linux" {
		if nice, lerr := exec.LookPath("nice"); lerr == nil {
			name, full = nice, append([]string{"-n", "10", bin}, args...)
		}
	}
	cmd := exec.CommandContext(ctx, name, full...)
	cmd.Dir = dir
	cmd.Env = t.minimalEnv()
	cmd.Stdin = nil
	if errMax <= 0 {
		errMax = 256 << 10
	}
	ob, eb := &capBuffer{max: outMax}, &capBuffer{max: errMax}
	cmd.Stdout, cmd.Stderr = ob, eb
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		err = errTimeout
	}
	return ob.Bytes(), eb.Bytes(), err
}

func (t Tools) threads() string {
	n := t.Threads
	if n <= 0 {
		n = 2
	}
	if n > 16 {
		n = 16
	}
	return itoa(n)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// versionLine 取 `-version` 输出的第一行（检测用）。
func firstLine(b []byte) string {
	s := strings.TrimSpace(string(b))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
