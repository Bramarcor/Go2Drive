package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
)

func testKeys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return pub, priv
}

func applyOverrides(dst map[string]any, overrides map[string]any) {
	for k, v := range overrides {
		if v == nil {
			delete(dst, k)
		} else {
			dst[k] = v
		}
	}
}

func testArtifact(digest []byte, size int, overrides map[string]any) map[string]any {
	a := map[string]any{
		"platform":   "windows",
		"arch":       "amd64",
		"url":        "go2drive-windows-amd64.exe",
		"filename":   "go2drive.exe",
		"size":       size,
		"digestAlgo": "sha256",
		"digest":     base64.StdEncoding.EncodeToString(digest),
	}
	applyOverrides(a, overrides)
	return a
}

func testManifest(version string, artifact map[string]any, overrides map[string]any) map[string]any {
	m := map[string]any{
		"schemaVersion": 1,
		"version":       version,
		"channel":       "stable",
		"name":          "Go2Drive " + version,
		"notes":         "### Cambios\n- prueba",
		"publishedAt":   "2026-12-01T12:00:00Z",
		"artifacts":     []any{artifact},
	}
	applyOverrides(m, overrides)
	return m
}

func signManifest(t *testing.T, priv ed25519.PrivateKey, m map[string]any) ([]byte, string) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	sig := ed25519.Sign(priv, raw)
	return raw, base64.StdEncoding.EncodeToString(sig)
}

