package release

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParsePrivateKeySeed(t *testing.T) {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	key, err := ParsePrivateKeySeed(base64.StdEncoding.EncodeToString(seed))
	if err != nil {
		t.Fatalf("ParsePrivateKeySeed: %v", err)
	}
	want := ed25519.NewKeyFromSeed(seed)
	if !bytes.Equal(key, want) {
		t.Fatal("decoded private key differs from NewKeyFromSeed")
	}
	if _, err := ParsePrivateKeySeed(""); err == nil {
		t.Fatal("expected error for empty seed")
	}
	if _, err := ParsePrivateKeySeed(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("expected error for wrong seed length")
	}
}

func TestBuildAndWriteReleaseAssets(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if _, err := ParsePrivateKeySeed(base64.StdEncoding.EncodeToString(priv.Seed())); err != nil {
		t.Fatalf("ParsePrivateKeySeed: %v", err)
	}

	dir := t.TempDir()
	exePath := filepath.Join(dir, "go2drive-windows-amd64.exe")
	exeContent := []byte("fake windows executable payload")
	if err := os.WriteFile(exePath, exeContent, 0o644); err != nil {
		t.Fatalf("write exe: %v", err)
	}
	notesPath := filepath.Join(dir, "v0.2.0.md")
	if err := os.WriteFile(notesPath, []byte("# Go2Drive v0.2.0\r\n\r\n- cambio principal\r\n"), 0o644); err != nil {
		t.Fatalf("write notes: %v", err)
	}
	publishedAt := time.Date(2026, 12, 15, 12, 30, 0, 0, time.UTC)

	assets, err := BuildReleaseAssets(ManifestOptions{
		Version:     "0.2.0",
		Tag:         "v0.2.0",
		Repo:        DefaultRepo,
		AssetName:   "go2drive-windows-amd64.exe",
		ExePath:     exePath,
		NotesPath:   notesPath,
		PublishedAt: publishedAt,
	}, priv, pub)
	if err != nil {
		t.Fatalf("BuildReleaseAssets: %v", err)
	}

	if assets.AssetName != "go2drive-windows-amd64.exe" {
		t.Fatalf("AssetName = %q", assets.AssetName)
	}
	sum := sha256.Sum256(exeContent)
	wantHex := hex.EncodeToString(sum[:])
	if assets.SHA256Hex != wantHex {
		t.Fatalf("SHA256Hex = %q, want %q", assets.SHA256Hex, wantHex)
	}
	if assets.Size != int64(len(exeContent)) {
		t.Fatalf("Size = %d, want %d", assets.Size, len(exeContent))
	}

	var m Manifest
	if err := json.Unmarshal(assets.Manifest, &m); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if m.SchemaVersion != 1 || m.Version != "0.2.0" || m.Channel != "stable" || m.Name != "Go2Drive 0.2.0" {
		t.Fatalf("unexpected manifest identity: %+v", m)
	}
	if m.PublishedAt != "2026-12-15T12:30:00Z" {
		t.Fatalf("PublishedAt = %q", m.PublishedAt)
	}
	if m.Notes != "# Go2Drive v0.2.0\n\n- cambio principal" {
		t.Fatalf("Notes = %q", m.Notes)
	}
	if len(m.Artifacts) != 1 {
		t.Fatalf("got %d artifacts, want 1", len(m.Artifacts))
	}
	art := m.Artifacts[0]
	wantURL := "https://github.com/Bramarcor/Go2Drive/releases/download/v0.2.0/go2drive-windows-amd64.exe"
	if art.URL != wantURL {
		t.Fatalf("artifact URL = %q, want %q", art.URL, wantURL)
	}
	if art.Filename != "go2drive.exe" || art.Platform != "windows" || art.Arch != "amd64" ||
		art.DigestAlgo != "sha256" || art.Size != int64(len(exeContent)) {
		t.Fatalf("unexpected artifact: %+v", art)
	}
	if art.Digest != base64.StdEncoding.EncodeToString(sum[:]) {
		t.Fatalf("artifact digest = %q", art.Digest)
	}

	sig, err := base64.StdEncoding.DecodeString(string(assets.SignatureB64))
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	if !ed25519.Verify(pub, assets.Manifest, sig) {
		t.Fatal("manifest signature does not verify")
	}

	outDir := filepath.Join(dir, "out")
	if err := WriteReleaseAssets(outDir, assets); err != nil {
		t.Fatalf("WriteReleaseAssets: %v", err)
	}
	gotManifest, err := os.ReadFile(filepath.Join(outDir, "stable.json"))
	if err != nil {
		t.Fatalf("read stable.json: %v", err)
	}
	if !bytes.Equal(gotManifest, assets.Manifest) {
		t.Fatal("stable.json differs from generated manifest bytes")
	}
	gotSig, err := os.ReadFile(filepath.Join(outDir, "stable.json.sig"))
	if err != nil {
		t.Fatalf("read stable.json.sig: %v", err)
	}
	if !bytes.Equal(gotSig, assets.SignatureB64) {
		t.Fatal("stable.json.sig differs from generated signature")
	}
	gotSums, err := os.ReadFile(filepath.Join(outDir, "SHA256SUMS.txt"))
	if err != nil {
		t.Fatalf("read SHA256SUMS.txt: %v", err)
	}
	wantSums := wantHex + "  go2drive-windows-amd64.exe\n"
	if string(gotSums) != wantSums {
		t.Fatalf("SHA256SUMS.txt = %q, want %q", string(gotSums), wantSums)
	}
}

func TestBuildReleaseAssetsRejectsWrongKeyAndInputs(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey other: %v", err)
	}
	dir := t.TempDir()
	exePath := filepath.Join(dir, "go2drive-windows-amd64.exe")
	if err := os.WriteFile(exePath, []byte("payload"), 0o644); err != nil {
		t.Fatalf("write exe: %v", err)
	}
	notesPath := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(notesPath, []byte("notas"), 0o644); err != nil {
		t.Fatalf("write notes: %v", err)
	}
	base := ManifestOptions{
		Version:   "0.2.0",
		ExePath:   exePath,
		NotesPath: notesPath,
	}

	if _, err := BuildReleaseAssets(base, priv, otherPub); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("expected key mismatch error, got %v", err)
	}
	tagMismatch := base
	tagMismatch.Tag = "v0.2.1"
	if _, err := BuildReleaseAssets(tagMismatch, priv, pub); err == nil {
		t.Fatal("expected tag mismatch error")
	}
	noNotes := base
	noNotes.NotesPath = filepath.Join(dir, "missing.md")
	if _, err := BuildReleaseAssets(noNotes, priv, pub); err == nil {
		t.Fatal("expected missing notes error")
	}
	emptyNotesPath := filepath.Join(dir, "empty.md")
	if err := os.WriteFile(emptyNotesPath, []byte("  \n"), 0o644); err != nil {
		t.Fatalf("write empty notes: %v", err)
	}
	emptyNotes := base
	emptyNotes.NotesPath = emptyNotesPath
	if _, err := BuildReleaseAssets(emptyNotes, priv, pub); err == nil {
		t.Fatal("expected empty notes error")
	}
	badVersion := base
	badVersion.Version = "v0.2.0"
	if _, err := BuildReleaseAssets(badVersion, priv, pub); err == nil {
		t.Fatal("expected invalid version error")
	}
	badRepo := base
	badRepo.Repo = "not-a-repo"
	if _, err := BuildReleaseAssets(badRepo, priv, pub); err == nil {
		t.Fatal("expected invalid repo error")
	}
}
