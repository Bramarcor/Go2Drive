package update

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
)

// ErrQueueBusy is returned by Manager.Install when uploads are still in
// progress and the caller did not explicitly force the restart.
var ErrQueueBusy = errors.New("update: uploads are still in progress")

// ErrUpdateInProgress is returned when a check/download is requested while
// another updater operation is already running.
var ErrUpdateInProgress = errors.New("update: another update operation is in progress")

const (
	defaultCheckInterval     = 6 * time.Hour
	defaultInitialCheckDelay = 20 * time.Second
	checkTimeout             = 2 * time.Minute
)

// Updater is the subset of *updater.Updater used by Manager. Keeping it as an
// interface lets the orchestration logic be tested without Wails.
type Updater interface {
	State() updater.State
	Check(ctx context.Context) (*updater.Release, error)
	DownloadAndInstall(ctx context.Context) error
	Restart(ctx context.Context) error
	SkipVersion(version string)
	SkippedVersion() string
}

// ReleaseInfo is the UI-facing summary of an available release.
type ReleaseInfo struct {
	Version     string `json:"version"`
	Name        string `json:"name,omitempty"`
	Notes       string `json:"notes,omitempty"`
	PublishedAt string `json:"publishedAt,omitempty"`
	Size        int64  `json:"size,omitempty"`
}

// ProgressInfo is emitted through the "update:progress" event during downloads.
type ProgressInfo struct {
	Written int64   `json:"written"`
	Total   int64   `json:"total"`
	Rate    float64 `json:"rate"`
}

// UpdateError describes the stage and message of the last updater failure.
type UpdateError struct {
	Stage   string `json:"stage"`
	Message string `json:"message"`
}

// UpdateState is the snapshot returned to the frontend by GetUpdateState and
// broadcast on every transition through the "update:state" event.
type UpdateState struct {
	CurrentVersion string        `json:"currentVersion"`
	State          string        `json:"state"`
	Release        *ReleaseInfo  `json:"release,omitempty"`
	Progress       *ProgressInfo `json:"progress,omitempty"`
	Error          *UpdateError  `json:"error,omitempty"`
	CanSelfUpdate  bool          `json:"canSelfUpdate"`
	QueueBusy      bool          `json:"queueBusy"`
	SkippedVersion string        `json:"skippedVersion,omitempty"`
	LastCheckAt    string        `json:"lastCheckAt,omitempty"`
}

// ManagerConfig wires Manager to Wails, persistence and host callbacks.
type ManagerConfig struct {
	Updater        Updater
	StatePath      string
	CurrentVersion string
	Logger         *slog.Logger

	// Emit publishes frontend events ("update:state", "update:progress").
	Emit func(name string, data any)
	// Subscribe registers a callback for the Wails updater events. It returns
	// an unsubscribe function (may be nil in tests).
	Subscribe func(name string, cb func(any)) func()

	// CanSelfUpdate defaults to CanSelfUpdate (executable dir writable check).
	CanSelfUpdate func() bool
	// QueueBusy reports whether uploads are currently active or queued.
	QueueBusy func() bool

	// OnState is invoked on every state transition (used by tray/tests).
	OnState func(UpdateState)
	// OnNotify is invoked once per version when an automatic check finds an
	// available update. It is not called for manual checks.
	OnNotify func(ReleaseInfo)

	// Auto-check timing overrides (tests). Zero uses production defaults.
	InitialCheckDelay time.Duration
	CheckInterval     time.Duration
}

// Manager orchestrates the Wails updater: persistence of update-state.json,
// skip/notify bookkeeping, the configurable background poller and the
// UI-facing snapshot/events.
type Manager struct {
	u              Updater
	statePath      string
	currentVersion string
	logger         *slog.Logger
	emitFn         func(string, any)
	canSelfUpdate  func() bool
	queueBusy      func() bool
	onState        func(UpdateState)
	onNotify       func(ReleaseInfo)

	mu        sync.Mutex
	persisted State
	release   *ReleaseInfo
	progress  *ProgressInfo
	lastErr   *UpdateError

	unsubs []func()

	autoMu       sync.Mutex
	autoStop     chan struct{}
	autoEnabled  bool
	initialDelay time.Duration
	checkEvery   time.Duration
}

