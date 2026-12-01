package router

import (
	"strings"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/api"
)

// Task types. Each provider declares which tasks it is good at; the router
// tries specialists first. Phase 1's difficulty score still picks the tier,
// so "easy coding question" goes to a small coding model and "hard coding
// question" to a large one.
const (
	TaskGeneral  = "general"
	TaskCoding   = "coding"
	TaskResearch = "research"
	TaskTeaching = "teaching"
)

var Tasks = []string{TaskCoding, TaskResearch, TaskTeaching, TaskGeneral}

var taskKeywords = map[string][]string{
	TaskCoding: {
		"code", "function", "bug", "error", "exception", "stack trace", "compile",
		"python", "javascript", "typescript", "golang", " java", "c++", "rust", "sql",
		"regex", "api", "implement", "refactor", "debug", "algorithm", "leetcode",
		"script", "unit test", "docker", "kubernetes", "git ", "json", "class ",
	},
	TaskResearch: {
		"research", "sources", "cite", "citation", "paper", "study", "studies",
		"literature", "evidence", "latest", "recent", "statistics", "data on",
		"market", "survey", "history of", "report on", "pros and cons",
		"compare", "comparison", "analysis of", "state of the art", "findings",
	},
	TaskTeaching: {
		"explain", "teach", "how does", "how do", "what is", "what are",
		"eli5", "like i'm five", "like im five", "simple terms", "simply",
		"beginner", "tutorial", "learn", "understand", "example", "analogy",
		"quiz me", "step by step", "lesson", "intuition",
	},
}

// TaskScores is returned for observability: you can see why a prompt was
// labelled coding rather than teaching.
type TaskScores map[string]float64

// ClassifyTask labels the conversation with a task type using weighted
// keyword hits on the latest user message (what the user wants NOW) plus a
// smaller weight on earlier turns. Code blocks are a strong coding signal.
//
// Like the difficulty classifier this is a transparent baseline; the
// labelled traffic it produces is the training set for a learned model.
func ClassifyTask(msgs []api.Message) (string, TaskScores) {
	scores := TaskScores{}
	last := -1
	for i, m := range msgs {
		if m.Role == "user" {
			last = i
		}
	}
	for i, m := range msgs {
		if m.Role != "user" {
			continue
		}
		w := 0.3
		if i == last {
			w = 1.0
		}
		lower := " " + strings.ToLower(m.Content) + " "
		for task, kws := range taskKeywords {
			for _, kw := range kws {
				if strings.Contains(lower, kw) {
					scores[task] += w
				}
			}
		}
		if codeRe.MatchString(m.Content) {
			scores[TaskCoding] += 2 * w
		}
	}
	best, bestScore := TaskGeneral, 0.0
	for _, t := range []string{TaskCoding, TaskResearch, TaskTeaching} { // fixed order breaks ties
		if scores[t] > bestScore {
			best, bestScore = t, scores[t]
		}
	}
	return best, scores
}

// ForcedTask returns a task when the caller asked for one via the model
// field, e.g. {"model": "coding"}.
func ForcedTask(model string) (string, bool) {
	for _, t := range Tasks {
		if model == t {
			return t, true
		}
	}
	return "", false
}
