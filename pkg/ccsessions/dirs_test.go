package ccsessions

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func TestExistingDirs(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	mkdirs(t, a, b)
	linkToA := filepath.Join(root, "link-to-a")
	symlink(t, a, linkToA)
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	got := ExistingDirs([]string{
		linkToA,                        // first path to a: kept
		a,                              // a again, under its own name: dropped
		filepath.Join(root, "gone"),    // missing
		file,                           // not a directory
		"relative/dir",                 // relative
		"",                             // empty
		b + string(filepath.Separator), // b, written with a trailing separator
	})
	want := []string{linkToA, b}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ExistingDirs() = %q, want %q", got, want)
	}
}

func TestProjectDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	def := filepath.Join(home, ".claude", "projects")
	work := filepath.Join(home, ".claude-work", "projects")
	elsewhere := filepath.Join(t.TempDir(), "config")
	mkdirs(t, def, work, filepath.Join(elsewhere, "projects"))
	// ~/.claude-empty has no projects directory and is left out.
	mkdirs(t, filepath.Join(home, ".claude-empty"))
	// ~/.claude-alias/projects leads to the default directory.
	mkdirs(t, filepath.Join(home, ".claude-alias"))
	symlink(t, def, filepath.Join(home, ".claude-alias", "projects"))

	t.Setenv("CLAUDE_CONFIG_DIR", elsewhere)
	got := ProjectDirs()
	want := []string{def, filepath.Join(elsewhere, "projects"), work}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ProjectDirs() = %q, want %q", got, want)
	}
}

// The default directory comes first even when CLAUDE_CONFIG_DIR leads to
// it, so its sessions keep the path they were imported from.
func TestProjectDirsKeepsDefaultName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	def := filepath.Join(home, ".claude", "projects")
	mkdirs(t, def)
	mkdirs(t, filepath.Join(home, ".claude-xuku"))
	symlink(t, def, filepath.Join(home, ".claude-xuku", "projects"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude-xuku"))

	if got, want := ProjectDirs(), []string{def}; !reflect.DeepEqual(got, want) {
		t.Errorf("ProjectDirs() = %q, want %q", got, want)
	}
}

func TestExpandHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	tests := map[string]string{
		"~":            home,
		"~/x/y":        filepath.Join(home, "x", "y"),
		"/abs/path":    "/abs/path",
		"~user/x":      "~user/x",
		"relative/dir": "relative/dir",
	}
	for in, want := range tests {
		if got := ExpandHome(in); got != want {
			t.Errorf("ExpandHome(%q) = %q, want %q", in, got, want)
		}
	}
}
