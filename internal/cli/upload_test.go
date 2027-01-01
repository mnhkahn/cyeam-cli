package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mnhkahn/cyeam-cli/internal/cloudinary"
)

func stubUploadKeyring(t *testing.T) {
	t.Helper()
	oldSet, oldGet, oldDel := cloudinary.KeyringSet, cloudinary.KeyringGet, cloudinary.KeyringDelete
	cloudinary.KeyringSet = func(string, string, string) error { return errors.New("no keyring") }
	cloudinary.KeyringGet = func(string, string) (string, error) { return "", errors.New("no keyring") }
	cloudinary.KeyringDelete = func(string, string) error { return nil }
	t.Cleanup(func() {
		cloudinary.KeyringSet, cloudinary.KeyringGet, cloudinary.KeyringDelete = oldSet, oldGet, oldDel
	})
}

func TestExpandUploadPaths(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "b.jpg"), []byte("b"), 0644)
	os.WriteFile(filepath.Join(dir, "a.png"), []byte("a"), 0644)
	os.WriteFile(filepath.Join(dir, ".hidden"), []byte("h"), 0644)
	os.Mkdir(filepath.Join(dir, "sub"), 0755)
	os.WriteFile(filepath.Join(dir, "sub", "nested.png"), []byte("n"), 0644)

	paths, err := expandUploadPaths([]string{dir, filepath.Join(dir, "a.png")})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(dir, "a.png"), filepath.Join(dir, "b.jpg")}
	if len(paths) != 2 || paths[0] != want[0] || paths[1] != want[1] {
		t.Fatalf("got %v, want %v", paths, want)
	}
}

func TestUploadCommandMissingCredentials(t *testing.T) {
	stubUploadKeyring(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLOUDINARY_URL", "")
	f := filepath.Join(home, "a.txt")
	os.WriteFile(f, []byte("hi"), 0644)

	var out bytes.Buffer
	root := NewRootCommand(Dependencies{Stdout: &out})
	root.SetArgs([]string{"upload", f, "--no-analytics"})
	if err := root.Execute(); err == nil {
		t.Fatal("expected credential error")
	}
}

func TestUploadLoginFromStdin(t *testing.T) {
	stubUploadKeyring(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLOUDINARY_URL", "")

	cmd := newUploadLoginCommand()
	cmd.SetIn(bytes.NewBufferString("cloudinary://k:s@cyeam\n"))
	cmd.SetOut(&bytes.Buffer{})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	creds, err := cloudinary.ResolveCredentials()
	if err != nil || creds.CloudName != "cyeam" || creds.APIKey != "k" || creds.APISecret != "s" {
		t.Fatalf("saved creds = %+v, err %v", creds, err)
	}

	logout := newUploadLogoutCommand()
	logout.SetOut(&bytes.Buffer{})
	if err := logout.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := cloudinary.ResolveCredentials(); err == nil || strings.Contains(err.Error(), "cloudinary.json:") {
		t.Fatalf("expected missing credentials after logout, got %v", err)
	}
}
