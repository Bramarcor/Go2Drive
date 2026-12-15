package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
)

// DefaultFeedURL is the stable, anonymous URL of the signed update manifest
// hosted as a GitHub Releases asset. It is a var (not const) so E2E builds can
// override it with -ldflags -X.
var DefaultFeedURL = "https://github.com/Bramarcor/Go2Drive/releases/latest/download/stable.json"

// ReleasePageURL is the public page opened for manual downloads.
const ReleasePageURL = "https://github.com/Bramarcor/Go2Drive/releases/latest"

const (
	// DefaultChannel is the default release channel.
	DefaultChannel = "stable"

	schemaVersionSupported = 1
	maxManifestBytes       = 8 * 1024 * 1024
	maxSignatureBytes      = 64 * 1024
	artifactURLMetadataKey = "feed.artifact.url"
)

// Feed implements updater.Provider against the signed Go2Drive manifest
// protocol: stable.json plus a detached Ed25519 signature in stable.json.sig,
// both verified over the exact manifest bytes before anything is parsed.
type Feed struct {
	manifestURL string
	publicKey   ed25519.PublicKey
	channel     string
	client      *http.Client
}

// NewFeed creates a Feed provider for manifestURL using publicKey as the
// pinned trust root. The default channel is stable.
func NewFeed(manifestURL string, publicKey ed25519.PublicKey) (*Feed, error) {
	manifestURL = strings.TrimSpace(manifestURL)
	if manifestURL == "" {
		return nil, errors.New("update: manifest URL is required")
	}
	u, err := url.Parse(manifestURL)
	if err != nil {
		return nil, fmt.Errorf("update: invalid manifest URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("update: unsupported manifest URL scheme %q", u.Scheme)
	}
	if len(publicKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("update: public key has length %d, want %d", len(publicKey), ed25519.PublicKeySize)
	}
	return &Feed{
		manifestURL: manifestURL,
		publicKey:   append(ed25519.PublicKey(nil), publicKey...),
		channel:     DefaultChannel,
		client:      &http.Client{Timeout: 30 * time.Second},
	}, nil
}

// Name implements updater.Provider.
func (f *Feed) Name() string { return "go2drive-feed" }

// WithChannel returns f configured to accept releases for channel. An empty
// value leaves the current channel unchanged.
func (f *Feed) WithChannel(channel string) *Feed {
	if strings.TrimSpace(channel) != "" {
		f.channel = strings.TrimSpace(channel)
	}
	return f
}

type manifest struct {
	SchemaVersion int                `json:"schemaVersion"`
	Version       string             `json:"version"`
	Channel       string             `json:"channel"`
	Name          string             `json:"name"`
	Notes         string             `json:"notes"`
	PublishedAt   string             `json:"publishedAt"`
	Artifacts     []manifestArtifact `json:"artifacts"`
	Metadata      map[string]any     `json:"metadata"`
}

type manifestArtifact struct {
	URL           string `json:"url"`
	Filename      string `json:"filename"`
	Filetype      string `json:"filetype"`
	Size          int64  `json:"size"`
	Platform      string `json:"platform"`
	Arch          string `json:"arch"`
	DigestAlgo    string `json:"digestAlgo"`
	Digest        string `json:"digest"`
	SignatureAlgo string `json:"signatureAlgo"`
	Signature     string `json:"signature"`
}

// Check implements updater.Provider. It downloads and verifies stable.json,
// compares the advertised version against req.CurrentVersion and selects the
// artifact matching the requested platform and architecture.
func (f *Feed) Check(ctx context.Context, req updater.CheckRequest) (*updater.Release, error) {
	if strings.TrimSpace(req.CurrentVersion) == "" {
		return nil, errors.New("update: CurrentVersion is required")
	}

	body, finalURL, notFound, err := f.fetchManifest(ctx)
	if err != nil {
		return nil, err
	}
	if notFound {
		return nil, nil
	}

	signature, err := f.fetchSignature(ctx)
	if err != nil {
		return nil, err
	}
	if !ed25519.Verify(f.publicKey, body, signature) {
		return nil, errors.New("update: manifest signature verification failed")
	}

	var m manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("update: decode manifest: %w", err)
	}
	if m.SchemaVersion != schemaVersionSupported {
		return nil, fmt.Errorf("update: unsupported manifest schemaVersion %d (want %d)", m.SchemaVersion, schemaVersionSupported)
	}
	if strings.TrimSpace(m.Version) == "" {
		return nil, errors.New("update: manifest missing version")
	}
	if m.Channel != "" && !strings.EqualFold(m.Channel, f.channel) {
		return nil, nil
	}

	newer, err := isNewerVersion(m.Version, req.CurrentVersion)
	if err != nil {
		return nil, fmt.Errorf("update: compare versions: %w", err)
	}
	if !newer {
		return nil, nil
	}

	art, ok := pickArtifact(m.Artifacts, req.Platform, req.Arch)
	if !ok {
		return nil, fmt.Errorf("update: manifest %s has no artifact for %s/%s", m.Version, req.Platform, req.Arch)
	}
	if strings.TrimSpace(art.URL) == "" {
		return nil, fmt.Errorf("update: manifest %s artifact for %s/%s has no url", m.Version, req.Platform, req.Arch)
	}

	baseURL := finalURL
	if baseURL == nil {
		baseURL, err = url.Parse(f.manifestURL)
		if err != nil {
			return nil, fmt.Errorf("update: manifest URL: %w", err)
		}
	}
	resolvedURL, err := resolveArtifactURL(baseURL, art.URL)
	if err != nil {
		return nil, fmt.Errorf("update: resolve artifact url: %w", err)
	}

	if art.Digest == "" {
		return nil, fmt.Errorf("update: manifest %s artifact has no digest", m.Version)
	}
	if !strings.EqualFold(art.DigestAlgo, "sha256") {
		return nil, fmt.Errorf("update: unsupported digest algorithm %q", art.DigestAlgo)
	}
	digest := decodeB64(art.Digest)
	if digest == nil {
		return nil, fmt.Errorf("update: manifest %s artifact digest is not valid base64", m.Version)
	}
	if len(digest) != sha256.Size {
		return nil, fmt.Errorf("update: manifest %s artifact digest has length %d, want %d", m.Version, len(digest), sha256.Size)
	}

	filename := art.Filename
	if filename == "" {
		filename = filenameFromURL(resolvedURL)
	}
	filetype := art.Filetype
	if filetype == "" {
		filetype = filetypeFromFilename(filename)
	}

	metadata := make(map[string]any, len(m.Metadata)+1)
	for k, v := range m.Metadata {
		metadata[k] = v
	}
	metadata[artifactURLMetadataKey] = resolvedURL

	return &updater.Release{
		Version:     strings.TrimPrefix(strings.TrimSpace(m.Version), "v"),
		Channel:     m.Channel,
		Name:        m.Name,
		Notes:       m.Notes,
		PublishedAt: parsePublishedAt(m.PublishedAt),
		Artifact: updater.Artifact{
			Filename: filename,
			Filetype: filetype,
			Size:     art.Size,
			Platform: req.Platform,
			Arch:     req.Arch,
		},
		// The whole manifest is already authenticated above. Do not pass an
		// artifact signature here: that would activate Wails' fail-closed
		// Config.PublicKey path, which verifies only the digest.
		Verification: &updater.Verification{
			DigestAlgo: "sha256",
			Digest:     digest,
		},
		Metadata: metadata,
	}, nil
}

