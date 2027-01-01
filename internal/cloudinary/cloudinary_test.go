package cloudinary

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func stubKeyring(t *testing.T) {
	t.Helper()
	oldSet, oldGet, oldDel := KeyringSet, KeyringGet, KeyringDelete
	KeyringSet = func(string, string, string) error { return errors.New("no keyring") }
	KeyringGet = func(string, string) (string, error) { return "", errors.New("no keyring") }
	KeyringDelete = func(string, string) error { return nil }
	t.Cleanup(func() {
		KeyringSet, KeyringGet, KeyringDelete = oldSet, oldGet, oldDel
	})
}

func TestParseURL(t *testing.T) {
	c, err := ParseURL("cloudinary://123456:abc-def_xyz@cyeam")
	if err != nil {
		t.Fatal(err)
	}
	if c.CloudName != "cyeam" || c.APIKey != "123456" || c.APISecret != "abc-def_xyz" {
		t.Fatalf("unexpected creds: %+v", c)
	}
	for _, bad := range []string{"", "https://a:b@cyeam", "cloudinary://abc@cyeam", "cloudinary://a:@cyeam"} {
		if _, err := ParseURL(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestCredentialsFileFallback(t *testing.T) {
	stubKeyring(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLOUDINARY_URL", "")

	creds := Credentials{CloudName: "cyeam", APIKey: "k", APISecret: "s"}
	if err := StoreCredentials(creds); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(home, ".cyeam", "cloudinary.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("want 0600, got %o", info.Mode().Perm())
	}

	got, err := ResolveCredentials()
	if err != nil || got != creds {
		t.Fatalf("got %+v, err %v", got, err)
	}

	t.Setenv("CLOUDINARY_URL", "cloudinary://envkey:envsecret@cyeam")
	envCreds, err := ResolveCredentials()
	if err != nil || envCreds.APIKey != "envkey" {
		t.Fatalf("env override failed: %+v %v", envCreds, err)
	}

	if err := DeleteCredentials(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLOUDINARY_URL", "")
	if _, err := ResolveCredentials(); err == nil {
		t.Fatal("expected missing credentials error")
	}
}

func TestUploadMultipartAndSignature(t *testing.T) {
	var gotPath string
	var fields map[string]string
	var fileBytes []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := r.ParseMultipartForm(10 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		fields = map[string]string{}
		for k, v := range r.MultipartForm.Value {
			fields[k] = v[0]
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer f.Close()
		fileBytes, _ = io.ReadAll(f)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"public_id":"uploads/pic","secure_url":"https://res.cloudinary.com/cyeam/image/upload/v1/uploads/pic.webp","format":"webp","bytes":12,"width":2,"height":3}`)
	}))
	defer srv.Close()

	c := NewClient(Credentials{CloudName: "cyeam", APIKey: "key123", APISecret: "secret456"})
	c.BaseURL = srv.URL + "/v1_1"
	c.Now = func() time.Time { return time.Unix(1700000000, 0) }

	res, err := c.Upload(context.Background(), UploadOptions{
		FilePath: "dir/pic.png",
		Data:     []byte("fake-png-bytes"),
		Folder:   "uploads",
		Convert:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1_1/cyeam/auto/upload" {
		t.Fatalf("path = %s", gotPath)
	}
	if string(fileBytes) != "fake-png-bytes" {
		t.Fatalf("file bytes = %q", fileBytes)
	}
	for k, want := range map[string]string{
		"folder":          "uploads",
		"public_id":       "pic",
		"overwrite":       "true",
		"unique_filename": "false",
		"use_filename":    "true",
		"format":          "webp",
		"timestamp":       "1700000000",
		"api_key":         "key123",
	} {
		if fields[k] != want {
			t.Fatalf("field %s = %q, want %q", k, fields[k], want)
		}
	}
	wantSig := signParams(fields, "secret456")
	if fields["signature"] != wantSig {
		t.Fatalf("signature = %s, want %s", fields["signature"], wantSig)
	}
	if res.SecureURL == "" || res.Format != "webp" {
		t.Fatalf("unexpected result: %+v", res)
	}

	if _, err := c.Upload(context.Background(), UploadOptions{
		FilePath: "notes.txt",
		Data:     []byte("hello"),
		Convert:  true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["format"]; ok {
		t.Fatalf("non-image should not set format param: %v", fields)
	}
}

func TestIsImage(t *testing.T) {
	if !IsImage("a.JPG") || !IsImage("a.heic") || IsImage("a.txt") || IsImage("a.svg") {
		t.Fatal("IsImage mismatch")
	}
}
