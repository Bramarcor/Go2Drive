package release

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultRepo is the public GitHub repository used in manifest URLs.
	DefaultRepo = "Bramarcor/Go2Drive"
	// DefaultTargetFilename is the filename the updater gives the staged exe.
	DefaultTargetFilename = "go2drive.exe"
	// DefaultChannel is the release channel written to manifests.
	DefaultChannel = "stable"
	// ManifestSchemaVersion is the protocol version understood by the app.
	ManifestSchemaVersion = 1
)

// ManifestOptions configures creation of stable.json / stable.json.sig /
// SHA256SUMS.txt for one release.
type ManifestOptions struct {
	Version        string
	Tag            string
	Repo           string
	AssetName      string
	TargetFilename string
	ExePath        string
	NotesPath      string
	PublishedAt    time.Time
}

// Manifest is the signed update manifest consumed by internal/update.Feed.
type Manifest struct {
	SchemaVersion int                `json:"schemaVersion"`
	Version       string             `json:"version"`
	Channel       string             `json:"channel"`
	Name          string             `json:"name"`
	Notes         string             `json:"notes"`
	PublishedAt   string             `json:"publishedAt"`
	Artifacts     []ManifestArtifact `json:"artifacts"`
}

// ManifestArtifact describes the Windows amd64 executable in a manifest.
type ManifestArtifact struct {
	Platform   string `json:"platform"`
	Arch       string `json:"arch"`
	URL        string `json:"url"`
	Filename   string `json:"filename"`
	Size       int64  `json:"size"`
	DigestAlgo string `json:"digestAlgo"`
	Digest     string `json:"digest"`
}

// GeneratedAssets is the in-memory result of building release assets.
type GeneratedAssets struct {
	AssetName    string
	Manifest     []byte
	SignatureB64 []byte
	SHA256Hex    string
	SHA256Base64 string
	Size         int64
	DownloadURL  string
}

// ParsePrivateKeySeed decodes a base64 Ed25519 seed (32 bytes), the format
// stored in UPDATER_ED25519_KEY.
func ParsePrivateKeySeed(encoded string) (ed25519.PrivateKey, error) {
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" {
		return nil, errors.New("release: empty Ed25519 private key seed")
	}
	raw, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, fmt.Errorf("release: decode Ed25519 private key seed: %w", err)
	}
	if len(raw) != ed25519.SeedSize {
		return nil, fmt.Errorf("release: Ed25519 private key seed has length %d, want %d", len(raw), ed25519.SeedSize)
	}
	return ed25519.NewKeyFromSeed(raw), nil
}