// NewManager loads update-state.json, applies the persisted skipped version to
// the updater and subscribes to the updater's Wails events.
func NewManager(cfg ManagerConfig) *Manager {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	canSelf := cfg.CanSelfUpdate
	if canSelf == nil {
		canSelf = CanSelfUpdate
	}
	emit := cfg.Emit
	if emit == nil {
		emit = func(string, any) {}
	}
	delay := cfg.InitialCheckDelay
	if delay <= 0 {
		delay = defaultInitialCheckDelay
	}
	interval := cfg.CheckInterval
	if interval <= 0 {
		interval = defaultCheckInterval
	}

	m := &Manager{
		u:              cfg.Updater,
		statePath:      cfg.StatePath,
		currentVersion: cfg.CurrentVersion,
		logger:         logger,
		emitFn:         emit,
		canSelfUpdate:  canSelf,
		queueBusy:      cfg.QueueBusy,
		onState:        cfg.OnState,
		onNotify:       cfg.OnNotify,
		initialDelay:   delay,
		checkEvery:     interval,
	}

	if cfg.StatePath != "" {
		st, err := LoadState(cfg.StatePath)
		if err != nil {
			logger.Warn("failed to load update state, starting fresh", "path", cfg.StatePath, "error", err)
			st = &State{}
		}
		m.persisted = *st
		// The staged payload does not survive an unrelated restart; once the
		// new version is actually running, forget the stale marker.
		if m.persisted.StagedVersion != "" && m.persisted.StagedVersion == cfg.CurrentVersion {
			m.persisted.StagedVersion = ""
			if err := SaveState(cfg.StatePath, &m.persisted); err != nil {
				logger.Warn("failed to persist update state", "error", err)
			}
		}
	}
	if m.u != nil && m.persisted.SkippedVersion != "" {
		m.u.SkipVersion(m.persisted.SkippedVersion)
	}
	if m.u != nil {
		m.subscribeEvents(cfg.Subscribe)
	}
	return m
}

func (m *Manager) subscribeEvents(subscribe func(string, func(any)) func()) {
	if subscribe == nil {
		return
	}
	names := []string{
		updater.EventCheckStarted,
		updater.EventUpdateAvailable,
		updater.EventNoUpdate,
		updater.EventDownloadStarted,
		updater.EventDownloadProgress,
		updater.EventDownloadComplete,
		updater.EventVerifying,
		updater.EventInstalling,
		updater.EventUpdateReady,
		updater.EventError,
	}
	for _, name := range names {
		eventName := name
		unsub := subscribe(eventName, func(payload any) {
			m.handleUpdaterEvent(eventName, payload)
		})
		if unsub != nil {
			m.unsubs = append(m.unsubs, unsub)
		}
	}
}

// Close stops the background poller and removes event subscriptions.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.SetAutoCheck(false)
	for _, unsub := range m.unsubs {
		if unsub != nil {
			unsub()
		}
	}
	m.unsubs = nil
}

func (m *Manager) handleUpdaterEvent(name string, payload any) {
	switch name {
	case updater.EventUpdateAvailable:
		if rel, ok := releaseFromPayload(payload); ok {
			m.mu.Lock()
			info := releaseInfoFrom(rel)
			m.release = &info
			m.lastErr = nil
			m.progress = nil
			m.mu.Unlock()
		}
		m.emitState()
	case updater.EventNoUpdate:
		m.mu.Lock()
		m.lastErr = nil
		m.progress = nil
		m.mu.Unlock()
		m.emitState()
	case updater.EventDownloadStarted:
		if rel, ok := releaseFromPayload(payload); ok {
			m.mu.Lock()
			info := releaseInfoFrom(rel)
			m.release = &info
			m.mu.Unlock()
		}
		m.mu.Lock()
		m.lastErr = nil
		m.progress = nil
		m.mu.Unlock()
		m.emitState()
	case updater.EventDownloadProgress:
		if p, ok := progressFromPayload(payload); ok {
			info := ProgressInfo{Written: p.Written, Total: p.Total, Rate: p.Rate}
			m.mu.Lock()
			m.progress = &info
			m.mu.Unlock()
			m.emitFn("update:progress", info)
		}
	case updater.EventDownloadComplete:
		m.mu.Lock()
		m.progress = nil
		m.mu.Unlock()
		m.emitState()
	case updater.EventVerifying:
		m.emitState()
	case updater.EventInstalling:
		m.emitState()
	case updater.EventUpdateReady:
		m.mu.Lock()
		if rel, ok := releaseFromPayload(payload); ok {
			info := releaseInfoFrom(rel)
			m.release = &info
			m.persisted.StagedVersion = strings.TrimPrefix(strings.TrimSpace(rel.Version), "v")
		}
		m.progress = nil
		m.lastErr = nil
		saveErr := m.saveLocked()
		m.mu.Unlock()
		if saveErr != nil {
			m.logger.Warn("failed to persist update state", "error", saveErr)
		}
		m.emitState()
	case updater.EventError:
		m.mu.Lock()
		if e, ok := errorFromPayload(payload); ok {
			m.lastErr = &UpdateError{Stage: string(e.Stage), Message: e.Message}
		} else if m.lastErr == nil {
			m.lastErr = &UpdateError{Stage: "update", Message: "unknown updater error"}
		}
		m.progress = nil
		m.mu.Unlock()
		m.emitState()
	case updater.EventCheckStarted:
		m.mu.Lock()
		m.lastErr = nil
		m.progress = nil
		m.mu.Unlock()
		m.emitState()
	default:
		m.emitState()
	}
}

