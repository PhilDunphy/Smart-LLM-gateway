// Package provider talks to model backends. Every backend speaks the
// OpenAI chat-completions API (Ollama, vLLM, OpenAI, Groq, our mock), so a
// single client covers all of them.
package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/api"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/config"
)

type Client struct {
	Cfg     config.Provider
	Breaker *Breaker
	http    *http.Client
	apiKey  string
}

// Error tells the caller whether trying again (here or elsewhere) can help.
type Error struct {
	Status    int
	Retryable bool
	Msg       string
}

func (e *Error) Error() string { return fmt.Sprintf("provider status %d: %s", e.Status, e.Msg) }

func IsRetryable(err error) bool {
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Retryable
	}
	return true // network errors, timeouts
}

func NewClient(cfg config.Provider, b *Breaker) *Client {
	c := &Client{Cfg: cfg, Breaker: b, http: &http.Client{Timeout: time.Duration(cfg.TimeoutMS) * time.Millisecond}}
	if cfg.APIKeyEnv != "" {
		c.apiKey = os.Getenv(cfg.APIKeyEnv)
	}
	return c
}

// Chat sends the request. userKey, when non-empty, is the caller's own
// provider key and is used instead of the server's; it is never stored.
func (c *Client) Chat(ctx context.Context, req api.ChatRequest, userKey string) (*api.ChatResponse, error) {
	req.Model = c.Cfg.Model
	req.Stream = false
	body, _ := json.Marshal(req)
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(c.Cfg.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	if key := firstNonEmpty(userKey, c.apiKey); key != "" {
		hreq.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.http.Do(hreq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, &Error{
			Status:    resp.StatusCode,
			Retryable: resp.StatusCode == 429 || resp.StatusCode >= 500,
			Msg:       strings.TrimSpace(string(b)),
		}
	}
	var out api.ChatResponse
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, &Error{Status: 502, Retryable: true, Msg: "bad JSON from provider"}
	}
	return &out, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