// BuildReleaseAssets hashes exePath, builds stable.json, verifies that the
// private key corresponds to expectedPublic and produces the detached Ed25519
// signature over the exact manifest bytes.
func BuildReleaseAssets(opts ManifestOptions, privateKey ed25519.PrivateKey, expectedPublic ed25519.PublicKey) (*GeneratedAssets, error) {
	opts.Version = strings.TrimSpace(opts.Version)
	if err := ValidateVersion(opts.Version); err != nil {
		return nil, err
	}
	if opts.Tag == "" {
		opts.Tag = "v" + opts.Version
	}
	if opts.Tag != "v"+opts.Version {
		return nil, fmt.Errorf("release: tag %q does not match version %q (want %q)", opts.Tag, opts.Version, "v"+opts.Version)
	}
	if opts.Repo == "" {
		opts.Repo = DefaultRepo
	}
	opts.Repo = strings.Trim(opts.Repo, "/")
	if strings.Count(opts.Repo, "/") != 1 {
		return nil, fmt.Errorf("release: repository %q must have the form owner/repo", opts.Repo)
	}
	if opts.TargetFilename == "" {
		opts.TargetFilename = DefaultTargetFilename
	}
	if opts.AssetName == "" && opts.ExePath != "" {
		opts.AssetName = filepath.Base(opts.ExePath)
	}
	if opts.AssetName == "" || strings.ContainsAny(opts.AssetName, `/\`) {
		return nil, fmt.Errorf("release: invalid asset name %q", opts.AssetName)
	}
	if opts.ExePath == "" {
		return nil, errors.New("release: executable path is required")
	}
	if opts.NotesPath == "" {
		return nil, errors.New("release: notes file is required")
	}
	if len(privateKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("release: private key has length %d, want %d", len(privateKey), ed25519.PrivateKeySize)
	}
	if len(expectedPublic) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("release: public key has length %d, want %d", len(expectedPublic), ed25519.PublicKeySize)
	}
	if !bytes.Equal(privateKey.Public().(ed25519.PublicKey), expectedPublic) {
		return nil, errors.New("release: UPDATER_ED25519_KEY does not match the public key embedded in internal/update/pubkey.go")
	}

	notesRaw, err := os.ReadFile(opts.NotesPath)
	if err != nil {
		return nil, fmt.Errorf("release: read notes: %w", err)
	}
	notes := strings.TrimSpace(strings.ReplaceAll(string(notesRaw), "\r\n", "\n"))
	if notes == "" {
		return nil, fmt.Errorf("release: notes file %s is empty", opts.NotesPath)
	}

	exe, err := os.Open(opts.ExePath)
	if err != nil {
		return nil, fmt.Errorf("release: open executable: %w", err)
	}
	defer func() { _ = exe.Close() }()
	info, err := exe.Stat()
	if err != nil {
		return nil, fmt.Errorf("release: stat executable: %w", err)
	}
	if info.IsDir() || info.Size() <= 0 {
		return nil, fmt.Errorf("release: %s is not a non-empty file", opts.ExePath)
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, exe); err != nil {
		return nil, fmt.Errorf("release: hash executable: %w", err)
	}
	digest := hasher.Sum(nil)

	downloadURL := fmt.Sprintf(
		"https://github.com/%s/releases/download/%s/%s",
		opts.Repo,
		url.PathEscape(opts.Tag),
		url.PathEscape(opts.AssetName),
	)
	publishedAt := opts.PublishedAt
	if publishedAt.IsZero() {
		publishedAt = time.Now().UTC()
	}

	manifest := Manifest{
		SchemaVersion: ManifestSchemaVersion,
		Version:       opts.Version,
		Channel:       DefaultChannel,
		Name:          "Go2Drive " + opts.Version,
		Notes:         notes,
		PublishedAt:   publishedAt.UTC().Format(time.RFC3339),
		Artifacts: []ManifestArtifact{{
			Platform:   "windows",
			Arch:       "amd64",
			URL:        downloadURL,
			Filename:   opts.TargetFilename,
			Size:       info.Size(),
			DigestAlgo: "sha256",
			Digest:     base64.StdEncoding.EncodeToString(digest),
		}},
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("release: marshal manifest: %w", err)
	}
	manifestBytes = append(manifestBytes, '\n')

	signature := ed25519.Sign(privateKey, manifestBytes)
	return &GeneratedAssets{
		AssetName:    opts.AssetName,
		Manifest:     manifestBytes,
		SignatureB64: []byte(base64.StdEncoding.EncodeToString(signature)),
		SHA256Hex:    hex.EncodeToString(digest),
		SHA256Base64: base64.StdEncoding.EncodeToString(digest),
		Size:         info.Size(),
		DownloadURL:  downloadURL,
	}, nil
}

// WriteReleaseAssets writes stable.json, stable.json.sig and SHA256SUMS.txt
// into outDir.
func WriteReleaseAssets(outDir string, assets *GeneratedAssets) error {
	if assets == nil {
		return errors.New("release: nil assets")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("release: create output dir: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "stable.json"), assets.Manifest, 0o644); err != nil {
		return fmt.Errorf("release: write stable.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "stable.json.sig"), assets.SignatureB64, 0o644); err != nil {
		return fmt.Errorf("release: write stable.json.sig: %w", err)
	}
	sums := []byte(fmt.Sprintf("%s  %s\n", assets.SHA256Hex, assets.AssetName))
	if err := os.WriteFile(filepath.Join(outDir, "SHA256SUMS.txt"), sums, 0o644); err != nil {
		return fmt.Errorf("release: write SHA256SUMS.txt: %w", err)
	}
	return nil
}
