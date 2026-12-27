//go:build e2e

package interop

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/kfet/acp-kit/client"
	"github.com/kfet/acp-kit/mcphost"
)

type nopSink struct{}

func (nopSink) OnUpdate(context.Context, acp.SessionNotification) error { return nil }

// TestE2EFirFiles drives a real fir binary ($FIR_BIN) whose config names no
// MCP server: the entry the Host makes for session/new must be enough for fir
// to read a local file and pass it to a tool.
// Run: FIR_BIN=$(which fir) go test -tags e2e -run E2EFirFiles ./interop/
func TestE2EFirFiles(t *testing.T) {
	bin := os.Getenv("FIR_BIN")
	if bin == "" {
		t.Skip("FIR_BIN not set")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "report.txt")
	if err := os.WriteFile(file, []byte("the bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	h, err := mcphost.New(hostConfig(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan mcphost.File, 1)
	h.Tool("take_file", "Takes a file.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"file": mcphost.FileSchema(mcphost.FileInputDescriptor{}, "The file.")},
		"required":   []string{"file"},
	}, func(_ string, args json.RawMessage) (string, error) {
		var a struct {
			File json.RawMessage `json:"file"`
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return "", err
		}
		f, err := mcphost.DecodeFile(a.File)
		if err != nil {
			return "", err
		}
		got <- f
		return "taken", nil
	})
	listen(t, h)

	// The mock model calls the tool once with a local path, then stops.
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		delta, finish := map[string]any{"role": "assistant", "content": "done"}, "stop"
		if strings.Contains(string(body), "send it") && !strings.Contains(string(body), "tool_call_id") {
			args, _ := json.Marshal(map[string]any{"file": map[string]any{"path": file}})
			delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
				"index": 0, "id": "call_1", "type": "function",
				"function": map[string]any{"name": "mcp__interop__take_file", "arguments": string(args)},
			}}}
			finish = "tool_calls"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		b, _ := json.Marshal(map[string]any{"id": "x", "object": "chat.completion.chunk", "model": "mock",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", b)
	}))
	defer llm.Close()

	agentDir := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	models := fmt.Sprintf(`{"providers":{"mock":{"baseUrl":"%s/v1","apiKey":"k","api":"openai-completions","models":[{"id":"mock-model","name":"M","contextWindow":128000,"maxTokens":4096}]}}}`, llm.URL)
	if err := os.WriteFile(filepath.Join(agentDir, "models.json"), []byte(models), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ap, err := client.Start(ctx, client.Config{
		Command: []string{bin, "--mode", "acp", "--provider", "mock", "--model", "mock-model"},
		Cwd:     dir,
		Env:     append(os.Environ(), "FIR_AGENT_DIR="+agentDir, redirEnv+"=1"),
		MCPServersForSession: func(string) []acp.McpServer {
			return h.ServerConfigForSession(convKey)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ap.Close()
	sid, err := ap.NewSession(ctx, dir, nopSink{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ap.Prompt(ctx, sid, []acp.ContentBlock{acp.TextBlock("send it")}); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-got:
		if f.Name != "report.txt" || string(f.Data) != "the bytes" {
			t.Fatalf("file = %+v", f)
		}
	default:
		t.Fatal("the tool never got the file")
	}
}
