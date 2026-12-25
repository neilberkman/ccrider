package tui

import "testing"

func TestInDirectory(t *testing.T) {
	cases := []struct {
		dir, root string
		want      bool
	}{
		{"/work/app", "/work/app", true},
		{"/work/app/", "/work/app", true},
		{"/work/app/cmd/tool", "/work/app", true},
		{"/work/app-old", "/work/app", false},
		{"/work/application", "/work/app", false},
		{"/other/work/app", "/work/app", false},
		{"/work", "/work/app", false},
		{"/anything", "/", true},
		{"", "/work/app", false},
		{"/work/app", "", false},
	}
	for _, c := range cases {
		if got := inDirectory(c.dir, c.root); got != c.want {
			t.Errorf("inDirectory(%q, %q) = %v, want %v", c.dir, c.root, got, c.want)
		}
	}
}
