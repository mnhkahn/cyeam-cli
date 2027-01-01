package cloudinary

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zalando/go-keyring"
)

const (
	keychainService = "cyeam-cli"
	keychainAccount = "cloudinary"
	defaultBaseURL  = "https://api.cloudinary.com/v1_1"
)

var (
	KeyringSet    = keyring.Set
	KeyringGet    = keyring.Get
	KeyringDelete = keyring.Delete
)

type Credentials struct {
	CloudName string `json:"cloud_name"`
	APIKey    string `json:"api_key"`
	APISecret string `json:"api_secret"`
}

func ParseURL(raw string) (Credentials, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Credentials{}, fmt.Errorf("cloudinary URL is empty")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "cloudinary" {
		return Credentials{}, fmt.Errorf("invalid CLOUDINARY_URL, want cloudinary://<api_key>:<api_secret>@<cloud_name>")
	}
	cloudName := strings.Trim(u.Host, "/")
	if u.User == nil {
		return Credentials{}, fmt.Errorf("invalid CLOUDINARY_URL: missing api_key/api_secret")
	}
	key := u.User.Username()
	secret, ok := u.User.Password()
	if key == "" || !ok || secret == "" || cloudName == "" {
		return Credentials{}, fmt.Errorf("invalid CLOUDINARY_URL, want cloudinary://<api_key>:<api_secret>@<cloud_name>")
	}
	return Credentials{CloudName: cloudName, APIKey: key, APISecret: secret}, nil
}

func StoreCredentials(c Credentials) error {
	if c.CloudName == "" || c.APIKey == "" || c.APISecret == "" {
		return fmt.Errorf("cloud name, API key and API secret are required")
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := KeyringSet(keychainService, keychainAccount, string(data)); err == nil {
		removeCredentialsFile()
		return nil
	}
	path, err := credentialsFilePath()
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func ResolveCredentials() (Credentials, error) {
	if raw := strings.TrimSpace(os.Getenv("CLOUDINARY_URL")); raw != "" {
		return ParseURL(raw)
	}
	if value, err := KeyringGet(keychainService, keychainAccount); err == nil {
		var c Credentials
		if err := json.Unmarshal([]byte(value), &c); err == nil && c.CloudName != "" && c.APIKey != "" && c.APISecret != "" {
			return c, nil
		}
	}
	path, err := credentialsFilePath()
	if err == nil {
		if data, err := os.ReadFile(path); err == nil {
			var c Credentials
			if err := json.Unmarshal(data, &c); err == nil && c.CloudName != "" && c.APIKey != "" && c.APISecret != "" {
				return c, nil
			}
		}
	}
	return Credentials{}, fmt.Errorf("CLOUDINARY_URL is not set and no credentials saved; run `cyeam upload login` or export CLOUDINARY_URL=cloudinary://<api_key>:<api_secret>@<cloud_name>")
}

func DeleteCredentials() error {
	removeCredentialsFile()
	_ = KeyringDelete(keychainService, keychainAccount)
	return nil
}

func credentialsFilePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".cyeam")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "cloudinary.json"), nil
}

func removeCredentialsFile() {
	if path, err := credentialsFilePath(); err == nil {
		_ = os.Remove(path)
	}
}

func IsImage(filename string) bool {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".bmp", ".tiff", ".tif", ".webp", ".heic", ".heif", ".avif":
		return true
	}
	return false
}

type Client struct {
	Creds      Credentials
	BaseURL    string
	HTTPClient *http.Client
	Now        func() time.Time
}

func NewClient(c Credentials) *Client {
	return &Client{
		Creds:      c,
		BaseURL:    defaultBaseURL,
		HTTPClient: &http.Client{Timeout: 120 * time.Second},
		Now:        time.Now,
	}
}

type UploadOptions struct {
	FilePath string
	Data     []byte
	Folder   string
	PublicID string
	Convert  bool
}

type UploadResult struct {
	PublicID     string `json:"public_id"`
	SecureURL    string `json:"secure_url"`
	Format       string `json:"format,omitempty"`
	ResourceType string `json:"resource_type,omitempty"`
	Bytes        int64  `json:"bytes"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	Folder       string `json:"folder,omitempty"`
}

func (c *Client) Upload(ctx context.Context, opts UploadOptions) (UploadResult, error) {
	publicID := opts.PublicID
	if publicID == "" {
		base := filepath.Base(opts.FilePath)
		publicID = strings.TrimSuffix(base, filepath.Ext(base))
	}
	ts := fmt.Sprintf("%d", c.Now().Unix())
	params := map[string]string{
		"overwrite":       "true",
		"public_id":       publicID,
		"timestamp":       ts,
		"unique_filename": "false",
		"use_filename":    "true",
	}
	if opts.Folder != "" {
		params["folder"] = opts.Folder
	}
	if opts.Convert && IsImage(opts.FilePath) {
		params["format"] = "webp"
	}
	params["signature"] = signParams(params, c.Creds.APISecret)
	params["api_key"] = c.Creds.APIKey

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := mw.WriteField(k, params[k]); err != nil {
			return UploadResult{}, err
		}
	}
	filename := filepath.Base(opts.FilePath)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, escapeQuotes(filename)))
	h.Set("Content-Type", "application/octet-stream")
	part, err := mw.CreatePart(h)
	if err != nil {
		return UploadResult{}, err
	}
	if _, err := part.Write(opts.Data); err != nil {
		return UploadResult{}, err
	}
	if err := mw.Close(); err != nil {
		return UploadResult{}, err
	}

	endpoint := strings.TrimRight(c.BaseURL, "/") + "/" + url.PathEscape(c.Creds.CloudName) + "/auto/upload"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return UploadResult{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return UploadResult{}, fmt.Errorf("upload %s: %w", filename, err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return UploadResult{}, err
	}
	if resp.StatusCode != http.StatusOK {
		var apiErr struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(respBody, &apiErr) == nil && apiErr.Error.Message != "" {
			return UploadResult{}, fmt.Errorf("cloudinary upload %s failed (%d): %s", filename, resp.StatusCode, apiErr.Error.Message)
		}
		return UploadResult{}, fmt.Errorf("cloudinary upload %s failed (%d)", filename, resp.StatusCode)
	}
	var result UploadResult
	if err := json.Unmarshal(respBody, &result); err != nil {
		return UploadResult{}, fmt.Errorf("decode cloudinary response: %w", err)
	}
	return result, nil
}

func signParams(params map[string]string, secret string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if k == "signature" || k == "api_key" || k == "file" || params[k] == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+params[k])
	}
	sum := sha1.Sum([]byte(strings.Join(parts, "&") + secret))
	return hex.EncodeToString(sum[:])
}

func escapeQuotes(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}
