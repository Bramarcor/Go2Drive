package update

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
)

type fakeUpdater struct {
	mu        sync.Mutex
	state     updater.State
	skipped   string
	skipLog   []string
	checkFn   func(ctx context.Context) (*updater.Release, error)
	dlFn      func(ctx context.Context) error
	restartFn func(ctx context.Context) error
	checks    int
	restarts  int
	skips     int
}

func newFakeUpdater() *fakeUpdater {
	return &fakeUpdater{state: updater.StateIdle}
}

func (f *fakeUpdater) State() updater.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *fakeUpdater) setState(s updater.State) {
	f.mu.Lock()
	f.state = s
	f.mu.Unlock()
}

func (f *fakeUpdater) Check(ctx context.Context) (*updater.Release, error) {
	f.mu.Lock()
	f.checks++
	fn := f.checkFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func (f *fakeUpdater) DownloadAndInstall(ctx context.Context) error {
	f.mu.Lock()
	fn := f.dlFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil
}

func (f *fakeUpdater) Restart(ctx context.Context) error {
	f.mu.Lock()
	f.restarts++
	fn := f.restartFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil
}

func (f *fakeUpdater) SkipVersion(v string) {
	f.mu.Lock()
	f.skipped = v
	f.skippedSaveLog(v)
	f.mu.Unlock()
}

func (f *fakeUpdater) skippedSaveLog(v string) {
	f.skipLog = append(f.skipLog, v)
}

func (f *fakeUpdater) SkippedVersion() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.skipped
}

func (f *fakeUpdater) checkCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.checks
}

type fakeBus struct {
	mu        sync.Mutex
	listeners map[string][]func(any)
	emitted   []string
}

func newFakeBus() *fakeBus {
	return &fakeBus{listeners: map[string][]func(any){}}
}

func (b *fakeBus) subscribe(name string, cb func(any)) func() {
	b.mu.Lock()
	b.listeners[name] = append(b.listeners[name], cb)
	b.mu.Unlock()
	return func() {}
}

func (b *fakeBus) emit(name string, payload any) {
	b.mu.Lock()
	cbs := append([]func(any){}, b.listeners[name]...)
	b.mu.Unlock()
	for _, cb := range cbs {
		cb(payload)
	}
}

func (b *fakeBus) recordEmit(name string, _ any) {
	b.mu.Lock()
	b.emitted = append(b.emitted, name)
	b.mu.Unlock()
}

func (b *fakeBus) hasEvent(name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, n := range b.emitted {
		if n == name {
			return true
		}
	}
	return false
}

func newTestManager(t *testing.T, u Updater, bus *fakeBus, statePath string) *Manager {
	t.Helper()
	if bus == nil {
		bus = newFakeBus()
	}
	m := NewManager(ManagerConfig{
		Updater:        u,
		StatePath:      statePath,
		CurrentVersion: "0.1.0",
		Subscribe:      bus.subscribe,
		Emit:           bus.recordEmit,
		CanSelfUpdate:  func() bool { return true },
	})
	t.Cleanup(m.Close)
	return m
}

func TestManagerNewLoadsStateAndAppliesSkip(t *testing.T) {
	dir := t.TempDir()
	path := StatePath(dir)
	past := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	if err := SaveState(path, &State{
		LastCheckAt:     past,
		SkippedVersion:  "0.2.0",
		StagedVersion:   "0.1.0",
		NotifiedVersion: "0.2.0",
	}); err != nil {
		t.Fatalf("SaveState: %v", err)
	}

	u := newFakeUpdater()
	m := newTestManager(t, u, nil, path)

	if u.SkippedVersion() != "0.2.0" {
		t.Fatalf("skipped version not applied: %q", u.SkippedVersion())
	}
	snap := m.State()
	if snap.SkippedVersion != "0.2.0" {
		t.Fatalf("snapshot skipped = %q", snap.SkippedVersion)
	}
	if snap.LastCheckAt == "" {
		t.Fatal("snapshot lost lastCheckAt")
	}
	// Staged marker matching the running version must be cleared.
	st, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if st.StagedVersion != "" {
		t.Fatalf("staged marker for running version not cleared: %q", st.StagedVersion)
	}
	if st.NotifiedVersion != "0.2.0" {
		t.Fatalf("notified version lost: %q", st.NotifiedVersion)
	}
}

