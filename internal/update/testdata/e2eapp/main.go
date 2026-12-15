// Command e2eapp is a minimal updater harness used by the local E2E test.
// Version, feed URL and public key are injected at build time with -ldflags -X.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"

	"go2drive/internal/update"
)

var (
	version      = "0.1.0"
	feedURL      = ""
	publicKeyB64 = ""
)

type testHost struct{}

func (testHost) Emit(string, ...any) bool                              { return true }
func (testHost) OnEvent(string, func(any)) func()                      { return func() {} }
func (testHost) OpenWindow(updater.WindowOptions) updater.WindowHandle { return nil }
func (testHost) Quit()                                                 { os.Exit(0) }

func main() {
	// Must be the very first operation: the helper re-executes this binary.
	updater.HandleHelperMode()

	resultPath := os.Getenv("GO2DRIVE_E2E_RESULT")
	expect := os.Getenv("GO2DRIVE_E2E_EXPECT")
	writeResult := func(text string) {
		if resultPath != "" {
			_ = os.WriteFile(resultPath, []byte(text), 0o600)
		}
	}
	fail := func(format string, args ...any) {
		writeResult("error:" + fmt.Sprintf(format, args...))
		os.Exit(1)
	}

	if expect != "" && version == expect {
		writeResult("ok:" + version)
		return
	}

	pubKey, err := base64.StdEncoding.DecodeString(publicKeyB64)
	if err != nil || len(pubKey) != ed25519.PublicKeySize {
		fail("pubkey:%v", err)
	}
	feed, err := update.NewFeed(feedURL, ed25519.PublicKey(pubKey))
	if err != nil {
		fail("feed:%v", err)
	}
	u := updater.New(testHost{})
	if err := u.Init(updater.Config{
		CurrentVersion: version,
		Providers:      []updater.Provider{feed},
		Window:         updater.WindowNone,
	}); err != nil {
		fail("init:%v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rel, err := u.Check(ctx)
	if err != nil {
		fail("check:%v", err)
	}
	if rel == nil {
		writeResult("uptodate:" + version)
		return
	}
	if err := u.DownloadAndInstall(ctx); err != nil {
		if errors.Is(err, updater.ErrNoPendingRelease) {
			fail("pending:%v", err)
		}
		fail("download:%v", err)
	}
	if err := u.Restart(ctx); err != nil {
		fail("restart:%v|staged=%s", err, u.DownloadedPath())
	}
}