func (m *Manager) saveLocked() error {
	if m.statePath == "" {
		return nil
	}
	return SaveState(m.statePath, &m.persisted)
}

// State returns the current UI-facing snapshot.
func (m *Manager) State() UpdateState {
	if m == nil || m.u == nil {
		return UpdateState{State: string(updater.StateUnconfigured)}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *Manager) snapshotLocked() UpdateState {
	wailsState := m.u.State()
	state := string(wailsState)
	if state == "" {
		state = string(updater.StateUnconfigured)
	}
	if state == string(updater.StateAvailable) &&
		m.persisted.SkippedVersion != "" &&
		m.release != nil &&
		m.release.Version == m.persisted.SkippedVersion {
		state = "skipped"
	}

	out := UpdateState{
		CurrentVersion: m.currentVersion,
		State:          state,
		CanSelfUpdate:  m.canSelfUpdate != nil && m.canSelfUpdate(),
		QueueBusy:      m.queueBusy != nil && m.queueBusy(),
		SkippedVersion: m.persisted.SkippedVersion,
	}
	if m.release != nil {
		cp := *m.release
		out.Release = &cp
	}
	if m.progress != nil {
		cp := *m.progress
		out.Progress = &cp
	}
	if m.lastErr != nil {
		cp := *m.lastErr
		out.Error = &cp
	}
	if !m.persisted.LastCheckAt.IsZero() {
		out.LastCheckAt = m.persisted.LastCheckAt.Format(time.RFC3339)
	}
	return out
}

func (m *Manager) emitState() {
	snap := m.State()
	m.emitFn("update:state", snap)
	if m.onState != nil {
		m.onState(snap)
	}
}

// Check runs a manifest check. Manual checks (automatic=false) clear the
// persisted skip so an omitted version can be re-offered on demand. Automatic
// checks only notify once per version.
func (m *Manager) Check(ctx context.Context, automatic bool) error {
	if m.u == nil {
		return errors.New("update: updater is not configured")
	}
	switch m.u.State() {
	case updater.StateChecking, updater.StateDownloading, updater.StateVerifying, updater.StateInstalling:
		return ErrUpdateInProgress
	case updater.StateReady:
		// A verified artifact is already staged; re-checking could discard it.
		return nil
	}
	if !automatic {
		m.clearSkip()
	}

	rel, err := m.u.Check(ctx)
	now := time.Now().UTC()

	m.mu.Lock()
	m.persisted.LastCheckAt = now
	if err != nil {
		if m.lastErr == nil {
			m.lastErr = &UpdateError{Stage: "check", Message: err.Error()}
		}
	} else {
		m.lastErr = nil
		m.progress = nil
		if rel != nil {
			info := releaseInfoFrom(rel)
			m.release = &info
		}
	}
	notify := false
	var notifyInfo ReleaseInfo
	if automatic && err == nil && rel != nil {
		ver := strings.TrimPrefix(strings.TrimSpace(rel.Version), "v")
		if ver != "" && m.persisted.NotifiedVersion != ver {
			m.persisted.NotifiedVersion = ver
			notify = true
			notifyInfo = releaseInfoFrom(rel)
		}
	}
	saveErr := m.saveLocked()
	m.mu.Unlock()
	if saveErr != nil {
		m.logger.Warn("failed to persist update state", "error", saveErr)
	}

	m.emitState()
	if notify && m.onNotify != nil {
		m.onNotify(notifyInfo)
	}
	return err
}

func (m *Manager) clearSkip() {
	m.mu.Lock()
	if m.persisted.SkippedVersion == "" {
		m.mu.Unlock()
		return
	}
	m.persisted.SkippedVersion = ""
	if m.u != nil {
		m.u.SkipVersion("")
	}
	saveErr := m.saveLocked()
	m.mu.Unlock()
	if saveErr != nil {
		m.logger.Warn("failed to persist update state", "error", saveErr)
	}
	m.emitState()
}

// Download starts (or retries) the download and staging of the available
// release. Progress arrives through "update:progress" and state transitions
// through "update:state".
func (m *Manager) Download(ctx context.Context) error {
	if m.u == nil {
		return errors.New("update: updater is not configured")
	}
	switch m.u.State() {
	case updater.StateDownloading, updater.StateVerifying, updater.StateInstalling:
		return ErrUpdateInProgress
	}
	err := m.u.DownloadAndInstall(ctx)
	m.mu.Lock()
	m.progress = nil
	if err != nil {
		if m.lastErr == nil {
			m.lastErr = &UpdateError{Stage: "download", Message: err.Error()}
		}
	} else {
		m.lastErr = nil
	}
	m.mu.Unlock()
	m.emitState()
	return err
}

// Install restarts into the staged update. When uploads are active it refuses
// with ErrQueueBusy unless force is true.
func (m *Manager) Install(ctx context.Context, force bool) error {
	if m.u == nil {
		return errors.New("update: updater is not configured")
	}
	if !force && m.queueBusy != nil && m.queueBusy() {
		return ErrQueueBusy
	}
	if err := m.u.Restart(ctx); err != nil {
		m.mu.Lock()
		if m.lastErr == nil {
			m.lastErr = &UpdateError{Stage: "install", Message: err.Error()}
		}
		m.mu.Unlock()
		m.emitState()
		return err
	}
	return nil
}

// Skip records version as omitted: automatic checks will treat it as up to
// date until a newer version is published or the user checks manually.
func (m *Manager) Skip(version string) error {
	if m.u == nil {
		return errors.New("update: updater is not configured")
	}
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if v == "" {
		return errors.New("update: version is required")
	}
	m.u.SkipVersion(v)
	m.mu.Lock()
	m.persisted.SkippedVersion = v
	saveErr := m.saveLocked()
	m.mu.Unlock()
	if saveErr != nil {
		m.logger.Warn("failed to persist update state", "error", saveErr)
	}
	m.emitState()
	return nil
}

// SetAutoCheck enables or disables the background poller at runtime. The
// Wails updater timer cannot be restarted, so the poller is owned here and
// calls Check (notify only), never DownloadAndInstall.
func (m *Manager) SetAutoCheck(enabled bool) {
	if m == nil {
		return
	}
	m.autoMu.Lock()
	defer m.autoMu.Unlock()
	// Saving unrelated settings calls SetAutoCheck repeatedly; do not reset the
	// initial delay timer when the preference did not actually change.
	if m.autoEnabled == enabled {
		return
	}
	m.autoEnabled = enabled
	if m.autoStop != nil {
		close(m.autoStop)
		m.autoStop = nil
	}
	if m.u != nil && enabled {
		stop := make(chan struct{})
		m.autoStop = stop
		go m.autoLoop(stop)
	}
}

func (m *Manager) autoLoop(stop <-chan struct{}) {
	timer := time.NewTimer(m.initialDelay)
	defer timer.Stop()
	select {
	case <-stop:
		return
	case <-timer.C:
		m.autoCheck(stop)
	}

	ticker := time.NewTicker(m.checkEvery)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			select {
			case <-stop:
				return
			default:
			}
			m.autoCheck(stop)
		}
	}
}