func TestManagerCheckNotifiesOncePerVersion(t *testing.T) {
	dir := t.TempDir()
	path := StatePath(dir)
	u := newFakeUpdater()
	bus := newFakeBus()
	rel := &updater.Release{
		Version:     "0.2.0",
		Name:        "Go2Drive 0.2.0",
		Notes:       "cambios",
		Artifact:    updater.Artifact{Size: 1234},
		PublishedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
	}
	u.checkFn = func(ctx context.Context) (*updater.Release, error) {
		u.setState(updater.StateAvailable)
		bus.emit(updater.EventUpdateAvailable, rel)
		return rel, nil
	}
	var notifications []ReleaseInfo
	m := NewManager(ManagerConfig{
		Updater:        u,
		StatePath:      path,
		CurrentVersion: "0.1.0",
		Subscribe:      bus.subscribe,
		Emit:           bus.recordEmit,
		CanSelfUpdate:  func() bool { return true },
		OnNotify:       func(r ReleaseInfo) { notifications = append(notifications, r) },
	})
	defer m.Close()

	if err := m.Check(context.Background(), true); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if len(notifications) != 1 || notifications[0].Version != "0.2.0" {
		t.Fatalf("notifications = %+v", notifications)
	}
	snap := m.State()
	if snap.State != "available" || snap.Release == nil || snap.Release.Version != "0.2.0" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if !bus.hasEvent("update:state") {
		t.Fatal("update:state was not emitted")
	}
	st, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if st.NotifiedVersion != "0.2.0" || st.LastCheckAt.IsZero() {
		t.Fatalf("persisted state = %+v", st)
	}

	// Second automatic check for the same version must not notify again.
	if err := m.Check(context.Background(), true); err != nil {
		t.Fatalf("second Check: %v", err)
	}
	if len(notifications) != 1 {
		t.Fatalf("duplicate notification: %+v", notifications)
	}

	// Manual checks never notify.
	if err := m.Check(context.Background(), false); err != nil {
		t.Fatalf("manual Check: %v", err)
	}
	if len(notifications) != 1 {
		t.Fatalf("manual check notified: %+v", notifications)
	}
}

func TestManagerSkipAndManualCheckClearsSkip(t *testing.T) {
	dir := t.TempDir()
	path := StatePath(dir)
	u := newFakeUpdater()
	bus := newFakeBus()
	rel := &updater.Release{Version: "0.2.0"}
	u.setState(updater.StateAvailable)

	m := newTestManager(t, u, bus, path)
	m.mu.Lock()
	m.release = &ReleaseInfo{Version: "0.2.0"}
	m.mu.Unlock()

	if err := m.Skip("v0.2.0"); err != nil {
		t.Fatalf("Skip: %v", err)
	}
	if u.SkippedVersion() != "0.2.0" {
		t.Fatalf("updater skip = %q", u.SkippedVersion())
	}
	if snap := m.State(); snap.State != "skipped" || snap.SkippedVersion != "0.2.0" {
		t.Fatalf("skipped snapshot = %+v", snap)
	}
	st, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if st.SkippedVersion != "0.2.0" {
		t.Fatalf("persisted skip = %q", st.SkippedVersion)
	}

	u.checkFn = func(ctx context.Context) (*updater.Release, error) {
		u.setState(updater.StateAvailable)
		bus.emit(updater.EventUpdateAvailable, rel)
		return rel, nil
	}
	if err := m.Check(context.Background(), false); err != nil {
		t.Fatalf("manual Check: %v", err)
	}
	if u.SkippedVersion() != "" {
		t.Fatalf("manual check kept skip: %q", u.SkippedVersion())
	}
	if snap := m.State(); snap.State != "available" || snap.SkippedVersion != "" {
		t.Fatalf("after manual check snapshot = %+v", snap)
	}
}

func TestManagerDownloadEventsAndPersistence(t *testing.T) {
	dir := t.TempDir()
	path := StatePath(dir)
	u := newFakeUpdater()
	bus := newFakeBus()
	rel := &updater.Release{Version: "0.2.0"}
	u.dlFn = func(ctx context.Context) error {
		bus.emit(updater.EventDownloadStarted, rel)
		u.setState(updater.StateDownloading)
		bus.emit(updater.EventDownloadProgress, updater.Progress{Written: 50, Total: 100, Rate: 10})
		bus.emit(updater.EventDownloadComplete, rel)
		u.setState(updater.StateVerifying)
		bus.emit(updater.EventVerifying, rel)
		u.setState(updater.StateInstalling)
		bus.emit(updater.EventInstalling, rel)
		u.setState(updater.StateReady)
		bus.emit(updater.EventUpdateReady, rel)
		return nil
	}
	m := newTestManager(t, u, bus, path)
	if err := m.Download(context.Background()); err != nil {
		t.Fatalf("Download: %v", err)
	}
	snap := m.State()
	if snap.State != "ready" || snap.Release == nil || snap.Release.Version != "0.2.0" || snap.Progress != nil {
		t.Fatalf("ready snapshot = %+v", snap)
	}
	st, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if st.StagedVersion != "0.2.0" {
		t.Fatalf("persisted staged version = %q", st.StagedVersion)
	}

	// Error path: EventError populates the snapshot error and clears progress.
	bus.emit(updater.EventDownloadProgress, updater.Progress{Written: 10, Total: 100})
	u.setState(updater.StateError)
	bus.emit(updater.EventError, updater.ErrorInfo{Stage: updater.StageVerify, Message: "digest mismatch"})
	snap = m.State()
	if snap.State != "error" || snap.Error == nil || snap.Error.Stage != "verify" || snap.Progress != nil {
		t.Fatalf("error snapshot = %+v", snap)
	}
}

