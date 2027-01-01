package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"lunaris-cli/internal/agent"
	"lunaris-cli/internal/client"
	"lunaris-cli/internal/config"
	"lunaris-cli/internal/mcp"
	"strings"
	"testing"
)

func TestLoginWorkspaceStreaming(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LUNARIS_HOME", home)
	t.Setenv("LUNARIS_AGENT_TOKEN", "")
	m := NewModel(client.New(config.AuthConfig{Host: config.DefaultHost, Brand: "Lunaris", Permission: "ask", Model: "mock"}), mcp.NewManager(), home, false)
	send := func(msg tea.Msg) { next, _ := m.Update(msg); m = next.(Model) }
	send(tea.WindowSizeMsg{Width: 128, Height: 43})
	if m.screen != screenLogin || !strings.Contains(m.View(), "Lunaris") {
		t.Fatal("missing login")
	}
	send(devicePollResMsg{done: true})
	if m.screen != screenWorkspace || !strings.Contains(m.View(), "账号与配额") {
		t.Fatalf("missing workspace: %s", m.View())
	}
	m.busy = true
	for _, delta := range []string{"hello", " world"} {
		send(agentEvMsg{ev: agent.Event{Type: agent.EvText, Delta: delta}})
	}
	if !strings.Contains(m.View(), "hello world") {
		t.Fatalf("stream not visible: %s", m.View())
	}
	send(tea.WindowSizeMsg{Width: 64, Height: 20})
	if m.View() == "" {
		t.Fatal("empty compact view")
	}
}