// Download implements updater.Provider.
func (f *Feed) Download(ctx context.Context, rel *updater.Release, dst io.Writer, onProgress func(int64, int64)) error {
	if rel == nil || rel.Metadata == nil {
		return errors.New("update: release missing metadata")
	}
	target, ok := rel.Metadata[artifactURLMetadataKey].(string)
	if !ok || target == "" {
		return errors.New("update: release metadata missing artifact URL")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("update: build download request: %w", err)
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("User-Agent", "Go2Drive-Updater")

	resp, err := f.client.Do(req)
	if err != nil {
		return fmt.Errorf("update: download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("update: download failed: HTTP %d", resp.StatusCode)
	}

	total := rel.Artifact.Size
	if total == 0 && resp.ContentLength > 0 {
		total = resp.ContentLength
	}
	written := int64(0)
	buf := make([]byte, 64*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return fmt.Errorf("update: write artifact: %w", writeErr)
			}
			written += int64(n)
			if onProgress != nil {
				onProgress(written, total)
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("update: read artifact: %w", readErr)
		}
	}
}

func (f *Feed) fetchManifest(ctx context.Context) (body []byte, finalURL *url.URL, notFound bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.manifestURL, nil)
	if err != nil {
		return nil, nil, false, fmt.Errorf("update: build manifest request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Go2Drive-Updater")

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, nil, false, fmt.Errorf("update: fetch manifest: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode == http.StatusNoContent, resp.StatusCode == http.StatusNotFound:
		return nil, nil, true, nil
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return nil, nil, false, fmt.Errorf("update: manifest request failed: HTTP %d", resp.StatusCode)
	}

	body, err = readLimited(resp.Body, maxManifestBytes)
	if err != nil {
		return nil, nil, false, fmt.Errorf("update: read manifest: %w", err)
	}
	if resp.Request != nil {
		finalURL = resp.Request.URL
	}
	return body, finalURL, false, nil
}

func (f *Feed) fetchSignature(ctx context.Context) ([]byte, error) {
	sigURL, err := signatureURL(f.manifestURL)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sigURL, nil)
	if err != nil {
		return nil, fmt.Errorf("update: build signature request: %w", err)
	}
	req.Header.Set("Accept", "text/plain, application/octet-stream")
	req.Header.Set("User-Agent", "Go2Drive-Updater")

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("update: fetch manifest signature: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("update: manifest signature request failed: HTTP %d", resp.StatusCode)
	}

	raw, err := readLimited(resp.Body, maxSignatureBytes)
	if err != nil {
		return nil, fmt.Errorf("update: read manifest signature: %w", err)
	}
	signature := decodeB64(strings.TrimSpace(string(raw)))
	if signature == nil {
		return nil, errors.New("update: manifest signature is not valid base64")
	}
	if len(signature) != ed25519.SignatureSize {
		return nil, fmt.Errorf("update: manifest signature has length %d, want %d", len(signature), ed25519.SignatureSize)
	}
	return signature, nil
}

