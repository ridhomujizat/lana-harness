package core

import (
	"encoding/json"
	"fmt"
)

// DeriveMessages builds the model history from the event chain.
//
// When the newest compaction/summary carries a RetainedFromSeq, the summary
// becomes one framed user message and every message-producing event with
// seq > UptoSeq follows it. A summary without RetainedFromSeq keeps the older
// behavior: everything up to the summary event is dropped (REQ-LTC-016).
func DeriveMessages(events []SessionEvent) ([]Message, error) {
	var summary CompactionSummary
	summarySeq := int64(0)
	found := false
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind != KindCompactionSummary {
			continue
		}
		if err := decodePayload(events[i].Payload, &summary); err != nil {
			return nil, err
		}
		summarySeq = events[i].Seq
		found = true
		break
	}

	pruned, err := pruneIndex(events)
	if err != nil {
		return nil, err
	}

	var messages []Message
	startSeq := int64(0)
	if found {
		if summary.RetainedFromSeq > 0 {
			startSeq = summary.UptoSeq
			messages = append(messages, Message{Role: RoleUser, Content: []ContentBlock{
				{Kind: BlockText, Text: checkpointMessage(summary.Summary)},
			}})
		} else {
			startSeq = summarySeq
			if summary.Summary != "" {
				messages = append(messages, Message{Role: RoleUser, Content: []ContentBlock{{Kind: BlockText, Text: summary.Summary}}})
			}
		}
	}
	for _, event := range events {
		if startSeq > 0 && event.Seq <= startSeq {
			continue
		}
		switch event.Kind {
		case KindCompactionSummary, KindToolResultPruned:
			continue
		case KindUserMessage:
			var payload UserMessage
			if err := decodePayload(event.Payload, &payload); err != nil {
				return nil, err
			}
			messages = append(messages, Message{Role: RoleUser, Content: append([]ContentBlock(nil), payload.Content...)})
		case KindAssistantMessage:
			var payload AssistantMessage
			if err := decodePayload(event.Payload, &payload); err != nil {
				return nil, err
			}
			// A message posted out-of-band by a lana automation is not part of
			// the model history unless the owner replied to it; the reply
			// carries the quote as a normal user-message block.
			if payload.Source != "" {
				continue
			}
			messages = append(messages, Message{Role: RoleAssistant, Content: append([]ContentBlock(nil), payload.Content...)})
		case KindToolResult:
			var payload ToolResultPayload
			if err := decodePayload(event.Payload, &payload); err != nil {
				return nil, err
			}
			output := payload.Output
			images := payload.Images
			// The pruned output already holds the image placeholder lines
			// compaction wrote, so it replaces the images too (REQ-ATT-007).
			if prunedOutput, ok := pruned[payload.CallID]; ok {
				output = prunedOutput
				images = nil
			}
			block := ContentBlock{
				Kind:    BlockToolResult,
				ID:      payload.CallID,
				Output:  output,
				IsError: payload.Status != ToolStatusSuccess,
				Images:  images,
			}
			if n := len(messages); n > 0 && messages[n-1].Role == RoleUser && allToolResults(messages[n-1].Content) {
				messages[n-1].Content = append(messages[n-1].Content, block)
			} else {
				messages = append(messages, Message{Role: RoleUser, Content: []ContentBlock{block}})
			}
		}
	}
	return repairOrphanToolResults(messages), nil
}

// interruptedToolResultOutput is the synthetic output of a tool_use that never
// got a tool/result, such as a call the owner cancelled.
const interruptedToolResultOutput = "The tool call was interrupted before it returned a result."

// repairOrphanToolResults makes the derived history valid: every tool_use block
// in an assistant message whose call has no matching tool_result later in the
// history gets a synthetic error result in the next user message, in call
// order. Real results always win; the stored events are not changed.
func repairOrphanToolResults(messages []Message) []Message {
	for i := 0; i < len(messages); i++ {
		if messages[i].Role != RoleAssistant {
			continue
		}
		var calls []string
		for _, block := range messages[i].Content {
			if block.Kind == BlockToolUse {
				calls = append(calls, block.ID)
			}
		}
		if len(calls) == 0 {
			continue
		}
		answered := map[string]bool{}
		for _, later := range messages[i+1:] {
			for _, block := range later.Content {
				if block.Kind == BlockToolResult {
					answered[block.ID] = true
				}
			}
		}
		missing := false
		for _, id := range calls {
			if !answered[id] {
				missing = true
				break
			}
		}
		if !missing {
			continue
		}
		if i+1 < len(messages) && messages[i+1].Role == RoleUser && allToolResults(messages[i+1].Content) {
			messages[i+1].Content = mergeToolResults(messages[i+1].Content, calls)
			continue
		}
		blocks := make([]ContentBlock, 0, len(calls))
		added := map[string]bool{}
		for _, id := range calls {
			if answered[id] || added[id] {
				continue
			}
			added[id] = true
			blocks = append(blocks, syntheticToolResult(id))
		}
		messages = append(messages, Message{})
		copy(messages[i+2:], messages[i+1:])
		messages[i+1] = Message{Role: RoleUser, Content: blocks}
	}
	return messages
}

// mergeToolResults answers the calls of an assistant message in its next user
// message: a real result already there is kept, and a synthetic one fills each
// missing call, in call order.
func mergeToolResults(existing []ContentBlock, calls []string) []ContentBlock {
	byID := make(map[string]ContentBlock, len(existing))
	for _, block := range existing {
		byID[block.ID] = block
	}
	merged := make([]ContentBlock, 0, len(calls)+len(existing))
	used := make(map[string]bool, len(calls)+len(existing))
	for _, id := range calls {
		if used[id] {
			continue
		}
		used[id] = true
		if block, ok := byID[id]; ok {
			merged = append(merged, block)
			continue
		}
		merged = append(merged, syntheticToolResult(id))
	}
	for _, block := range existing {
		if used[block.ID] {
			continue
		}
		used[block.ID] = true
		merged = append(merged, block)
	}
	return merged
}

func syntheticToolResult(callID string) ContentBlock {
	return ContentBlock{
		Kind:    BlockToolResult,
		ID:      callID,
		Output:  interruptedToolResultOutput,
		IsError: true,
	}
}

// checkpointMessage frames a summary for the model view.
func checkpointMessage(summary string) string {
	return CheckpointPreamble + "\n\n<compacted-summary>\n" + summary + "\n</compacted-summary>"
}

// pruneIndex maps a tool call id to the newest pruned output recorded for it.
func pruneIndex(events []SessionEvent) (map[string]string, error) {
	out := map[string]string{}
	for _, event := range events {
		if event.Kind != KindToolResultPruned {
			continue
		}
		var payload ToolResultPruned
		if err := decodePayload(event.Payload, &payload); err != nil {
			return nil, err
		}
		out[payload.CallID] = payload.Output
	}
	return out, nil
}

func allToolResults(blocks []ContentBlock) bool {
	if len(blocks) == 0 {
		return false
	}
	for _, block := range blocks {
		if block.Kind != BlockToolResult {
			return false
		}
	}
	return true
}

func decodePayload(raw json.RawMessage, into any) error {
	if err := json.Unmarshal(raw, into); err != nil {
		return err
	}
	var version struct {
		V int `json:"v"`
	}
	if err := json.Unmarshal(raw, &version); err != nil {
		return err
	}
	if version.V != 0 && version.V != PayloadVersion {
		return fmt.Errorf("%w: %d", ErrUnknownPayloadVersion, version.V)
	}
	return nil
}