func TestManagerInstallQueueBusy(t *testing.T) {
	u := newFakeUpdater()
	busy := true
	m := NewManager(ManagerConfig{
		Updater:        u,
		StatePath:      StatePath(t.TempDir()),
		CurrentVersion: "0.1.0",
		Subscribe:      newFakeBus().subscribe,
		Emit:           func(string, any) {},
		CanSelfUpdate:  func() bool { return true },
		QueueBusy:      func() bool { return busy },
	})
	defer m.Close()

	if err := m.Install(context.Background(), false); !errors.Is(err, ErrQueueBusy) {
		t.Fatalf("Install while busy = %v, want ErrQueueBusy", err)
	}
	if u.restarts != 0 {
		t.Fatalf("Restart called while busy: %d", u.restarts)
	}
	if err := m.Install(context.Background(), true); err != nil {
		t.Fatalf("forced Install: %v", err)
	}
	if u.restarts != 1 {
		t.Fatalf("forced Restart count = %d", u.restarts)
	}
	busy = false
	if err := m.Install(context.Background(), false); err != nil {
		t.Fatalf("Install idle: %v", err)
	}
	if u.restarts != 2 {
		t.Fatalf("Restart count = %d", u.restarts)
	}
}

func TestManagerCheckErrorsAndInProgressGuard(t *testing.T) {
	u := newFakeUpdater()
	u.checkFn = func(ctx context.Context) (*updater.Release, error) {
		return nil, errors.New("network down")
	}
	m := newTestManager(t, u, nil, StatePath(t.TempDir()))
	if err := m.Check(context.Background(), true); err == nil {
		t.Fatal("expected Check error")
	}
	snap := m.State()
	if snap.Error == nil || snap.Error.Stage != "check" {
		t.Fatalf("snapshot error = %+v", snap)
	}

	u.setState(updater.StateDownloading)
	if err := m.Check(context.Background(), true); !errors.Is(err, ErrUpdateInProgress) {
		t.Fatalf("Check while downloading = %v", err)
	}
	if err := m.Download(context.Background()); !errors.Is(err, ErrUpdateInProgress) {
		t.Fatalf("Download while downloading = %v", err)
	}
}

func TestManagerAutoCheckAndToggle(t *testing.T) {
	u := newFakeUpdater()
	bus := newFakeBus()
	u.checkFn = func(ctx context.Context) (*updater.Release, error) {
		u.setState(updater.StateUpToDate)
		bus.emit(updater.EventNoUpdate, nil)
		return nil, nil
	}
	m := NewManager(ManagerConfig{
		Updater:           u,
		StatePath:         StatePath(t.TempDir()),
		CurrentVersion:    "0.1.0",
		Subscribe:         bus.subscribe,
		Emit:              func(string, any) {},
		CanSelfUpdate:     func() bool { return true },
		InitialCheckDelay: 10 * time.Millisecond,
		CheckInterval:     10 * time.Millisecond,
	})
	defer m.Close()

	m.SetAutoCheck(true)
	deadline := time.Now().Add(time.Second)
	for u.checkCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if u.checkCount() == 0 {
		t.Fatal("auto check never ran")
	}
	m.SetAutoCheck(false)
	time.Sleep(20 * time.Millisecond)
	stopped := u.checkCount()
	time.Sleep(50 * time.Millisecond)
	if u.checkCount() != stopped {
		t.Fatalf("auto check kept running after disable: %d -> %d", stopped, u.checkCount())
	}
}

func TestReleaseInfoFrom(t *testing.T) {
	info := releaseInfoFrom(&updater.Release{
		Version:     "v0.2.0",
		Name:        "Go2Drive",
		Notes:       "notes",
		PublishedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
		Artifact:    updater.Artifact{Size: 99},
	})
	if info.Version != "0.2.0" || info.Size != 99 || info.PublishedAt != "2026-12-01T12:00:00Z" {
		t.Fatalf("info = %+v", info)
	}
	if empty := releaseInfoFrom(nil); empty.Version != "" {
		t.Fatalf("nil info = %+v", empty)
	}
}

func TestManagerSnapshotReflectsSelfUpdateAndQueue(t *testing.T) {
	u := newFakeUpdater()
	m := NewManager(ManagerConfig{
		Updater:        u,
		StatePath:      StatePath(t.TempDir()),
		CurrentVersion: "0.1.0",
		Subscribe:      newFakeBus().subscribe,
		Emit:           func(string, any) {},
		CanSelfUpdate:  func() bool { return false },
		QueueBusy:      func() bool { return true },
	})
	defer m.Close()
	snap := m.State()
	if snap.CanSelfUpdate {
		t.Fatal("canSelfUpdate should be false for a read-only install directory")
	}
	if !snap.QueueBusy {
		t.Fatal("queueBusy should be true while uploads are active")
	}
	if snap.CurrentVersion != "0.1.0" {
		t.Fatalf("current version = %q", snap.CurrentVersion)
	}
}
