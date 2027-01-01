package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"lunaris-cli/internal/agent"
	"lunaris-cli/internal/client"
	"lunaris-cli/internal/config"
	"lunaris-cli/internal/mcp"
	"lunaris-cli/internal/serve"
	"lunaris-cli/internal/tools"
	"lunaris-cli/internal/tui"
)

func TestToolsSafetyAndEditDiff(t *testing.T) {
	dir := t.TempDir()
	// Path escape must fail
	if _, err := tools.Execute(context.Background(), dir, "read_file", `{"path":"../etc/passwd"}`, nil); err == nil {
		t.Fatal("expected path traversal rejection")
	}
	// High-risk shell command must be classified RiskHigh and require approval even in turbo
	meta := tools.Inspect(dir, "run_shell", `{"command":"rm -rf /"}`)
	if meta.Risk != tools.RiskHigh {
		t.Fatalf("expected RiskHigh, got %v", meta.Risk)
	}
	if !tools.NeedsApproval("turbo", meta.Risk, true) {
		t.Fatal("high-risk command must still require approval in turbo mode")
	}
	// Write + edit + read + grep roundtrip
	if _, err := tools.Execute(context.Background(), dir, "write_file", `{"path":"hello.txt","content":"line1\nhello world\nline3\n"}`, nil); err != nil {
		t.Fatalf("write_file: %v", err)
	}
	out, err := tools.Execute(context.Background(), dir, "edit_file", `{"path":"hello.txt","old_string":"hello world","new_string":"hello lunaris"}`, nil)
	if err != nil {
		t.Fatalf("edit_file: %v", err)
	}
	if !strings.Contains(out, "-hello world") || !strings.Contains(out, "+hello lunaris") {
		t.Fatalf("expected unified diff in output: %s", out)
	}
	grepOut, err := tools.Execute(context.Background(), dir, "grep_search", `{"pattern":"lunaris"}`, nil)
	if err != nil || !strings.Contains(grepOut, "hello.txt:2:") {
		t.Fatalf("grep_search failed: %v %s", err, grepOut)
	}
}