func signatureURL(manifestURL string) (string, error) {
	u, err := url.Parse(manifestURL)
	if err != nil {
		return "", fmt.Errorf("update: invalid manifest URL: %w", err)
	}
	u.Path += ".sig"
	return u.String(), nil
}

func readLimited(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("response exceeds %d bytes", max)
	}
	return data, nil
}

func parsePublishedAt(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}
	}
	return t
}

func pickArtifact(arts []manifestArtifact, platform, arch string) (*manifestArtifact, bool) {
	wantPlat := strings.ToLower(platform)
	wantArch := strings.ToLower(arch)
	for i := range arts {
		a := &arts[i]
		if a.Platform != "" && !platformMatches(a.Platform, wantPlat) {
			continue
		}
		if a.Arch != "" && !archMatches(a.Arch, wantArch) {
			continue
		}
		return a, true
	}
	return nil, false
}

func platformMatches(published, want string) bool {
	p := strings.ToLower(published)
	if p == want {
		return true
	}
	switch want {
	case "darwin":
		return p == "macos" || p == "mac" || p == "osx"
	case "windows":
		return p == "win" || p == "win32" || p == "win64"
	}
	return false
}

func archMatches(published, want string) bool {
	p := strings.ToLower(published)
	if p == want {
		return true
	}
	switch want {
	case "amd64":
		return p == "x86_64" || p == "x64"
	case "arm64":
		return p == "aarch64"
	case "386":
		return p == "i386" || p == "x86" || p == "ia32"
	}
	return false
}

func resolveArtifactURL(base *url.URL, ref string) (string, error) {
	r, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	resolved := base.ResolveReference(r)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return "", fmt.Errorf("unsupported scheme %q", resolved.Scheme)
	}
	return resolved.String(), nil
}

func decodeB64(s string) []byte {
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b
	}
	return nil
}

func filenameFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err == nil {
		path := u.Path
		if i := strings.LastIndex(path, "/"); i >= 0 && i+1 < len(path) {
			return path[i+1:]
		}
		if path != "" {
			return path
		}
	}
	if i := strings.LastIndex(raw, "/"); i >= 0 && i+1 < len(raw) {
		return raw[i+1:]
	}
	return raw
}

func filetypeFromFilename(name string) string {
	if i := strings.LastIndex(name, "."); i >= 0 {
		return strings.ToLower(name[i+1:])
	}
	return ""
}