func (m *Manager) autoCheck(stop <-chan struct{}) {
	select {
	case <-stop:
		return
	default:
	}
	if m.u == nil {
		return
	}
	switch m.u.State() {
	case updater.StateChecking, updater.StateDownloading, updater.StateVerifying, updater.StateInstalling, updater.StateReady:
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	if err := m.Check(ctx, true); err != nil {
		m.logger.Warn("automatic update check failed", "error", err)
	}
}

func releaseInfoFrom(rel *updater.Release) ReleaseInfo {
	if rel == nil {
		return ReleaseInfo{}
	}
	info := ReleaseInfo{
		Version: strings.TrimPrefix(strings.TrimSpace(rel.Version), "v"),
		Name:    rel.Name,
		Notes:   rel.Notes,
		Size:    rel.Artifact.Size,
	}
	if !rel.PublishedAt.IsZero() {
		info.PublishedAt = rel.PublishedAt.Format(time.RFC3339)
	}
	return info
}

func releaseFromPayload(payload any) (*updater.Release, bool) {
	switch rel := payload.(type) {
	case *updater.Release:
		return rel, rel != nil
	case updater.Release:
		return &rel, true
	default:
		return nil, false
	}
}

func progressFromPayload(payload any) (updater.Progress, bool) {
	switch p := payload.(type) {
	case updater.Progress:
		return p, true
	case *updater.Progress:
		if p != nil {
			return *p, true
		}
	}
	return updater.Progress{}, false
}

func errorFromPayload(payload any) (updater.ErrorInfo, bool) {
	switch e := payload.(type) {
	case updater.ErrorInfo:
		return e, true
	case *updater.ErrorInfo:
		if e != nil {
			return *e, true
		}
	}
	return updater.ErrorInfo{}, false
}