func TestDeviceAuthAgentLoopAndServeSSE(t *testing.T) {
	t.Setenv("LUNARIS_HOME", t.TempDir())
	workDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(workDir, "note.txt"), []byte("secret-fixture-42"), 0o644)

	calls := 0
	mockAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/agent/device/code":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code": "dev_123", "user_code": "ABCD-EFGH", "expires_in": 300, "interval": 1,
			})
		case "/api/v1/agent/device/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "lxa-test-token", "refresh_token": "lxr-test-ref", "expires_in": 3600,
			})
		case "/v1/account":
			if r.Header.Get("Authorization") != "Bearer lxa-test-token" {
				w.WriteHeader(401)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"brand": "Lunaris", "email": "dev@lunariscloud.com", "plan": "Pro",
				"quota": map[string]any{
					"limited": true,
					"w5":      map[string]any{"window": "5h", "remainingPct": 84.0, "boostPercent": 100},
					"w7":      map[string]any{"window": "7d", "remainingPct": 92.0},
				},
			})
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": "list",
				"data":   []map[string]any{{"id": "claude-sonnet", "name": "Claude Sonnet"}},
			})
		case "/v1/chat/completions":
			calls++
			w.Header().Set("Content-Type", "text/event-stream")
			if calls == 1 {
				// First round: emit reasoning + tool call to read note.txt
				chunk1 := `{"choices":[{"delta":{"reasoning_content":"先读取 note.txt 确认内容"}}]}`
				chunk2 := `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"note.txt\"}"}}]},"finish_reason":"tool_calls"}]}`
				_, _ = w.Write([]byte("data: " + chunk1 + "\n\ndata: " + chunk2 + "\n\ndata: [DONE]\n\n"))
			} else {
				chunk := `{"choices":[{"delta":{"content":"已读取 note.txt，内容为 secret-fixture-42。"},"finish_reason":"stop"}]}`
				_, _ = w.Write([]byte("data: " + chunk + "\n\ndata: [DONE]\n\n"))
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer mockAPI.Close()

	cfg := config.AuthConfig{Host: mockAPI.URL, Permission: "ask", Brand: "Lunaris"}
	cli := client.New(cfg)

	dc, err := cli.StartDeviceAuth(context.Background())
	if err != nil || dc.UserCode != "ABCD-EFGH" || !strings.Contains(dc.VerificationURIComplete, "/app/device?user_code=ABCD-EFGH") {
		t.Fatalf("StartDeviceAuth: %v %+v", err, dc)
	}
	done, _, err := cli.PollDeviceToken(context.Background(), dc.DeviceCode)
	if err != nil || !done {
		t.Fatalf("PollDeviceToken: done=%v err=%v", done, err)
	}
	acct, err := cli.Account(context.Background())
	if err != nil || acct.Email != "dev@lunariscloud.com" || acct.Quota.W5.BoostPercent != 100 {
		t.Fatalf("Account: %v %+v", err, acct)
	}

	// Test Agent loop directly
	sess := config.NewSession(workDir, "claude-sonnet", "ask", "medium")
	eng := agent.New(cli, mcp.NewManager())
	var gotText strings.Builder
	var sawTool bool
	err = eng.RunTurn(context.Background(), sess, "读一下 note.txt", "Lunaris", nil, func(ev agent.Event) {
		if ev.Type == agent.EvText {
			gotText.WriteString(ev.Delta)
		}
		if ev.Type == agent.EvToolDone && ev.Name == "read_file" {
			sawTool = true
		}
	}, nil)
	if err != nil || !sawTool || !strings.Contains(gotText.String(), "secret-fixture-42") {
		t.Fatalf("RunTurn failed: err=%v sawTool=%v text=%q", err, sawTool, gotText.String())
	}

	// Test Serve HTTP+SSE bridge
	calls = 1 // return final text on next call

	// Render TUI Login & Workspace views and assert key UI sections appear
	loginModel := tui.NewModel(cli, mcp.NewManager(), workDir, true)
	m1, _ := loginModel.Update(tea.WindowSizeMsg{Width: 132, Height: 38})
	loginView := m1.View()
	if !strings.Contains(loginView, "Lunaris Code CLI") || !strings.Contains(loginView, "██╗") {
		t.Fatalf("expected LUNARIS brand header in login view:\n%s", loginView)
	}

	wsModel := tui.NewModel(cli, mcp.NewManager(), workDir, false)
	m2, _ := wsModel.Update(tea.WindowSizeMsg{Width: 132, Height: 38})
	wsView := m2.View()
	for _, want := range []string{"LUNARIS", "账号与配额", "会话", "变更文件", "扩展与技能", "快捷命令"} {
		if !strings.Contains(wsView, want) {
			t.Fatalf("workspace TUI missing section %q:\n%s", want, wsView)
		}
	}

	// Verify serve SSE end-to-end on ephemeral loopback port
	serveCtx, serveCancel := context.WithCancel(context.Background())
	defer serveCancel()
	sInst := serve.New(cli, mcp.NewManager(), "tok-xyz")
	ready := make(chan string, 1)
	origStdout := os.Stdout
	pr, pw, _ := os.Pipe()
	os.Stdout = pw
	go func() {
		_, _ = sInst.ListenAndServe(serveCtx, "127.0.0.1:0")
	}()
	go func() {
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "LUNARIS_SERVE_READY ") {
				ready <- strings.TrimPrefix(line, "LUNARIS_SERVE_READY ")
				break
			}
		}
	}()
	baseURL := <-ready
	os.Stdout = origStdout
	_ = pw.Close()
	_ = pr.Close()

	reqBody := bytes.NewBufferString(`{"text":"hello","cwd":"` + filepath.ToSlash(workDir) + `","model":"claude-sonnet"}`)
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/sessions/s_test/messages", reqBody)
	req.Header.Set("Authorization", "Bearer tok-xyz")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("serve POST /messages: %v %v", err, resp)
	}
	defer resp.Body.Close()
	var sseBuf bytes.Buffer
	_, _ = sseBuf.ReadFrom(resp.Body)
	sseStr := sseBuf.String()
	if !strings.Contains(sseStr, "event: message.start") || !strings.Contains(sseStr, "event: message.end") {
		t.Fatalf("expected SSE events from serve, got:\n%s", sseStr)
	}
}
