package pathcanon

import (
	"os"
	"path/filepath"
	"testing"
)

// TestCanonicalDirTrailingSlashAndDots: trailing slashes and dot-segments
// must normalize away so two spellings of one dir match.
func TestCanonicalDirTrailingSlashAndDots(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "child")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	want := CanonicalDir(sub)

	if got := CanonicalDir(sub + "/"); got != want {
		t.Errorf("trailing slash: CanonicalDir(%q)=%q, want %q", sub+"/", got, want)
	}
	dotted := filepath.Join(dir, "child", ".", "..", "child")
	if got := CanonicalDir(dotted); got != want {
		t.Errorf("dot segments: CanonicalDir(%q)=%q, want %q", dotted, got, want)
	}
}

// TestCanonicalDirTilde: a leading ~ must expand to the home directory.
func TestCanonicalDirTilde(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home dir: %v", err)
	}
	if got, want := CanonicalDir("~"), CanonicalDir(home); got != want {
		t.Errorf("CanonicalDir(\"~\")=%q, want %q", got, want)
	}
}

// TestExpandTilde: a leading "~" alone or followed by a separator becomes
// the home dir; every other form is returned unchanged.
func TestExpandTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	tests := []struct{ in, want string }{
		{"~", home},
		{"~/bin", filepath.Join(home, "bin")},
		{"~/", home},
		{"/abs/path", "/abs/path"},
		{"rel/path", "rel/path"},
		{"~user/bin", "~user/bin"},
		{"a/~/b", "a/~/b"},
		{"", ""},
	}
	for _, tt := range tests {
		got, err := ExpandTilde(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("ExpandTilde(%q) = (%q, %v), want (%q, nil)", tt.in, got, err, tt.want)
		}
	}
}

// TestExpandTildeNoHome: with no home dir, a tilde path is an error (never a
// literal "~" path), and a path without a tilde still needs no home dir.
func TestExpandTildeNoHome(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("home", "")
	if got, err := ExpandTilde("~/bin"); err == nil {
		t.Errorf("ExpandTilde(\"~/bin\") with no home = (%q, nil), want an error", got)
	}
	if got, err := ExpandTilde("/abs"); err != nil || got != "/abs" {
		t.Errorf("ExpandTilde(\"/abs\") with no home = (%q, %v), want (\"/abs\", nil)", got, err)
	}
}

// TestCanonicalDirSymlink: a symlinked dir and its real target must
// canonicalize to the same string (EvalSymlinks both ends). This is the
// core de-risk for the derivation matching contract.
func TestCanonicalDirSymlink(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	if got, want := CanonicalDir(link), CanonicalDir(real); got != want {
		t.Errorf("symlink not resolved: CanonicalDir(%q)=%q, want %q", link, got, want)
	}
}

// TestCanonicalDirIdempotent: canonicalizing an already-canonical path is a
// no-op.
func TestCanonicalDirIdempotent(t *testing.T) {
	dir := t.TempDir()
	once := CanonicalDir(dir)
	if twice := CanonicalDir(once); twice != once {
		t.Errorf("not idempotent: CanonicalDir(%q)=%q != %q", once, twice, once)
	}
}
