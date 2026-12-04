package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/ConfabulousDev/confab/pkg/config"
)

// The default install directory is ~/.local/bin, shared by install and update.
func TestDefaultInstallDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	got, err := defaultInstallDir()
	if err != nil {
		t.Fatalf("defaultInstallDir: %v", err)
	}
	if want := filepath.Join(home, ".local", "bin"); got != want {
		t.Errorf("defaultInstallDir() = %q, want %q", got, want)
	}
}

// Without --dest, install copies the running binary (symlinks resolved) to
// ~/.local/bin/confab as an executable.
func TestRunInstall_DefaultDirCopiesRunningBinary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	installDest = ""

	captureStdout(t, func() {
		if err := runInstall(installCmd, nil); err != nil {
			t.Fatalf("runInstall: %v", err)
		}
	})

	src, err := config.GetBinaryPath()
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(home, ".local", "bin", "confab")
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatalf("installed binary missing at %s: %v", dest, err)
	}
	if info.Mode().Perm() != 0755 {
		t.Errorf("installed binary mode = %v, want 0755", info.Mode().Perm())
	}
	want, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("installed binary differs from the running binary")
	}
}

// --dest expands a leading tilde, including a bare "~" (the old hand-rolled
// expansion only handled "~/").
func TestRunInstall_DestExpandsTilde(t *testing.T) {
	for _, tt := range []struct{ dest, wantDir string }{
		{"~", ""},
		{"~/bin", "bin"},
	} {
		t.Run(tt.dest, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			installDest = tt.dest
			t.Cleanup(func() { installDest = "" })

			captureStdout(t, func() {
				if err := runInstall(installCmd, nil); err != nil {
					t.Fatalf("runInstall: %v", err)
				}
			})

			dest := filepath.Join(home, tt.wantDir, "confab")
			if _, err := os.Stat(dest); err != nil {
				t.Errorf("--dest %s: binary missing at %s: %v", tt.dest, dest, err)
			}
		})
	}
}
