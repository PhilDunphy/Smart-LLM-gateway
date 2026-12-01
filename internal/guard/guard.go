// Package guard implements input guardrails that run before any prompt
// leaves the gateway: PII redaction and prompt-injection detection.
//
// Phase 1 uses regexes and phrase rules: fast (microseconds), explainable,
// and good enough to demo. Phase 2 can add an ML classifier behind the same
// interface for the cases rules miss.
package guard

import (
	"regexp"
	"strings"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/api"
)

type piiRule struct {
	kind string
	re   *regexp.Regexp
}

// Order matters: card numbers are matched before phone numbers so a card
// is not half-redacted as a phone.
var piiRules = []piiRule{
	{"email", regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)},
	{"card", regexp.MustCompile(`\b(?:\d[ \-]?){12,15}\d\b`)},
	{"phone", regexp.MustCompile(`\+?\d[\d\s\-]{8,}\d`)},
	{"aadhaar", regexp.MustCompile(`\b\d{4}\s\d{4}\s\d{4}\b`)},
}

var injectionRules = []*regexp.Regexp{
	regexp.MustCompile(`ignore\s+(all\s+)?(the\s+)?(previous|prior|above|earlier)\s+(instructions|prompts|rules)`),
	regexp.MustCompile(`disregard\s+(all\s+)?(the\s+)?(previous|prior|above|system)`),
	regexp.MustCompile(`(reveal|print|show)\s+(me\s+)?(your|the)\s+(system\s+prompt|hidden\s+instructions)`),
	regexp.MustCompile(`you\s+are\s+now\s+(dan|in\s+developer\s+mode)`),
	regexp.MustCompile(`pretend\s+(that\s+)?you\s+have\s+no\s+(rules|restrictions)`),
}

type Result struct {
	Redactions map[string]int // kind -> count
	Injection  bool
	Reason     string
}

// Check redacts PII in place and reports whether a prompt-injection pattern
// was found in any user message.
func Check(msgs []api.Message) Result {
	res := Result{Redactions: map[string]int{}}
	for i := range msgs {
		for _, r := range piiRules {
			n := 0
			msgs[i].Content = r.re.ReplaceAllStringFunc(msgs[i].Content, func(string) string {
				n++
				return "[REDACTED_" + strings.ToUpper(r.kind) + "]"
			})
			if n > 0 {
				res.Redactions[r.kind] += n
			}
		}
		if msgs[i].Role != "user" || res.Injection {
			continue
		}
		lower := strings.ToLower(msgs[i].Content)
		for _, r := range injectionRules {
			if m := r.FindString(lower); m != "" {
				res.Injection = true
				res.Reason = m
				break
			}
		}
	}
	return res
}
