package llm

import "testing"

func TestStripReasoningWithUnevenLowerCase(t *testing.T) {
	for in, want := range map[string]string{
		"ȺȺȺȺȺȺȺȺȺ</think>ok":             "ok",
		"İİİ hidden</Think>Бег готов":     "Бег готов",
		"a</think>b</reasoning>ȺȺ answer": "ȺȺ answer",
	} {
		if got := stripReasoning(in); got != want {
			t.Errorf("stripReasoning(%q) = %q, want %q", in, got, want)
		}
	}
}
