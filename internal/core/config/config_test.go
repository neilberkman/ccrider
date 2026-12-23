package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// writeConfigToml points HOME at a temp dir and writes config.toml there.
func writeConfigToml(t *testing.T, content string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "ccrider")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadPerProviderFlags(t *testing.T) {
	writeConfigToml(t, `claude_flags = ["--dangerously-skip-permissions"]
codex_flags = ["--dangerously-bypass-approvals-and-sandbox"]
copilot_flags = ["--allow-all-tools"]
opencode_flags = ["--model", "anthropic/claude-sonnet-4"]
pi_flags = ["--offline", "--no-extensions"]
`)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"--dangerously-skip-permissions"}; !reflect.DeepEqual(cfg.ClaudeFlags, want) {
		t.Errorf("ClaudeFlags = %v, want %v", cfg.ClaudeFlags, want)
	}
	if want := []string{"--dangerously-bypass-approvals-and-sandbox"}; !reflect.DeepEqual(cfg.CodexFlags, want) {
		t.Errorf("CodexFlags = %v, want %v", cfg.CodexFlags, want)
	}
	if want := []string{"--allow-all-tools"}; !reflect.DeepEqual(cfg.CopilotFlags, want) {
		t.Errorf("CopilotFlags = %v, want %v", cfg.CopilotFlags, want)
	}
	if want := []string{"--model", "anthropic/claude-sonnet-4"}; !reflect.DeepEqual(cfg.OpenCodeFlags, want) {
		t.Errorf("OpenCodeFlags = %v, want %v", cfg.OpenCodeFlags, want)
	}
	if want := []string{"--offline", "--no-extensions"}; !reflect.DeepEqual(cfg.PiFlags, want) {
		t.Errorf("PiFlags = %v, want %v", cfg.PiFlags, want)
	}
}

func TestSaveRoundTripsPerProviderFlags(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	in := &Config{
		AmpEnabled:    true,
		RovoEnabled:   true,
		ClaudeFlags:   []string{"--claude-only"},
		CodexFlags:    []string{"--codex-only"},
		CopilotFlags:  []string{"--copilot-only"},
		OpenCodeFlags: []string{"--opencode-only"},
		PiFlags:       []string{"--pi-only"},
	}
	if err := Save(in); err != nil {
		t.Fatal(err)
	}

	out, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.ClaudeFlags, in.ClaudeFlags) {
		t.Errorf("ClaudeFlags = %v, want %v", out.ClaudeFlags, in.ClaudeFlags)
	}
	if !reflect.DeepEqual(out.CodexFlags, in.CodexFlags) {
		t.Errorf("CodexFlags = %v, want %v", out.CodexFlags, in.CodexFlags)
	}
	if !reflect.DeepEqual(out.CopilotFlags, in.CopilotFlags) {
		t.Errorf("CopilotFlags = %v, want %v", out.CopilotFlags, in.CopilotFlags)
	}
	if !reflect.DeepEqual(out.OpenCodeFlags, in.OpenCodeFlags) {
		t.Errorf("OpenCodeFlags = %v, want %v", out.OpenCodeFlags, in.OpenCodeFlags)
	}
	if !reflect.DeepEqual(out.PiFlags, in.PiFlags) {
		t.Errorf("PiFlags = %v, want %v", out.PiFlags, in.PiFlags)
	}
	if !out.RovoEnabled {
		t.Error("RovoEnabled = false, want true")
	}
	if !out.AmpEnabled {
		t.Error("AmpEnabled = false, want true")
	}
}

func TestLoadOptionalProvidersDefaultOff(t *testing.T) {
	writeConfigToml(t, "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RovoEnabled {
		t.Error("RovoEnabled = true by default")
	}
	if cfg.AmpEnabled {
		t.Error("AmpEnabled = true by default")
	}
}