func serveFeed(t *testing.T, manifest []byte, sigB64 string, artifact []byte) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/stable.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(manifest)
	})
	mux.HandleFunc("/stable.json.sig", func(w http.ResponseWriter, r *http.Request) {
		if sigB64 == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(sigB64))
	})
	mux.HandleFunc("/go2drive-windows-amd64.exe", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(artifact)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func checkReq(current string) updater.CheckRequest {
	return updater.CheckRequest{CurrentVersion: current, Platform: "windows", Arch: "amd64"}
}

func TestFeedCheckAndDownload(t *testing.T) {
	pub, priv := testKeys(t)
	artifact := []byte("new release payload")
	digest := sha256.Sum256(artifact)
	m := testManifest("0.2.0", testArtifact(digest[:], len(artifact), nil), nil)
	raw, sig := signManifest(t, priv, m)
	ts := serveFeed(t, raw, sig, artifact)

	f, err := NewFeed(ts.URL+"/stable.json", pub)
	if err != nil {
		t.Fatalf("NewFeed: %v", err)
	}
	if f.Name() != "go2drive-feed" {
		t.Fatalf("Name() = %q", f.Name())
	}

	rel, err := f.Check(context.Background(), checkReq("0.1.0"))
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if rel == nil {
		t.Fatal("expected release, got nil")
	}
	if rel.Version != "0.2.0" || rel.Channel != "stable" || rel.Name != "Go2Drive 0.2.0" {
		t.Fatalf("unexpected release identity: %+v", rel)
	}
	if rel.Notes != "### Cambios\n- prueba" {
		t.Fatalf("unexpected notes: %q", rel.Notes)
	}
	if !rel.PublishedAt.Equal(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected PublishedAt: %v", rel.PublishedAt)
	}
	if rel.Artifact.Filename != "go2drive.exe" || rel.Artifact.Filetype != "exe" ||
		rel.Artifact.Size != int64(len(artifact)) || rel.Artifact.Platform != "windows" || rel.Artifact.Arch != "amd64" {
		t.Fatalf("unexpected artifact: %+v", rel.Artifact)
	}
	wantURL := ts.URL + "/go2drive-windows-amd64.exe"
	if got := rel.Metadata[artifactURLMetadataKey]; got != wantURL {
		t.Fatalf("artifact URL metadata = %v, want %q", got, wantURL)
	}
	if rel.Verification == nil || rel.Verification.DigestAlgo != "sha256" {
		t.Fatalf("unexpected verification: %+v", rel.Verification)
	}
	if !bytes.Equal(rel.Verification.Digest, digest[:]) {
		t.Fatalf("digest mismatch: got %x, want %x", rel.Verification.Digest, digest)
	}
	if len(rel.Verification.Signature) != 0 {
		t.Fatal("expected no artifact signature in Verification")
	}

	var buf bytes.Buffer
	var calls int
	var lastWritten, lastTotal int64
	err = f.Download(context.Background(), rel, &buf, func(written, total int64) {
		calls++
		lastWritten = written
		lastTotal = total
	})
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if !bytes.Equal(buf.Bytes(), artifact) {
		t.Fatalf("downloaded bytes mismatch: %q", buf.String())
	}
	if calls == 0 || lastWritten != int64(len(artifact)) || lastTotal != int64(len(artifact)) {
		t.Fatalf("unexpected progress: calls=%d written=%d total=%d", calls, lastWritten, lastTotal)
	}
}

func TestFeedRejectsInvalidSignature(t *testing.T) {
	pub, priv := testKeys(t)
	artifact := []byte("payload")
	digest := sha256.Sum256(artifact)
	m := testManifest("0.2.0", testArtifact(digest[:], len(artifact), nil), nil)
	raw, sig := signManifest(t, priv, m)

	t.Run("tampered manifest", func(t *testing.T) {
		tampered := bytes.Replace(raw, []byte(`"0.2.0"`), []byte(`"0.2.1"`), 1)
		ts := serveFeed(t, tampered, sig, artifact)
		f, err := NewFeed(ts.URL+"/stable.json", pub)
		if err != nil {
			t.Fatalf("NewFeed: %v", err)
		}
		if _, err := f.Check(context.Background(), checkReq("0.1.0")); err == nil {
			t.Fatal("expected signature error for tampered manifest")
		}
	})

	t.Run("wrong key", func(t *testing.T) {
		otherPub, _ := testKeys(t)
		ts := serveFeed(t, raw, sig, artifact)
		f, err := NewFeed(ts.URL+"/stable.json", otherPub)
		if err != nil {
			t.Fatalf("NewFeed: %v", err)
		}
		if _, err := f.Check(context.Background(), checkReq("0.1.0")); err == nil {
			t.Fatal("expected signature error for wrong key")
		}
	})

	t.Run("empty signature", func(t *testing.T) {
		ts := serveFeed(t, raw, base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)), artifact)
		f, err := NewFeed(ts.URL+"/stable.json", pub)
		if err != nil {
			t.Fatalf("NewFeed: %v", err)
		}
		if _, err := f.Check(context.Background(), checkReq("0.1.0")); err == nil {
			t.Fatal("expected signature error for zero signature")
		}
	})

	t.Run("missing signature file", func(t *testing.T) {
		ts := serveFeed(t, raw, "", artifact)
		f, err := NewFeed(ts.URL+"/stable.json", pub)
		if err != nil {
			t.Fatalf("NewFeed: %v", err)
		}
		if _, err := f.Check(context.Background(), checkReq("0.1.0")); err == nil {
			t.Fatal("expected error when stable.json.sig is missing")
		}
	})

	t.Run("malformed signature file", func(t *testing.T) {
		ts := serveFeed(t, raw, "%%%not-base64", artifact)
		f, err := NewFeed(ts.URL+"/stable.json", pub)
		if err != nil {
			t.Fatalf("NewFeed: %v", err)
		}
		if _, err := f.Check(context.Background(), checkReq("0.1.0")); err == nil {
			t.Fatal("expected error for malformed signature base64")
		}
	})
}

func TestFeedNoUpdateCases(t *testing.T) {
	pub, priv := testKeys(t)
	artifact := []byte("payload")
	digest := sha256.Sum256(artifact)
	m := testManifest("0.2.0", testArtifact(digest[:], len(artifact), nil), nil)
	raw, sig := signManifest(t, priv, m)
	ts := serveFeed(t, raw, sig, artifact)

	tests := []struct {
		name    string
		current string
		channel string
	}{
		{name: "same version", current: "0.2.0"},
		{name: "downgrade", current: "0.3.0"},
		{name: "channel mismatch", current: "0.1.0", channel: "beta"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, err := NewFeed(ts.URL+"/stable.json", pub)
			if err != nil {
				t.Fatalf("NewFeed: %v", err)
			}
			if tc.channel != "" {
				f.WithChannel(tc.channel)
			}
			rel, err := f.Check(context.Background(), checkReq(tc.current))
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if rel != nil {
				t.Fatalf("expected no update, got %+v", rel)
			}
		})
	}
}

