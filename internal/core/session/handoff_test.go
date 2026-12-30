package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neilberkman/ccrider/internal/core/db"
)

func TestHandoffTargetsListEveryOtherTerminalAgent(t *testing.T) {
	for _, source := range ProviderNames() {
		listed := map[string]bool{}
		for _, target := range HandoffTargets(source) {
			if target.Provider == source {
				t.Errorf("%s: its own agent is listed as a handoff", source)
			}
			if target.Product == "" {
				t.Errorf("%s: %s has no product name", source, target.Provider)
			}
			listed[target.Provider] = true
		}
		for _, p := range providers {
			want := p.Name != source && p.Binary != ""
			if listed[p.Name] != want {
				t.Errorf("source %s: %s listed = %v, want %v", source, p.Name, listed[p.Name], want)
			}
		}
	}
}

// A row with no provider is Claude's, as everywhere else in this package.
func TestHandoffTargetsTreatsEmptySourceAsClaude(t *testing.T) {
	for _, target := range HandoffTargets("") {
		if target.Provider == ProviderClaude {
			t.Fatal("Claude is listed as a handoff from a Claude session")
		}
	}
}

// Every agent with a terminal command either starts with a prompt or says why
// it can't, so a provider added later can't be offered and then fail.
func TestEveryTerminalAgentStartsOrSaysWhyNot(t *testing.T) {
	for _, p := range providers {
		if p.Binary == "" {
			continue
		}
		if (p.StartWithPrompt == nil) == (p.HandoffUnavailable == "") {
			t.Errorf("%s: set exactly one of StartWithPrompt and HandoffUnavailable", p.Name)
		}
	}
}

func TestHandoffTargetsReportsMissingBinary(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, target := range HandoffTargets(ProviderClaude) {
		if want := target.Provider == ProviderCodex; target.OnPath != want {
			t.Errorf("%s OnPath = %v, want %v", target.Provider, target.OnPath, want)
		}
	}
}

func TestHandoffCommand(t *testing.T) {
	flags := []string{"--one", "--two"}
	for provider, want := range map[string]string{
		"":                  `claude --one --two 'it'\''s here'`,
		ProviderClaude:      `claude --one --two 'it'\''s here'`,
		ProviderCodex:       `codex --one --two 'it'\''s here'`,
		ProviderCopilot:     `copilot --one --two -i 'it'\''s here'`,
		ProviderOpenCode:    `opencode --one --two --prompt 'it'\''s here'`,
		ProviderPi:          `pi --one --two 'it'\''s here'`,
		ProviderAntigravity: `agy --one --two -i 'it'\''s here'`,
		ProviderAmp:         `printf %s 'it'\''s here' | amp --one --two`,
	} {
		got, err := HandoffCommand(provider, "it's here", flags)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v\nwant %q", provider, got, err, want)
		}
	}
}

func TestHandoffCommandRefusesAgentsThatCannotStart(t *testing.T) {
	for _, provider := range []string{ProviderRovo, ProviderAntigravityIDE, ProviderAntigravityDesktop} {
		if cmd, err := HandoffCommand(provider, "hello", nil); err == nil || cmd != "" {
			t.Errorf("%s: got %q, %v; want an error", provider, cmd, err)
		}
	}
}

func TestHandoffPrompt(t *testing.T) {
	prompt := HandoffPrompt(ProviderCodex, "rollout-1", "/tmp/sessions.db")
	for _, want := range []string{"Codex CLI", "rollout-1", "get_session_messages", "last_n", "/tmp/sessions.db"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q: %s", want, prompt)
		}
	}
	if strings.ContainsAny(prompt, "\r\n") {
		t.Errorf("prompt spans lines: %q", prompt)
	}
}

func TestHandoffWorkingDir(t *testing.T) {
	project, worktree := t.TempDir(), t.TempDir()
	missing := filepath.Join(project, "gone")
	for _, tt := range []struct{ name, project, lastCwd, want string }{
		{"last directory", project, worktree, worktree},
		{"last directory deleted", project, missing, project},
		{"no last directory", project, "", project},
		{"both deleted", missing, missing, ""},
	} {
		got, err := HandoffWorkingDir(tt.project, tt.lastCwd)
		if got != tt.want || (err != nil) != (tt.want == "") {
			t.Errorf("%s: got %q, %v; want %q", tt.name, got, err, tt.want)
		}
	}
}

// The command in the prompt has to work as written, since it is all an agent
// without the MCP server has. Quoting goes wrong twice over here: the path is
// quoted inside a prompt that is itself quoted for the shell.
func TestHandoffPromptCommandReadsTheSession(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session's db")
	database, err := db.New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if _, err := database.Exec(`INSERT INTO sessions(session_id, summary, project_path, cwd, created_at, updated_at)
		VALUES ('selected', 'Handoff test', '/project', '/project', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO messages(session_id, uuid, type, sender, text_content, timestamp, sequence)
		VALUES (1, 'msg', 'user', '', 'Read on demand', CURRENT_TIMESTAMP, 1)`); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", filepath.Join(dir, "ccrider"), "../../../cmd/ccrider")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	cmd, err := HandoffCommand(ProviderCodex, HandoffPrompt(ProviderClaude, "selected", path), nil)
	if err != nil {
		t.Fatal(err)
	}
	received, err := exec.Command("sh", "-c", "codex() { printf %s \"$1\"; }; "+cmd).Output()
	if err != nil {
		t.Fatal(err)
	}
	_, lookup, ok := strings.Cut(string(received), "run: ")
	if !ok {
		t.Fatalf("no command in prompt %q", received)
	}
	out, err := exec.Command("sh", "-c", lookup).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Read on demand") {
		t.Fatalf("%s\n%v: %s", lookup, err, out)
	}
}
