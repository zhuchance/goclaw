package agent

import (
	"context"
	"fmt"
	"log/slog"

	"cyclaw/internal/llm"
)

// estimateTextTokens estimates token count for text. ASCII characters use
// ~4 chars/token, while non-ASCII (e.g. CJK) runes typically map to ~1-2 tokens each.
func estimateTextTokens(s string) int {
	ascii := 0
	nonASCII := 0
	for _, r := range s {
		if r < 128 {
			ascii++
		} else {
			nonASCII++
		}
	}
	return ascii/4 + (nonASCII*3+1)/2
}

// estimateTokens provides a rough token count for a list of items.
// Each item also adds a small overhead for role/formatting (~4 tokens).
func estimateTokens(items []llm.Item) int {
	total := 0

	for _, it := range items {
		// Item overhead (role, formatting)
		total += 4

		switch it.Type {
		case llm.ItemTypeMessage:
			if it.Message != nil {
				total += estimateTextTokens(it.Message.Content)
			}
		case llm.ItemTypeFunctionCall:
			if it.FunctionCall != nil {
				total += estimateTextTokens(it.FunctionCall.Name) + estimateTextTokens(it.FunctionCall.Arguments) + 16
			}
		case llm.ItemTypeFunctionCallOutput:
			if it.FunctionCallOutput != nil {
				total += estimateTextTokens(it.FunctionCallOutput.Output)
			}
		case llm.ItemTypeOther:
			// Opaque items (e.g. reasoning) — rough estimate based on type.
			// Encrypted content is variable-length but we have no text to measure.
			total += 100
		}
	}
	return total
}

// compressionThreshold returns the token count at which compression should
// be triggered. The ratio (e.g. 0.8) determines what fraction of maxTokens
// triggers compression, leaving room for the response.
func compressionThreshold(maxTokens int, ratio float64) int {
	return int(float64(maxTokens) * ratio)
}

// summaryPrompt is used to instruct the LLM to summarize conversation history.
const summaryPrompt = `You are a conversation summarizer. Your job is to create a concise but comprehensive summary of the conversation history provided below.

Requirements:
- Preserve all important facts, decisions, user preferences, and action items
- Maintain the chronological flow of key events
- Include any tool calls and their results that are relevant to ongoing context
- Keep the summary concise but do not lose critical information
- Write in third person (e.g., "The user asked...", "The assistant responded...")
- Output ONLY the summary, nothing else

Summarize the following conversation:`

// compressHistory calls the LLM to summarize older items when the context
// is too large. It preserves recent items and replaces older ones with a
// summary. Returns the compressed history.
func compressHistory(ctx context.Context, provider llm.Provider, model string, history []llm.Item, maxTokens int, compressionRatio float64) ([]llm.Item, error) {
	threshold := compressionThreshold(maxTokens, compressionRatio)
	estimated := estimateTokens(history)

	if estimated <= threshold {
		return history, nil
	}

	slog.Info("context compression triggered",
		"estimated_tokens", estimated,
		"threshold", threshold,
		"history_len", len(history),
	)

	// Find a split point: keep the most recent ~30% of items, summarize the rest.
	// We need to keep enough recent context for the conversation to make sense,
	// but compress enough to get below the threshold.
	keepCount := min(max(len(history)/3, 4), len(history))

	// Ensure we don't split in the middle of a tool call sequence.
	// Tool results must stay with their corresponding assistant tool-call item.
	splitIdx := len(history) - keepCount
	splitIdx = adjustSplitPoint(history, splitIdx)

	if splitIdx <= 0 {
		// Nothing to compress
		return history, nil
	}

	toCompress := history[:splitIdx]
	toKeep := history[splitIdx:]

	conversationText := messagesToText(toCompress)

	summaryReq := &llm.ChatRequest{
		Model:        model,
		Instructions: summaryPrompt,
		Items: []llm.Item{
			llm.NewMessage(llm.RoleUser, conversationText),
		},
	}

	resp, err := provider.Chat(ctx, summaryReq)
	if err != nil {
		slog.Error("context compression failed, falling back to truncation",
			"error", err,
		)
		// Fallback: just keep the recent items without summary
		return toKeep, nil
	}

	slog.Info("context compressed",
		"original_items", len(toCompress),
		"summary_tokens", resp.Usage.CompletionTokens,
		"kept_items", len(toKeep),
	)

	// Build new history: summary as a system-like user message + kept items
	compressed := make([]llm.Item, 0, len(toKeep)+1)
	compressed = append(compressed, llm.NewMessage(llm.RoleUser, fmt.Sprintf("[Previous conversation summary]\n%s", resp.Content)))
	compressed = append(compressed, toKeep...)

	return compressed, nil
}

// adjustSplitPoint ensures we don't split in the middle of a tool call sequence.
// It moves the split point forward (compressing more items) so an assistant
// tool-call item and its corresponding tool result items stay together in the
// compressed prefix instead of leaving orphaned tool results in the kept suffix.
func adjustSplitPoint(history []llm.Item, splitIdx int) int {
	if splitIdx >= len(history) {
		return splitIdx
	}

	// Move forward past any tool call or result items at the split point.
	for splitIdx < len(history) && (history[splitIdx].Type == llm.ItemTypeFunctionCallOutput || history[splitIdx].Type == llm.ItemTypeFunctionCall) {
		splitIdx++
	}

	return splitIdx
}