func TestFeedPlatformMismatchAndAliases(t *testing.T) {
	pub, priv := testKeys(t)
	artifact := []byte("payload")
	digest := sha256.Sum256(artifact)

	t.Run("mismatch", func(t *testing.T) {
		m := testManifest("0.2.0", testArtifact(digest[:], len(artifact), map[string]any{"arch": "arm64"}), nil)
		raw, sig := signManifest(t, priv, m)
		ts := serveFeed(t, raw, sig, artifact)
		f, err := NewFeed(ts.URL+"/stable.json", pub)
		if err != nil {
			t.Fatalf("NewFeed: %v", err)
		}
		if _, err := f.Check(context.Background(), checkReq("0.1.0")); err == nil {
			t.Fatal("expected error when no artifact matches windows/amd64")
		}
	})

	t.Run("aliases match", func(t *testing.T) {
		m := testManifest("0.2.0", testArtifact(digest[:], len(artifact), map[string]any{
			"platform": "win64",
			"arch":     "x64",
		}), nil)
		raw, sig := signManifest(t, priv, m)
		ts := serveFeed(t, raw, sig, artifact)
		f, err := NewFeed(ts.URL+"/stable.json", pub)
		if err != nil {
			t.Fatalf("NewFeed: %v", err)
		}
		rel, err := f.Check(context.Background(), checkReq("0.1.0"))
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		if rel == nil {
			t.Fatal("expected release with platform aliases")
		}
	})
}

func TestFeedResolvesRelativeURLAgainstFinalURL(t *testing.T) {
	pub, priv := testKeys(t)
	artifact := []byte("payload")
	digest := sha256.Sum256(artifact)
	m := testManifest("0.2.0", testArtifact(digest[:], len(artifact), nil), nil)
	raw, sig := signManifest(t, priv, m)

	mux := http.NewServeMux()
	mux.HandleFunc("/latest/stable.json", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/download/v0.2.0/stable.json", http.StatusFound)
	})
	mux.HandleFunc("/latest/stable.json.sig", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(sig))
	})
	mux.HandleFunc("/releases/download/v0.2.0/stable.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(raw)
	})
	mux.HandleFunc("/releases/download/v0.2.0/go2drive-windows-amd64.exe", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(artifact)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	f, err := NewFeed(ts.URL+"/latest/stable.json", pub)
	if err != nil {
		t.Fatalf("NewFeed: %v", err)
	}
	rel, err := f.Check(context.Background(), checkReq("0.1.0"))
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if rel == nil {
		t.Fatal("expected release after redirect")
	}
	wantURL := ts.URL + "/releases/download/v0.2.0/go2drive-windows-amd64.exe"
	if got := rel.Metadata[artifactURLMetadataKey]; got != wantURL {
		t.Fatalf("artifact URL = %v, want %q", got, wantURL)
	}
}

func TestFeedManifestHTTPStatus(t *testing.T) {
	pub, _ := testKeys(t)

	t.Run("not found means no update", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/stable.json", func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		})
		ts := httptest.NewServer(mux)
		t.Cleanup(ts.Close)
		f, err := NewFeed(ts.URL+"/stable.json", pub)
		if err != nil {
			t.Fatalf("NewFeed: %v", err)
		}
		rel, err := f.Check(context.Background(), checkReq("0.1.0"))
		if err != nil || rel != nil {
			t.Fatalf("Check = (%+v, %v), want (nil, nil)", rel, err)
		}
	})

	t.Run("server error", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/stable.json", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		})
		ts := httptest.NewServer(mux)
		t.Cleanup(ts.Close)
		f, err := NewFeed(ts.URL+"/stable.json", pub)
		if err != nil {
			t.Fatalf("NewFeed: %v", err)
		}
		if _, err := f.Check(context.Background(), checkReq("0.1.0")); err == nil {
			t.Fatal("expected error on HTTP 500")
		}
	})
}

