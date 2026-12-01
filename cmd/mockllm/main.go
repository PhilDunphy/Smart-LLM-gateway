// Command mockllm is a fake OpenAI-compatible model server. It lets the whole
// system run on a laptop with no GPU and no paid API keys, and it has a chaos
// switch so we can demo failover:
//
//	curl -XPOST localhost:9001/admin/chaos -d '{"fail_rate":1}'
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type chaos struct {
	mu             sync.RWMutex
	FailRate       float64 `json:"fail_rate"`
	ExtraLatencyMS int     `json:"extra_latency_ms"`
}

func main() {
	model := getenv("MODEL_NAME", "mock-model")
	latency, _ := strconv.Atoi(getenv("LATENCY_MS", "100"))
	verbosity, _ := strconv.Atoi(getenv("VERBOSITY", "1")) // bigger models write longer answers
	ch := &chaos{}
	ch.FailRate, _ = strconv.ParseFloat(getenv("FAIL_RATE", "0"), 64)

	http.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			http.Error(w, `{"error":{"message":"bad request"}}`, 400)
			return
		}
		ch.mu.RLock()
		fail, extra := ch.FailRate, ch.ExtraLatencyMS
		ch.mu.RUnlock()

		time.Sleep(time.Duration(latency+extra+rand.IntN(latency/2+1)) * time.Millisecond)
		if rand.Float64() < fail {
			http.Error(w, `{"error":{"message":"injected failure"}}`, 503)
			return
		}
		last := req.Messages[len(req.Messages)-1].Content
		prompt := 0
		for _, m := range req.Messages {
			prompt += len(strings.Fields(m.Content))
		}
		answer := fmt.Sprintf("[%s] Answer to %q.%s", model, truncate(last, 80),
			strings.Repeat(" More detail.", verbosity))
		completion := len(strings.Fields(answer))
		resp := map[string]any{
			"id": fmt.Sprintf("mock-%d", rand.Int64()), "object": "chat.completion",
			"created": time.Now().Unix(), "model": model,
			"choices": []map[string]any{{"index": 0, "finish_reason": "stop",
				"message": map[string]string{"role": "assistant", "content": answer}}},
			"usage": map[string]int{"prompt_tokens": prompt * 4 / 3, "completion_tokens": completion * 4 / 3,
				"total_tokens": (prompt + completion) * 4 / 3},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	http.HandleFunc("POST /admin/chaos", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			FailRate       float64 `json:"fail_rate"`
			ExtraLatencyMS int     `json:"extra_latency_ms"`
		}
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		ch.mu.Lock()
		ch.FailRate, ch.ExtraLatencyMS = c.FailRate, c.ExtraLatencyMS
		ch.mu.Unlock()
		log.Printf("chaos updated: fail_rate=%.2f extra_latency_ms=%d", c.FailRate, c.ExtraLatencyMS)
		fmt.Fprintf(w, "ok fail_rate=%.2f extra_latency_ms=%d\n", c.FailRate, c.ExtraLatencyMS)
	})
	http.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })

	addr := getenv("LISTEN_ADDR", ":9000")
	log.Printf("mock model %s listening on %s (latency %dms)", model, addr, latency)
	log.Fatal(http.ListenAndServe(addr, nil))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func getenv(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
