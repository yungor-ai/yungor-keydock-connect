package connect

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	modelLimit           = 1 << 20
	modelMetadataTimeout = 1500 * time.Millisecond
	// Smoke checks use a small, bounded generation budget for each model.
	modelProbeOutputTokens = 64
	modelProbeTimeout      = 45 * time.Second
)

var ErrNoCompletion error = &diagnosticError{class: "model_no_completion", message: "模型服务未返回完整的文本回复"}

type TextCapability string

const (
	TextUnknown     TextCapability = ""
	TextSupported   TextCapability = "supported"
	TextUnsupported TextCapability = "unsupported"
)

type Model struct {
	ID          string
	Text        TextCapability
	CodexHidden bool
}

type listedModel struct {
	ID         string          `json:"id"`
	Endpoints  json.RawMessage `json:"supported_endpoints"`
	Input      json.RawMessage `json:"input_modalities"`
	Output     json.RawMessage `json:"output_modalities"`
	Modalities json.RawMessage `json:"modalities"`
}

// ListModels reads the gateway's advertised model IDs and any explicit capability
// metadata for the device key's profile. A plain OpenAI-style list has IDs only.
func (c Client) ListModels(ctx context.Context, p Profile) ([]Model, error) {
	u, err := endpoint(p.BaseURL, false)
	if err != nil {
		return nil, err
	}
	if !token(p.Key) {
		return nil, &diagnosticError{class: "invalid_model_profile", message: "模型 API 密钥格式无效"}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := c.request(ctx, http.MethodGet, u.JoinPath("models"), p.Key, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := readLimited(resp.Body, modelLimit)
	if err != nil {
		return nil, err
	}
	var list struct {
		Data []listedModel `json:"data"`
	}
	if json.Unmarshal(data, &list) != nil || list.Data == nil {
		return nil, &diagnosticError{class: "invalid_model_catalog", message: "模型网关返回的列表格式无效"}
	}
	byID := make(map[string]TextCapability, len(list.Data))
	for _, item := range list.Data {
		if !valid(item.ID, 200) || item.ID == p.Key {
			continue
		}
		capability := item.textCapability()
		if previous, exists := byID[item.ID]; exists && previous != capability {
			capability = TextUnknown
		}
		byID[item.ID] = capability
	}
	models := make([]Model, 0, len(byID))
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		models = append(models, Model{ID: id, Text: byID[id]})
	}
	if slices.ContainsFunc(models, func(model Model) bool { return model.Text == TextUnknown }) {
		hidden := c.codexHiddenModels(ctx, u.JoinPath("models"), p.Key)
		for i := range models {
			models[i].CodexHidden = hidden[models[i].ID]
		}
	}
	return models, nil
}

// CLIProxyAPI keeps the standard listing minimal and exposes Codex picker
// visibility through the same key-scoped endpoint with a client version.
// Only annotate exact IDs from the regular catalog; other gateways can ignore
// the query or lack the extension without changing the available choices.
func (c Client) codexHiddenModels(ctx context.Context, endpoint *url.URL, key string) map[string]bool {
	ctx, cancel := context.WithTimeout(ctx, modelMetadataTimeout)
	defer cancel()
	endpoint.RawQuery = url.Values{"client_version": {"cpa"}}.Encode()
	resp, err := c.request(ctx, http.MethodGet, endpoint, key, nil)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	data, err := readLimited(resp.Body, modelLimit)
	if err != nil {
		return nil
	}
	var catalog struct {
		Models []struct {
			ID         string `json:"slug"`
			Visibility string `json:"visibility"`
		} `json:"models"`
	}
	if json.Unmarshal(data, &catalog) != nil {
		return nil
	}
	hidden := make(map[string]bool, len(catalog.Models))
	for _, item := range catalog.Models {
		isHidden := item.Visibility == "hide"
		if prior, exists := hidden[item.ID]; exists && !prior {
			isHidden = false
		}
		hidden[item.ID] = isHidden
	}
	return hidden
}

func modelMetadataList(raw json.RawMessage) []string {
	var values []string
	if json.Unmarshal(raw, &values) != nil {
		return nil
	}
	for i, value := range values {
		values[i] = strings.ToLower(strings.TrimSpace(value))
		if values[i] == "" {
			return nil
		}
	}
	return values
}

func (m listedModel) textCapability() TextCapability {
	var modalities struct {
		Status string          `json:"status"`
		Input  json.RawMessage `json:"input"`
		Output json.RawMessage `json:"output"`
	}
	// Modality metadata can exclude text even when an endpoint is listed.
	// Supporting text alone does not guarantee the Responses protocol.
	if json.Unmarshal(m.Modalities, &modalities) == nil && modalities.Status == "known" {
		for _, raw := range []json.RawMessage{modalities.Input, modalities.Output} {
			if values := modelMetadataList(raw); len(values) > 0 && !slices.Contains(values, "text") {
				return TextUnsupported
			}
		}
	}
	for _, raw := range []json.RawMessage{m.Input, m.Output} {
		if values := modelMetadataList(raw); len(values) > 0 && !slices.Contains(values, "text") {
			return TextUnsupported
		}
	}
	endpoints := modelMetadataList(m.Endpoints)
	if len(endpoints) == 0 {
		return TextUnknown
	}
	for _, endpoint := range endpoints {
		if !strings.HasPrefix(endpoint, "/") {
			return TextUnknown
		}
	}
	if slices.Contains(endpoints, "/responses") || slices.Contains(endpoints, "/v1/responses") {
		return TextSupported
	}
	return TextUnsupported
}

type modelResponse struct {
	Status string          `json:"status"`
	Error  json.RawMessage `json:"error"`
	Output []struct {
		Type    string `json:"type"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
}

func (r modelResponse) completed() bool {
	return r.Status == "completed" && (len(r.Error) == 0 || bytes.Equal(r.Error, []byte("null")))
}
func (r modelResponse) hasText() bool {
	for _, item := range r.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "output_text" && strings.TrimSpace(part.Text) != "" {
				return true
			}
		}
	}
	return false
}
func (c Client) TestModel(ctx context.Context, p Profile) error {
	u, err := endpoint(p.BaseURL, false)
	if err != nil {
		return err
	}
	if !token(p.Key) || !valid(p.Model, 200) {
		return &diagnosticError{class: "invalid_model_profile", message: "设备模型或 API 密钥格式无效"}
	}
	payload, _ := json.Marshal(map[string]any{
		"model":        p.Model,
		"instructions": "Return only OK.",
		"input": []map[string]any{{
			"type":    "message",
			"role":    "user",
			"content": []map[string]string{{"type": "input_text", "text": "Reply OK."}},
		}},
		"max_output_tokens": modelProbeOutputTokens,
		"store":             false,
		"stream":            true,
	})
	ctx, cancel := context.WithTimeout(ctx, modelProbeTimeout)
	defer cancel()
	resp, err := c.post(ctx, u.JoinPath("responses"), p.Key, payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if media == "text/event-stream" {
		err = completedStream(resp.Body)
	} else {
		err = completedResponse(resp.Body)
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func completedResponse(body io.Reader) error {
	data, err := readLimited(body, modelLimit)
	if err != nil {
		return err
	}
	var r modelResponse
	if json.Unmarshal(data, &r) != nil || !r.completed() || !r.hasText() {
		return ErrNoCompletion
	}
	return nil
}

func incompleteStreamError(class string, cause error) error {
	return &diagnosticError{class: class, message: ErrNoCompletion.Error(), cause: errors.Join(ErrNoCompletion, cause)}
}

func completedStream(body io.Reader) error {
	limited := &io.LimitedReader{R: body, N: modelLimit + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), modelLimit)
	var data bytes.Buffer
	var hasText bool
	var completed bool
	dispatch := func() error {
		var event struct {
			Type     string        `json:"type"`
			Delta    string        `json:"delta"`
			Text     string        `json:"text"`
			Response modelResponse `json:"response"`
		}
		if json.Unmarshal(data.Bytes(), &event) != nil {
			return ErrNoCompletion
		}
		data.Reset()
		switch event.Type {
		case "response.output_text.delta":
			hasText = hasText || strings.TrimSpace(event.Delta) != ""
		case "response.output_text.done":
			hasText = hasText || strings.TrimSpace(event.Text) != ""
		case "response.failed", "response.incomplete", "error":
			return ErrNoCompletion
		case "response.completed":
			if limited.N == 0 {
				return incompleteStreamError("response_too_large", nil)
			}
			if !event.Response.completed() || (!event.Response.hasText() && !hasText) {
				return ErrNoCompletion
			}
			completed = true
		}
		return nil
	}
	for scanner.Scan() {
		line := scanner.Bytes()
		if bytes.HasPrefix(line, []byte("data:")) {
			fragment := bytes.TrimPrefix(line, []byte("data:"))
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.Write(bytes.TrimPrefix(fragment, []byte(" ")))
		}
		if len(line) != 0 || data.Len() == 0 {
			continue
		}
		if err := dispatch(); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return incompleteStreamError("response_too_large", err)
		}
		return incompleteStreamError("response_read_failed", err)
	}
	// A server may end the stream right after the completed event without its
	// trailing blank separator line; that buffered event still counts.
	if data.Len() > 0 {
		if err := dispatch(); err != nil {
			return err
		}
	}
	if completed {
		return nil
	}
	if limited.N == 0 {
		return incompleteStreamError("response_too_large", nil)
	}
	return ErrNoCompletion
}
