package codexsessions

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSessionDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	def := filepath.Join(home, ".codex", "sessions")
	codexHome := filepath.Join(t.TempDir(), "codex-work")
	for _, dir := range []string{def, filepath.Join(codexHome, "sessions")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("CODEX_HOME", "")
	if got, want := SessionDirs(), []string{def}; !reflect.DeepEqual(got, want) {
		t.Errorf("SessionDirs() without CODEX_HOME = %q, want %q", got, want)
	}

	t.Setenv("CODEX_HOME", codexHome)
	if got, want := SessionDirs(), []string{def, filepath.Join(codexHome, "sessions")}; !reflect.DeepEqual(got, want) {
		t.Errorf("SessionDirs() = %q, want %q", got, want)
	}

	// Without ~/.codex, CODEX_HOME alone is read.
	if err := os.RemoveAll(filepath.Join(home, ".codex")); err != nil {
		t.Fatal(err)
	}
	if got, want := SessionDirs(), []string{filepath.Join(codexHome, "sessions")}; !reflect.DeepEqual(got, want) {
		t.Errorf("SessionDirs() without ~/.codex = %q, want %q", got, want)
	}
}
