package controller

import (
	"errors"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/linemanager"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"local/newapi/healthkit"
)

type managedProbeResponseBody struct {
	io.ReadCloser
	body      []byte
	overflow  bool
	readBytes int
}

func (b *managedProbeResponseBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.readBytes+n > 1<<20 {
		n = max(0, (1<<20)-b.readBytes)
		b.overflow = true
		err = errors.New("managed probe response exceeds 1 MiB")
		_ = b.ReadCloser.Close()
	}
	b.readBytes += n
	if len(b.body)+n <= 64<<10 {
		b.body = append(b.body, p[:n]...)
	} else {
		b.overflow = true
	}
	return n, err
}
func (b *managedProbeResponseBody) evidence() healthkit.Evidence {
	if b.overflow {
		return healthkit.Evidence{UsageSource: "unknown", ObservationIncomplete: true}
	}
	// Output alone is sufficient for a recovery check. Probe accounting
	// independently requires both input and output before settling the reservation.
	return linemanager.EvidenceFromBody(b.body, nil)
}

// Managed recovery never inherits arbitrary prompts/tools/output counts from
// channel parameter overrides. Native administrator-triggered tests are intact.
func limitManagedProbeRequest(request dto.Request, limits linemanager.ProbeLimits) error {
	if limits.MaxOutputTokens < 1 || limits.MaxOutputTokens > 4096 || limits.InputTokenReserve < 1 {
		return errors.New("invalid managed probe limits")
	}
	output := uint(limits.MaxOutputTokens)
	off := false
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		r.Messages = []dto.Message{{Role: "user", Content: "hi"}}
		r.Stream = &off
		if dto.IsOpenAIReasoningOModel(r.Model) {
			r.MaxTokens = nil
			r.MaxCompletionTokens = &output
		} else {
			r.MaxTokens = &output
			r.MaxCompletionTokens = nil
		}
	case *dto.ClaudeRequest:
		r.Messages = []dto.ClaudeMessage{{Role: "user", Content: "hi"}}
		r.MaxTokens = &output
		r.Stream = &off
	case *dto.OpenAIResponsesRequest:
		r.Input = []byte(`[{"role":"user","content":"hi"}]`)
		r.MaxOutputTokens = &output
		r.Stream = &off
	case *dto.GeminiChatRequest:
		r.Contents = []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "hi"}}}}
		r.GenerationConfig.MaxOutputTokens = &output
	default:
		return errors.New("managed recovery supports bounded text protocols only")
	}
	return nil
}

// Recheck the adapter's final wire body. Unknown schemas are rejected, not sent
// with an assumed cap. Providers can still report usage above requested limits;
// reservation accounting records that discrepancy and is not a price guarantee.
func limitManagedProbeBody(body []byte, limits linemanager.ProbeLimits) ([]byte, error) {
	var data map[string]any
	if err := common.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	output := limits.MaxOutputTokens
	if _, ok := data["messages"]; ok {
		data["messages"] = []any{map[string]any{"role": "user", "content": "hi"}}
		name, _ := data["model"].(string)
		if _, ok := data["max_completion_tokens"]; ok || dto.IsOpenAIReasoningOModel(name) {
			data["max_completion_tokens"] = output
			delete(data, "max_tokens")
		} else {
			data["max_tokens"] = output
			delete(data, "max_completion_tokens")
		}
	} else if _, ok := data["contents"]; ok {
		data["contents"] = []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}}}
		data["generationConfig"] = map[string]any{"maxOutputTokens": output, "candidateCount": 1}
		delete(data, "generation_config")
	} else if _, ok := data["input"]; ok {
		data["input"] = []any{map[string]any{"role": "user", "content": "hi"}}
		data["max_output_tokens"] = output
	} else {
		return nil, errors.New("managed probe cannot prove a token cap for this adapter schema")
	}
	for _, key := range []string{"tools", "tool_choice", "system", "systemInstruction", "instructions", "thinking", "previous_response_id", "conversation", "background", "prompt", "stop", "stream_options"} {
		delete(data, key)
	}
	if _, ok := data["contents"]; !ok {
		data["stream"] = false
	}
	if _, ok := data["n"]; ok {
		data["n"] = 1
	}
	payload, err := common.Marshal(data)
	if err != nil {
		return nil, err
	}
	// Only a small fixed prompt is sent. The byte reserve is deliberately much
	// larger than its known content; hidden vendor/system tokens remain unknown.
	if int64(len(payload)) > limits.InputTokenReserve {
		return nil, errors.New("probe serialized request exceeds its input reservation")
	}
	if strings.Contains(string(payload), "\u0000") {
		return nil, errors.New("invalid probe wire body")
	}
	return payload, nil
}
