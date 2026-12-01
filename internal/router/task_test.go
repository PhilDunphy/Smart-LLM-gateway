package router

import (
	"testing"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/api"
)

func TestClassifyTask(t *testing.T) {
	cases := map[string]string{
		"Why does my Python function throw a KeyError? ```d = {}\nd['x']```":      TaskCoding,
		"Write a SQL query to find duplicate emails":                              TaskCoding,
		"What does recent research say about intermittent fasting? Cite studies.": TaskResearch,
		"Compare the market share of EV makers with sources":                      TaskResearch,
		"Explain photosynthesis in simple terms like I'm five":                    TaskTeaching,
		"How does a hash map work? Give me an analogy":                            TaskTeaching,
		"Write a cute good morning message for Arnav":                             TaskGeneral,
	}
	for in, want := range cases {
		got, scores := ClassifyTask([]api.Message{{Role: "user", Content: in}})
		if got != want {
			t.Errorf("%q: got %s want %s (scores %v)", in, got, want, scores)
		}
	}
}

func TestLatestTurnWins(t *testing.T) {
	msgs := []api.Message{
		{Role: "user", Content: "debug this python code"},
		{Role: "assistant", Content: "done"},
		{Role: "user", Content: "now explain recursion simply like a teacher, with an analogy"},
	}
	if got, s := ClassifyTask(msgs); got != TaskTeaching {
		t.Fatalf("got %s %v", got, s)
	}
}

func TestForcedTask(t *testing.T) {
	if task, ok := ForcedTask("research"); !ok || task != TaskResearch {
		t.Fatal("research should be forced")
	}
	if _, ok := ForcedTask("auto"); ok {
		t.Fatal("auto is not a task")
	}
}
