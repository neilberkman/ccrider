package pisessions

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func piHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(envAgentDir, "")
	t.Setenv(envSessionDir, "")
	return home
}

func mkdir(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeSettings(t *testing.T, agentDir, content string) {
	t.Helper()
	mkdir(t, agentDir)
	if err := os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSessionDirsDefault(t *testing.T) {
	home := piHome(t)
	if got := SessionDirs(); len(got) != 0 {
		t.Errorf("SessionDirs() with no Pi directory = %q, want none", got)
	}
	def := mkdir(t, filepath.Join(home, ".pi", "agent", "sessions"))
	if got, want := SessionDirs(), []string{def}; !reflect.DeepEqual(got, want) {
		t.Errorf("SessionDirs() = %q, want %q", got, want)
	}
}

// Every place Pi may have written sessions is read, the default first:
// sessions written before a setting changed stay where they were.
func TestSessionDirsReadsEveryConfiguredDirectory(t *testing.T) {
	home := piHome(t)
	def := mkdir(t, filepath.Join(home, ".pi", "agent", "sessions"))

	xdgAgent := filepath.Join(home, ".config", "pi")
	xdgAgentSessions := mkdir(t, filepath.Join(xdgAgent, "sessions"))
	fromSettings := mkdir(t, filepath.Join(home, "pi-settings-sessions"))
	writeSettings(t, xdgAgent, `{"theme":"dark","sessionDir":"~/pi-settings-sessions"}`)
	fromEnv := mkdir(t, filepath.Join(home, ".local", "state", "pi", "sessions"))

	t.Setenv(envAgentDir, "~/.config/pi")
	t.Setenv(envSessionDir, fromEnv)

	want := []string{def, xdgAgentSessions, fromSettings, fromEnv}
	if got := SessionDirs(); !reflect.DeepEqual(got, want) {
		t.Errorf("SessionDirs() = %q, want %q", got, want)
	}
}

// Without the default directory, a configured one is read on its own.
func TestSessionDirsWithoutDefault(t *testing.T) {
	home := piHome(t)
	fromEnv := mkdir(t, filepath.Join(home, "sessions-elsewhere"))
	t.Setenv(envSessionDir, fromEnv)
	if got, want := SessionDirs(), []string{fromEnv}; !reflect.DeepEqual(got, want) {
		t.Errorf("SessionDirs() = %q, want %q", got, want)
	}
}

func TestSessionDirsSettingsInDefaultAgentDir(t *testing.T) {
	home := piHome(t)
	fromSettings := mkdir(t, filepath.Join(home, "abs-sessions"))
	// A byte order mark, as some editors write, doesn't stop Pi reading the file.
	writeSettings(t, filepath.Join(home, ".pi", "agent"), "\xef\xbb\xbf"+`{"sessionDir":"`+filepath.ToSlash(fromSettings)+`"}`)
	if got, want := SessionDirs(), []string{fromSettings}; !reflect.DeepEqual(got, want) {
		t.Errorf("SessionDirs() = %q, want %q", got, want)
	}
}

// Pi reads a relative sessionDir against each run's working directory, so it
// names no one directory to import.
func TestSessionDirsIgnoresRelativeAndInvalidSettings(t *testing.T) {
	home := piHome(t)
	agent := filepath.Join(home, ".pi", "agent")
	mkdir(t, filepath.Join(home, "rel"))
	writeSettings(t, agent, `{"sessionDir":"rel"}`)
	if got := SessionDirs(); len(got) != 0 {
		t.Errorf("SessionDirs() with a relative sessionDir = %q, want none", got)
	}
	writeSettings(t, agent, `{not json`)
	if got := SessionDirs(); len(got) != 0 {
		t.Errorf("SessionDirs() with unreadable settings = %q, want none", got)
	}
}
