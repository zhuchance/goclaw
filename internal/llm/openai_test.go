package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cyclaw/internal/config"
)

func TestOutputItemsToItems_MalformedNoPanic(t *testing.T) {
	output := []outputItem{
		nil,
		{"type": "message", "role": 123, "content": "not-a-slice"},
		{"type": "message", "role": "assistant", "content": []any{"bad-item", map[string]any{"type": "output_text", "text": 42}}},
		{"type": "function_call", "call_id": 1, "name": nil, "arguments": true},
		{"type": "reasoning", "encrypted_content": "opaque"},
		{"type": "unknown", "id": "drop-me", "value": "keep"},
	}

	items := outputItemsToItems(output)
	if len(items) != 4 {
		t.Fatalf("got %d items, want 4", len(items))
	}
	if items[3].Type != ItemTypeOther {
		t.Fatalf("expected ItemTypeOther, got %s", items[3].Type)
	}
	if _, hasID := items[3].Other["id"]; hasID {
		t.Fatal("expected id to be stripped from ItemTypeOther")
	}
}

func TestParseResponseOutput_FunctionCallAfterMessage(t *testing.T) {
	output := []outputItem{
		{
			"type": "message",
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "output_text", "text": "Checking files..."},
			},
		},
		{
			"type":      "function_call",
			"call_id":   "call_1",
			"name":      "read_file",
			"arguments": `{"path":"@memory/MEMORY.md"}`,
		},
	}

	items, content, calls := parseResponseOutput(output)
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want 2", len(items))
	}
	if content != "Checking files..." {
		t.Errorf("content = %q, want %q", content, "Checking files...")
	}
	if len(calls) != 1 || calls[0].CallID != "call_1" || calls[0].Name != "read_file" {
		t.Fatalf("unexpected function calls: %+v", calls)
	}
}

func TestOpenAI_Chat_TrailingSlashAndNoInclude(t *testing.T) {
	var gotPath string
	var gotInclude []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		var body responsesRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotInclude = body.Include
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "resp_1",
			"output": [
				{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "hello"}]}
			],
			"usage": {"input_tokens": 10, "output_tokens": 5, "total_tokens": 15}
		}`))
	}))
	defer srv.Close()

	provider := NewOpenAI(&config.LLMConfig{
		BaseURL: srv.URL + "/",
		APIKey:  "sk-test",
		Model:   "gpt-test",
	})

	resp, err := provider.Chat(context.Background(), &ChatRequest{
		Items: []Item{NewMessage(RoleUser, "hi")},
	})
	if err != nil {
		t.Fatalf("Chat() error: %v", err)
	}
	if gotPath != "/responses" {
		t.Errorf("path = %q, want /responses", gotPath)
	}
	if len(gotInclude) != 0 {
		t.Errorf("include = %v, want empty", gotInclude)
	}
	if resp.Content != "hello" {
		t.Errorf("content = %q, want hello", resp.Content)
	}
	if resp.Usage.TotalTokens != 15 {
		t.Errorf("total tokens = %d, want 15", resp.Usage.TotalTokens)
	}
}

func TestOpenAI_StreamChat_CompletedAndFailed(t *testing.T) {
	t.Run("completed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(strings.Join([]string{
				`data: {"type":"response.output_text.delta","delta":"hi "}`,
				`data: {"type":"response.output_text.delta","delta":"there"}`,
				`data: {"type":"response.completed","response":{"id":"r1","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi there"}]}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`,
				"",
			}, "\n\n")))
		}))
		defer srv.Close()

		provider := NewOpenAI(&config.LLMConfig{BaseURL: srv.URL, APIKey: "sk", Model: "m"})
		var gotText strings.Builder
		var gotDone bool

		resp, err := provider.StreamChat(context.Background(), &ChatRequest{}, func(delta StreamDelta) error {
			gotText.WriteString(delta.Content)
			if delta.Done {
				gotDone = true
			}
			return nil
		})
		if err != nil {
			t.Fatalf("StreamChat error: %v", err)
		}
		if gotText.String() != "hi there" || !gotDone || resp.Content != "hi there" {
			t.Fatalf("unexpected stream result: text=%q done=%v resp=%+v", gotText.String(), gotDone, resp)
		}
	})

	t.Run("failed_does_not_emit_done", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(strings.Join([]string{
				`data: {"type":"response.output_text.delta","delta":"partial"}`,
				`data: {"type":"response.failed","response":{"id":"r2","error":{"code":"server_error","message":"boom"}}}`,
				"",
			}, "\n\n")))
		}))
		defer srv.Close()

		provider := NewOpenAI(&config.LLMConfig{BaseURL: srv.URL, APIKey: "sk", Model: "m"})
		var gotDone bool

		_, err := provider.StreamChat(context.Background(), &ChatRequest{}, func(delta StreamDelta) error {
			if delta.Done {
				gotDone = true
			}
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "server_error") {
			t.Fatalf("expected server_error, got %v", err)
		}
		if gotDone {
			t.Fatal("expected Done callback not to fire on response.failed")
		}
	})
}
