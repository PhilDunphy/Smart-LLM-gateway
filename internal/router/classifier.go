// Package router decides WHICH model serves a request.
//
// Step 1 (this file): a difficulty classifier picks a tier. Easy prompts go
// to the cheap "small" tier, hard ones to the "large" tier. This is where
// most of the cost saving comes from.
//
// Step 2 (bandit.go): inside a tier, a multi-armed bandit picks the provider
// that has been giving the best quality-per-cost, and keeps learning.
package router

import (
	"math"
	"regexp"
	"strings"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/api"
)

// Features are kept explainable on purpose: in an interview (or an incident)
// you can say exactly why a prompt was routed where it was.
type Features struct {
	Chars          int     `json:"chars"`
	HasCode        bool    `json:"has_code"`
	ReasoningWords int     `json:"reasoning_words"`
	Questions      int     `json:"questions"`
	Turns          int     `json:"turns"`
	Score          float64 `json:"score"`
}

var (
	codeRe      = regexp.MustCompile("```|\\bfunc\\b|\\bdef\\b|\\bclass\\b|\\bSELECT\\b|#include|=>|\\{\\s*$")
	reasoningKW = []string{
		"why", "explain", "prove", "step by step", "design", "architecture",
		"compare", "trade-off", "tradeoff", "analy", "optimi", "debug",
		"derive", "evaluate", "plan", "refactor", "complexity", "strategy",
	}
)

// Classify scores a conversation between 0 (trivial) and 1 (very hard).
// Weights were hand-tuned on a small labelled set; phase 2 replaces this with
// a logistic regression trained on logged prompts + feedback scores.
func Classify(msgs []api.Message) Features {
	var f Features
	var sb strings.Builder
	for _, m := range msgs {
		if m.Role == "user" {
			f.Turns++
			sb.WriteString(m.Content)
			sb.WriteByte('\n')
		}
	}
	text := sb.String()
	lower := strings.ToLower(text)
	f.Chars = len(text)
	f.HasCode = codeRe.MatchString(text)
	for _, kw := range reasoningKW {
		if strings.Contains(lower, kw) {
			f.ReasoningWords++
		}
	}
	f.Questions = strings.Count(text, "?")

	score := 0.0
	score += 0.35 * math.Min(float64(f.Chars)/1500.0, 1) // long prompts are usually harder
	if f.HasCode {
		score += 0.25
	}
	score += 0.15 * math.Min(float64(f.ReasoningWords), 3) // capped at 0.45
	score += 0.05 * math.Min(float64(f.Questions-1), 3)
	score += 0.05 * math.Min(float64(f.Turns-1), 3)
	f.Score = math.Max(0, math.Min(1, score))
	return f
}

// Tier maps a request to "small" or "large". Callers can force a tier by
// asking for model "small" / "large"; "auto" (or anything else) lets the
// classifier decide.
func Tier(model string, f Features, threshold float64) string {
	switch model {
	case "small", "large":
		return model
	}
	if f.Score >= threshold {
		return "large"
	}
	return "small"
}
