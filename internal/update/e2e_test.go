//go:build windows && e2e

package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type e2eFeed struct {
	mu       sync.Mutex
	manifest []byte
	sig      []byte
	artifact []byte
}

type e2eManifest struct {
	SchemaVersion int           `json:"schemaVersion"`
	Version       string        `json:"version"`
	Channel       string        `json:"channel"`
	Name          string        `json:"name"`
	Notes         string        `json:"notes"`
	PublishedAt   string        `json:"publishedAt"`
	Artifacts     []e2eArtifact `json:"artifacts"`
}

type e2eArtifact struct {
	Platform   string `json:"platform"`
	Arch       string `json:"arch"`
	URL        string `json:"url"`
	Filename   string `json:"filename"`
	Size       int64  `json:"size"`
	DigestAlgo string `json:"digestAlgo"`
	Digest     string `json:"digest"`
}

func TestE2ELocalUpdaterSwap(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("repo root: %v", err)
	}
	buildDir := t.TempDir()

	// Test-only Ed25519 keypair (never the production key).
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	feedState := &e2eFeed{}
	mux := http.NewServeMux()
	mux.HandleFunc("/stable.json", func(w http.ResponseWriter, r *http.Request) {
		feedState.mu.Lock()
		body := append([]byte(nil), feedState.manifest...)
		feedState.mu.Unlock()
		_, _ = w.Write(body)
	})
	mux.HandleFunc("/stable.json.sig", func(w http.ResponseWriter, r *http.Request) {
		feedState.mu.Lock()
		body := append([]byte(nil), feedState.sig...)
		feedState.mu.Unlock()
		_, _ = w.Write(body)
	})
	mux.HandleFunc("/go2drive-e2e.exe", func(w http.ResponseWriter, r *http.Request) {
		feedState.mu.Lock()
		body := append([]byte(nil), feedState.artifact...)
		feedState.mu.Unlock()
		_, _ = w.Write(body)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	feedURL := server.URL + "/stable.json"

	oldExe := filepath.Join(buildDir, "old", "go2drive.exe")
	newExe := filepath.Join(buildDir, "new", "go2drive.exe")
	buildE2EApp(t, root, oldExe, "0.1.0", feedURL, pubB64)
	buildE2EApp(t, root, newExe, "0.2.0", feedURL, pubB64)

	newBytes, err := os.ReadFile(newExe)
	if err != nil {
		t.Fatalf("read new exe: %v", err)
	}
	oldBytes, err := os.ReadFile(oldExe)
	if err != nil {
		t.Fatalf("read old exe: %v", err)
	}
	newHash := sha256.Sum256(newBytes)
	oldHash := sha256.Sum256(oldBytes)

	setFeed := func(version string, artifact []byte, digest [32]byte, corruptSig bool) {
		m := e2eManifest{
			SchemaVersion: 1,
			Version:       version,
			Channel:       "stable",
			Name:          "Go2Drive " + version,
			Notes:         "local e2e release",
			PublishedAt:   "2026-12-15T12:00:00Z",
			Artifacts: []e2eArtifact{{
				Platform:   "windows",
				Arch:       "amd64",
				URL:        "go2drive-e2e.exe",
				Filename:   "go2drive.exe",
				Size:       int64(len(artifact)),
				DigestAlgo: "sha256",
				Digest:     base64.StdEncoding.EncodeToString(digest[:]),
			}},
		}
		manifest, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("marshal manifest: %v", err)
		}
		sig := ed25519.Sign(priv, manifest)
		if corruptSig {
			sig[0] ^= 0xff
		}
		feedState.mu.Lock()
		feedState.manifest = manifest
		feedState.sig = []byte(base64.StdEncoding.EncodeToString(sig))
		feedState.artifact = append([]byte(nil), artifact...)
		feedState.mu.Unlock()
	}

	runCase := func(t *testing.T, expect string, timeout time.Duration) (string, int) {
		t.Helper()
		installDir := t.TempDir()
		target := filepath.Join(installDir, "go2drive.exe")
		if err := os.WriteFile(target, oldBytes, 0o755); err != nil {
			t.Fatalf("stage old exe: %v", err)
		}
		resultPath := filepath.Join(t.TempDir(), "result.txt")
		cmd := exec.Command(target)
		cmd.Env = append(os.Environ(),
			"GO2DRIVE_E2E_EXPECT="+expect,
			"GO2DRIVE_E2E_RESULT="+resultPath,
		)
		runErr := cmd.Run()
		code := 0
		if runErr != nil {
			if ee, ok := runErr.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				code = -1
			}
		}
		readResult := func() string {
			data, readErr := os.ReadFile(resultPath)
			if readErr != nil {
				return ""
			}
			return string(data)
		}
		result := ""
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			if data := readResult(); len(data) > 0 {
				result = data
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if result == "" {
			t.Fatalf("timed out waiting for result file %s (exit code %d)", resultPath, code)
		}

		// Some CI/agent terminals run commands inside a Windows Job that does
		// not allow CREATE_BREAKAWAY_FROM_JOB, so Restart cannot spawn its
		// detached helper from there. The download was still verified and
		// staged; drive the real helper mode directly to validate the swap and
		// relaunch end-to-end.
		if strings.HasPrefix(result, "error:restart:") &&
			strings.Contains(result, "staged=") &&
			strings.Contains(result, "break away") &&
			expect != "" {
			idx := strings.LastIndex(result, "staged=")
			staged := strings.TrimSpace(result[idx+len("staged="):])
			if staged == "" {
				t.Fatalf("restart failed without staged path: %q", result)
			}
			_ = os.Remove(resultPath)
			helper := exec.Command(target)
			helper.Env = append(os.Environ(),
				"WAILS_UPDATER_HELPER=1",
				"WAILS_UPDATER_HELPER_TARGET="+target,
				"WAILS_UPDATER_HELPER_NEW="+staged,
				"WAILS_UPDATER_HELPER_PID=0",
				"GO2DRIVE_E2E_EXPECT="+expect,
				"GO2DRIVE_E2E_RESULT="+resultPath,
			)
			if out, err := helper.CombinedOutput(); err != nil {
				t.Fatalf("direct helper mode failed: %v\n%s", err, out)
			}
			deadline = time.Now().Add(timeout)
			for time.Now().Before(deadline) {
				if data := readResult(); len(data) > 0 {
					return data, code
				}
				time.Sleep(50 * time.Millisecond)
			}
			t.Fatalf("timed out waiting for relaunched app result in %s", resultPath)
		}
		return result, code
	}

	t.Run("happy path swap and relaunch", func(t *testing.T) {
		setFeed("0.2.0", newBytes, newHash, false)
		result, _ := runCase(t, "0.2.0", 45*time.Second)
		if !strings.HasPrefix(result, "ok:0.2.0") {
			t.Fatalf("unexpected result: %q", result)
		}
	})

	t.Run("invalid manifest signature keeps old binary", func(t *testing.T) {
		setFeed("0.2.0", newBytes, newHash, true)
		installDir := t.TempDir()
		target := filepath.Join(installDir, "go2drive.exe")
		if err := os.WriteFile(target, oldBytes, 0o755); err != nil {
			t.Fatalf("stage old exe: %v", err)
		}
		resultPath := filepath.Join(t.TempDir(), "result.txt")
		cmd := exec.Command(target)
		cmd.Env = append(os.Environ(),
			"GO2DRIVE_E2E_EXPECT=0.2.0",
			"GO2DRIVE_E2E_RESULT="+resultPath,
		)
		runErr := cmd.Run()
		if runErr == nil {
			t.Fatal("expected non-zero exit for invalid signature")
		}
		data, err := os.ReadFile(resultPath)
		if err != nil {
			t.Fatalf("read result: %v", err)
		}
		if !strings.Contains(string(data), "error:check:") || !strings.Contains(string(data), "signature") {
			t.Fatalf("unexpected result: %q", string(data))
		}
		after, err := os.ReadFile(target)
		if err != nil {
			t.Fatalf("read target: %v", err)
		}
		if sha256.Sum256(after) != oldHash {
			t.Fatal("target binary changed after invalid signature")
		}
	})

	t.Run("corrupt digest rolls back and keeps old binary", func(t *testing.T) {
		badDigest := newHash
		badDigest[0] ^= 0xff
		setFeed("0.2.0", newBytes, badDigest, false)
		installDir := t.TempDir()
		target := filepath.Join(installDir, "go2drive.exe")
		if err := os.WriteFile(target, oldBytes, 0o755); err != nil {
			t.Fatalf("stage old exe: %v", err)
		}
		resultPath := filepath.Join(t.TempDir(), "result.txt")
		cmd := exec.Command(target)
		cmd.Env = append(os.Environ(),
			"GO2DRIVE_E2E_EXPECT=0.2.0",
			"GO2DRIVE_E2E_RESULT="+resultPath,
		)
		runErr := cmd.Run()
		if runErr == nil {
			t.Fatal("expected non-zero exit for corrupt digest")
		}
		data, err := os.ReadFile(resultPath)
		if err != nil {
			t.Fatalf("read result: %v", err)
		}
		if !strings.Contains(string(data), "error:download:") || !strings.Contains(string(data), "digest mismatch") {
			t.Fatalf("unexpected result: %q", string(data))
		}
		after, err := os.ReadFile(target)
		if err != nil {
			t.Fatalf("read target: %v", err)
		}
		if sha256.Sum256(after) != oldHash {
			t.Fatal("target binary changed after corrupt digest")
		}
		matches, _ := filepath.Glob(target + ".old.*")
		if len(matches) != 0 {
			t.Fatalf("swap should not have started, found %v", matches)
		}
	})
}

func buildE2EApp(t *testing.T, root, out, version, feedURL, pubB64 string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(out), err)
	}
	ldflags := fmt.Sprintf("-X main.version=%s -X main.feedURL=%s -X main.publicKeyB64=%s", version, feedURL, pubB64)
	cmd := exec.Command("go", "build", "-o", out, "-ldflags", ldflags, "./internal/update/testdata/e2eapp")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=windows", "GOARCH=amd64")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build e2e app %s: %v\n%s", version, err, output)
	}
}
