package coach

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/pcmerc/extractor-tractor/internal/httpx"
)

// openAI speaks the chat completions protocol that Ollama, LM Studio, vLLM,
// llama.cpp and most hosted services offer.
type openAI struct {
	url, model, key string
	client          *http.Client
}

func newOpenAI(config Config) (*Coach, error) {
	base, err := httpx.CheckURL(config.URL, config.Insecure)
	if err != nil {
		return nil, fmt.Errorf("coach address: %w", err)
	}
	if config.Model == "" {
		return nil, errors.New("the coach needs a model name")
	}
	endpoint := base.String() + "/chat/completions"
	return &Coach{Where: base.Hostname(), provider: &openAI{endpoint, config.Model, config.Key, httpClient()}}, nil
}

func (o *openAI) stream(ctx context.Context, system string, messages []Message, emit func(string) error) error {
	all := append([]Message{{Role: "system", Content: system}}, messages...)
	// The length limit has two names. Local servers know the older one, and
	// newer hosted models accept only the other.
	response, err := o.post(ctx, all, "max_tokens")
	if err == nil && response.StatusCode == http.StatusBadRequest {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 4<<10))
		response.Body.Close()
		if !bytes.Contains(detail, []byte("max_completion_tokens")) {
			return fmt.Errorf("%w: %s: %s", ErrUnavailable, response.Status, detail)
		}
		response, err = o.post(ctx, all, "max_completion_tokens")
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 1<<10))
		return fmt.Errorf("%w: %s: %s", ErrUnavailable, response.Status, detail)
	}

	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		data, ok := bytes.CutPrefix(scanner.Bytes(), []byte("data:"))
		if !ok {
			continue
		}
		if data = bytes.TrimSpace(data); string(data) == "[DONE]" {
			return nil
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Error json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(data, &chunk); err != nil {
			return fmt.Errorf("%w: unexpected reply: %w", ErrUnavailable, err)
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return fmt.Errorf("%w: %s", ErrUnavailable, chunk.Error)
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != "" {
				if err := emit(choice.Delta.Content); err != nil {
					return err
				}
			}
			if choice.FinishReason == "content_filter" {
				return ErrDeclined
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func (o *openAI) post(ctx context.Context, messages []Message, limit string) (*http.Response, error) {
	body, err := json.Marshal(map[string]any{"model": o.model, "messages": messages, "stream": true, limit: maxReplyTokens})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, "POST", o.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	if o.key != "" {
		request.Header.Set("Authorization", "Bearer "+o.key)
	}
	return o.client.Do(request)
}
