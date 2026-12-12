package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"dodo/internal/config"
)

func TestOpenAIChatMultiTurnReasoningContentRoundTrip(t *testing.T) {
	msgs := []Message{
		{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "first turn"}}},
		{Role: RoleAssistant, Parts: []ContentPart{
			{Type: "thinking", Text: "old turn thinking"},
			{Type: "tool_use", ToolCallID: "c0", ToolName: "Read", Input: json.RawMessage(`{"file_path":"a.go"}`)},
		}},
		{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c0", Text: "ok"}}},
		{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "current turn"}}},
		{Role: RoleAssistant, Parts: []ContentPart{
			{Type: "thinking", Text: "step 1 reasoning"},
			{Type: "tool_use", ToolCallID: "c1", ToolName: "Read", Input: json.RawMessage(`{"file_path":"b.go"}`)},
		}},
		{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "contents"}}},
	}
	encoded := encodeOpenAIChatMessages(nil, msgs)
	// First turn assistant (index 1) should not replay old reasoning_content;
	// current turn assistant (index 4) must include reasoning_content for DeepSeek/Kimi/GLM.
	if _, hasOld := encoded[1]["reasoning_content"]; hasOld {
		t.Fatalf("did not expect reasoning_content on prior turn assistant: %+v", encoded[1])
	}
	if got, _ := encoded[4]["reasoning_content"].(string); got != "step 1 reasoning" {
		t.Fatalf("expected reasoning_content on active turn tool_calls message, got %+v", encoded[4])
	}

	// Code fence must shield literal <think> tags from splitting into thinking.
	var sp thinkTagSplitter
	think, text, _ := sp.PushWithClose("```md\n<think>literal</think>\n```\n<think>real</think>answer")
	if think != "real" || !strings.Contains(text, "<think>literal</think>") || !strings.Contains(text, "answer") {
		t.Fatalf("unexpected fence split: think=%q text=%q", think, text)
	}
}

func TestOpenAIResponsesEncryptedReasoningRoundTrip(t *testing.T) {
	var seenBody map[string]any
	prov, err := NewOpenAIResponsesProvider("openai", config.LLMProviderConfig{
		Kind:    "openai-responses",
		BaseURL: "https://api.openai.com/v1",
	}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	sse := "" +
		"data: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"plan it\"}\n\n" +
		"data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"rs_123\",\"type\":\"reasoning\",\"encrypted_content\":\"enc_abc\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"plan it\"}]}}\n\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"done\"}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
	prov.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		_ = json.NewDecoder(r.Body).Decode(&seenBody)
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})
	var gotBlock *ContentPart
	_, _, err = prov.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5",
		ReasoningEffort: "high",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, func(ev StreamEvent) {
		if ev.Kind == EventThinkingBlockDone && ev.Block != nil {
			b := *ev.Block
			gotBlock = &b
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	inc, _ := seenBody["include"].([]any)
	if len(inc) == 0 || inc[0] != "reasoning.encrypted_content" {
		t.Fatalf("expected include reasoning.encrypted_content, got %+v", seenBody["include"])
	}
	if gotBlock == nil || gotBlock.ItemID != "rs_123" || gotBlock.EncryptedContent != "enc_abc" || gotBlock.Text != "plan it" {
		t.Fatalf("unexpected reasoning block: %+v", gotBlock)
	}

	items := encodeOpenAIResponsesInput([]Message{{Role: RoleAssistant, Parts: []ContentPart{*gotBlock}}})
	if len(items) != 1 || items[0]["type"] != "reasoning" || items[0]["encrypted_content"] != "enc_abc" {
		t.Fatalf("expected reasoning item replayed in input, got %+v", items)
	}
}

func TestGeminiThinkingConfigAndQwenNonReasoningModel(t *testing.T) {
	if tc := geminiThinkingConfig("gemini-3-pro", "high", true); tc["thinkingLevel"] != "high" || tc["includeThoughts"] != true {
		t.Fatalf("unexpected gemini-3 thinkingConfig: %+v", tc)
	}
	if tc := geminiThinkingConfig("gemini-2.5-pro", "", true); tc["includeThoughts"] != true {
		t.Fatalf("expected gemini-2.5 default includeThoughts=true, got %+v", tc)
	}
	mi := ResolveModelInfo("qwen2.5-coder:14b", config.LLMProviderConfig{})
	if mi.SupportsThinking {
		t.Fatalf("expected qwen2.5-coder:14b not to be marked SupportsThinking: %+v", mi)
	}
	if !ResolveModelInfo("qwen3:32b", config.LLMProviderConfig{}).SupportsThinking {
		t.Fatal("expected qwen3:32b to be marked SupportsThinking")
	}
}
