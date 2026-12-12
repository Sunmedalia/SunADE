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

func TestDeepSeekThinkingModeIncludesHistoricalReasoningContentAcrossTurns(t *testing.T) {
	var seenBody map[string]any
	prov, err := NewOpenAIChatProvider("deepseek", config.LLMProviderConfig{
		Kind:    "openai-chat",
		BaseURL: "https://api.deepseek.com/v1",
	}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	prov.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		_ = json.NewDecoder(r.Body).Decode(&seenBody)
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})

	msgs := []Message{
		{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "first question"}}},
		{Role: RoleAssistant, Parts: []ContentPart{
			{Type: "thinking", Text: "reason before tool"},
			{Type: "tool_use", ToolCallID: "call_1", ToolName: "Read", Input: json.RawMessage(`{"file_path":"a.go"}`)},
		}},
		{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "call_1", Text: "package a"}}},
		{Role: RoleAssistant, Parts: []ContentPart{
			{Type: "thinking", Text: "reason before final text"},
			{Type: "text", Text: "Here is the answer."},
		}},
		{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "second follow-up question"}}},
	}
	_, _, err = prov.Stream(context.Background(), StreamRequest{
		Model:           "deepseek-reasoner",
		ReasoningEffort: "high",
		Messages:        msgs,
		Tools:           []ToolSpec{{Name: "Read", Description: "read file", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}, nil)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	rawMsgs, _ := seenBody["messages"].([]any)
	if len(rawMsgs) != 5 {
		t.Fatalf("expected 5 encoded messages, got %d: %+v", len(rawMsgs), rawMsgs)
	}
	asst1, _ := rawMsgs[1].(map[string]any)
	asst2, _ := rawMsgs[3].(map[string]any)
	if asst1["reasoning_content"] != "reason before tool" {
		t.Fatalf("expected historical tool_calls assistant to retain reasoning_content, got %+v", asst1)
	}
	if asst2["reasoning_content"] != "reason before final text" {
		t.Fatalf("expected historical text-only assistant before second user turn to retain reasoning_content, got %+v", asst2)
	}
}

func TestGeminiOffEffortSendsDisabledOrMinimalThinkingConfig(t *testing.T) {
	norm, ok := config.NormalizeReasoningEffort("off")
	if !ok || norm != "off" {
		t.Fatalf("expected NormalizeReasoningEffort(off) = (off, true), got (%q, %v)", norm, ok)
	}

	cases := []struct {
		model               string
		effort              string
		wantIncludeThoughts bool
		wantKey             string
		wantValue           any
	}{
		{"gemini-2.5-flash", norm, false, "thinkingBudget", float64(0)},
		{"gemini-2.5-pro", norm, false, "thinkingBudget", float64(128)},
		{"gemini-3-flash-preview", norm, false, "thinkingLevel", "minimal"},
		{"gemini-3-pro-preview", norm, false, "thinkingLevel", "low"},
		{"gemini-3.1-pro-preview", norm, false, "thinkingLevel", "low"},
		{"gemini-3-pro-preview", "medium", true, "thinkingLevel", "high"},
		{"gemini-3.1-pro-preview", "medium", true, "thinkingLevel", "medium"},
		{"gemini-3-flash-preview", "medium", true, "thinkingLevel", "medium"},
	}
	for _, tc := range cases {
		var seenBody map[string]any
		prov, err := NewGeminiProvider("gemini", config.LLMProviderConfig{
			Kind:    "gemini",
			BaseURL: "https://generativelanguage.googleapis.com/v1beta",
		}, "sk-test", "")
		if err != nil {
			t.Fatal(err)
		}
		sse := "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]},\"finishReason\":\"STOP\"}]}\n\n"
		prov.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			_ = json.NewDecoder(r.Body).Decode(&seenBody)
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}, nil
		})
		_, _, err = prov.Stream(context.Background(), StreamRequest{
			Model:           tc.model,
			ReasoningEffort: tc.effort,
			Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
		}, nil)
		if err != nil {
			t.Fatalf("%s (%s) Stream: %v", tc.model, tc.effort, err)
		}
		genCfg, _ := seenBody["generationConfig"].(map[string]any)
		thinkingCfg, _ := genCfg["thinkingConfig"].(map[string]any)
		if thinkingCfg == nil {
			t.Fatalf("%s (%s): expected explicit thinkingConfig, got %+v", tc.model, tc.effort, genCfg)
		}
		if thinkingCfg["includeThoughts"] != tc.wantIncludeThoughts {
			t.Fatalf("%s (%s): expected includeThoughts=%v, got %+v", tc.model, tc.effort, tc.wantIncludeThoughts, thinkingCfg)
		}
		if thinkingCfg[tc.wantKey] != tc.wantValue {
			t.Fatalf("%s (%s): expected %s=%v, got %+v", tc.model, tc.effort, tc.wantKey, tc.wantValue, thinkingCfg)
		}
	}
}