func TestFeedRejectsInvalidManifests(t *testing.T) {
	pub, priv := testKeys(t)
	artifact := []byte("payload")
	digest := sha256.Sum256(artifact)

	tests := []struct {
		name      string
		overrides map[string]any
		artOver   map[string]any
		wantSub   string
	}{
		{name: "schema version", overrides: map[string]any{"schemaVersion": 2}, wantSub: "schemaVersion"},
		{name: "missing version", overrides: map[string]any{"version": nil}, wantSub: "missing version"},
		{name: "invalid version", overrides: map[string]any{"version": "not-semver"}, wantSub: "compare versions"},
		{name: "missing url", artOver: map[string]any{"url": nil}, wantSub: "no url"},
		{name: "missing digest", artOver: map[string]any{"digest": nil}, wantSub: "no digest"},
		{name: "bad digest base64", artOver: map[string]any{"digest": "%%%not-base64"}, wantSub: "base64"},
		{name: "wrong digest length", artOver: map[string]any{"digest": base64.StdEncoding.EncodeToString(make([]byte, 16))}, wantSub: "length"},
		{name: "unsupported digest algo", artOver: map[string]any{"digestAlgo": "md5"}, wantSub: "digest algorithm"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			art := testArtifact(digest[:], len(artifact), tc.artOver)
			m := testManifest("0.2.0", art, tc.overrides)
			raw, sig := signManifest(t, priv, m)
			ts := serveFeed(t, raw, sig, artifact)
			f, err := NewFeed(ts.URL+"/stable.json", pub)
			if err != nil {
				t.Fatalf("NewFeed: %v", err)
			}
			_, err = f.Check(context.Background(), checkReq("0.1.0"))
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error %q does not contain %q", err, tc.wantSub)
			}
		})
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func TestFeedDownloadErrors(t *testing.T) {
	pub, priv := testKeys(t)
	artifact := []byte("payload")
	digest := sha256.Sum256(artifact)
	m := testManifest("0.2.0", testArtifact(digest[:], len(artifact), nil), nil)
	raw, sig := signManifest(t, priv, m)
	ts := serveFeed(t, raw, sig, artifact)
	f, err := NewFeed(ts.URL+"/stable.json", pub)
	if err != nil {
		t.Fatalf("NewFeed: %v", err)
	}
	rel, err := f.Check(context.Background(), checkReq("0.1.0"))
	if err != nil {
		t.Fatalf("Check: %v", err)
	}

	if err := f.Download(context.Background(), nil, &bytes.Buffer{}, func(int64, int64) {}); err == nil {
		t.Fatal("expected error for nil release")
	}
	badMeta := &updater.Release{}
	if err := f.Download(context.Background(), badMeta, &bytes.Buffer{}, func(int64, int64) {}); err == nil {
		t.Fatal("expected error for missing metadata")
	}
	badURL := &updater.Release{Metadata: map[string]any{artifactURLMetadataKey: ts.URL + "/missing.exe"}}
	if err := f.Download(context.Background(), badURL, &bytes.Buffer{}, func(int64, int64) {}); err == nil {
		t.Fatal("expected error for HTTP 404 artifact")
	}
	if err := f.Download(context.Background(), rel, failingWriter{}, func(int64, int64) {}); err == nil {
		t.Fatal("expected error when destination write fails")
	}
}

func TestNewFeedValidation(t *testing.T) {
	pub, _ := testKeys(t)
	if _, err := NewFeed("", pub); err == nil {
		t.Fatal("expected error for empty URL")
	}
	if _, err := NewFeed("ftp://example.com/stable.json", pub); err == nil {
		t.Fatal("expected error for unsupported scheme")
	}
	if _, err := NewFeed("https://example.com/stable.json", []byte("short")); err == nil {
		t.Fatal("expected error for invalid public key length")
	}
	f, err := NewFeed("https://example.com/stable.json", pub)
	if err != nil {
		t.Fatalf("NewFeed: %v", err)
	}
	f.WithChannel("")
	if f.channel != DefaultChannel {
		t.Fatalf("empty WithChannel changed channel to %q", f.channel)
	}
	f.WithChannel("beta")
	if f.channel != "beta" {
		t.Fatalf("WithChannel(beta) channel = %q", f.channel)
	}
}
