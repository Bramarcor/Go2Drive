//go:build windows

package tray

import (
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"go2drive/internal/win32"
)

// RecentFile is one entry in the dynamic "Últimos archivos" submenu.
type RecentFile struct {
	Name string
	URL  string
}

// Manager owns the native Wails v3 System Tray and lazily creates the settings window.
type Manager struct {
	app           *application.App
	systray       *application.SystemTray
	menu          *application.Menu
	pauseItem     *application.MenuItem
	updateItem    *application.MenuItem
	recentMenu    *application.Menu
	configWindow  *application.WebviewWindow
	paused        atomic.Bool
	logger        *slog.Logger
	iconPath      string
	onQuit        func()
	onPauseChange func(bool)
	onUpdate      func()
	openURL       func(url string) error
}

// NewManager configures the native Wails v3 SystemTray and menu without creating any WebviewWindow.
// WebView2 is strictly deferred until ShowConfigWindow is triggered. iconPath
// is the .ico file used for the settings window title bar and taskbar button.
func NewManager(app *application.App, icon []byte, iconPath string, logger *slog.Logger, onQuit func()) *Manager {
	m := &Manager{
		app:      app,
		logger:   logger,
		iconPath: iconPath,
		onQuit:   onQuit,
	}

	systray := app.SystemTray.New()
	if len(icon) > 0 {
		systray.SetIcon(icon)
	}
	systray.SetTooltip("Go2Drive")

	menu := app.Menu.New()
	menu.Add("Abrir configuración").OnClick(func(_ *application.Context) {
		m.ShowConfigWindow()
	})

	updateItem := menu.Add("Actualizar")
	updateItem.SetHidden(true)
	updateItem.OnClick(func(_ *application.Context) {
		if m.onUpdate != nil {
			m.onUpdate()
		}
	})

	recentSubmenu := menu.AddSubmenu("Últimos archivos")
	recentSubmenu.Add("Sin archivos recientes").SetEnabled(false)

	menu.AddSeparator()

	pauseItem := menu.AddCheckbox("Pausar interceptación", false)
	pauseItem.OnClick(func(ctx *application.Context) {
		paused := ctx.IsChecked()
		m.paused.Store(paused)
		if paused {
			systray.SetTooltip("Go2Drive (Pausado)")
		} else {
			systray.SetTooltip("Go2Drive")
		}
		if m.logger != nil {
			m.logger.Info("interception state changed", "paused", paused)
		}
		if m.onPauseChange != nil {
			m.onPauseChange(paused)
		}
	})

	menu.AddSeparator()

	menu.Add("Salir").OnClick(func(_ *application.Context) {
		if m.onQuit != nil {
			m.onQuit()
		}
		m.app.Quit()
	})

	systray.SetMenu(menu)
	systray.OnClick(func() {
		m.ShowConfigWindow()
	})
	systray.OnDoubleClick(func() {
		m.ShowConfigWindow()
	})

	m.systray = systray
	m.menu = menu
	m.pauseItem = pauseItem
	m.updateItem = updateItem
	m.recentMenu = recentSubmenu
	return m
}

// SetOnUpdateClick registers the callback invoked by the dynamic update item.
func (m *Manager) SetOnUpdateClick(fn func()) {
	if m == nil {
		return
	}
	m.onUpdate = fn
}

// SetUpdate shows or hides the dynamic update menu item. An empty label hides
// it; a non-empty label both shows it and sets its text.
func (m *Manager) SetUpdate(label string) {
	if m == nil || m.updateItem == nil {
		return
	}
	m.safeInvoke(func() {
		if label == "" {
			m.updateItem.SetHidden(true)
		} else {
			m.updateItem.SetLabel(label)
			m.updateItem.SetHidden(false)
		}
		if m.menu != nil {
			m.menu.Update()
		}
	})
}

// SetOpenURLHandler configures how recent-file entries open their Drive link.
func (m *Manager) SetOpenURLHandler(fn func(url string) error) {
	if m == nil {
		return
	}
	m.openURL = fn
}

// SetOnPauseChange registers a callback invoked when the user toggles the tray checkbox.
func (m *Manager) SetOnPauseChange(fn func(bool)) {
	if m == nil {
		return
	}
	m.onPauseChange = fn
}

// SetPaused updates the tray checkbox without firing the user click callback.
func (m *Manager) SetPaused(paused bool) {
	if m == nil {
		return
	}
	apply := func() {
		m.paused.Store(paused)
		if m.pauseItem != nil {
			m.pauseItem.SetChecked(paused)
		}
		if paused {
			m.systray.SetTooltip("Go2Drive (Pausado)")
		} else {
			m.systray.SetTooltip("Go2Drive")
		}
	}
	// Called from the frontend after the app is running.
	m.safeInvoke(apply)
}

// SetInitialRecentFiles populates the submenu before app.Run() builds the native
// menu. It must be called before the application starts.
func (m *Manager) SetInitialRecentFiles(files []RecentFile) {
	if m == nil {
		return
	}
	m.applyRecentFiles(files)
}

// UpdateRecentFiles rebuilds the "Últimos archivos" submenu on the UI thread.
func (m *Manager) UpdateRecentFiles(files []RecentFile) {
	if m == nil {
		return
	}
	m.safeInvoke(func() {
		m.applyRecentFiles(files)
	})
}

func (m *Manager) safeInvoke(fn func()) {
	defer func() {
		if r := recover(); r != nil && m.logger != nil {
			m.logger.Warn("tray update skipped because the UI loop is not ready", "error", r)
		}
	}()
	application.InvokeAsync(fn)
}

func (m *Manager) applyRecentFiles(files []RecentFile) {
	if m.recentMenu == nil {
		return
	}
	m.recentMenu.Clear()
	if len(files) == 0 {
		m.recentMenu.Add("Sin archivos recientes").SetEnabled(false)
	} else {
		for _, f := range files {
			file := f
			label := file.Name
			if label == "" {
				label = "Archivo sin nombre"
			}
			label = truncate(label, 60)
			m.recentMenu.Add(label).OnClick(func(_ *application.Context) {
				if m.openURL == nil {
					return
				}
				if err := m.openURL(file.URL); err != nil && m.logger != nil {
					m.logger.Error("failed to open recent file", "url", file.URL, "error", err)
				}
			})
		}
	}
	if m.app != nil && m.menu != nil {
		// Rebuild the whole tray menu: submenus are owned by their parent's
		// native HMENU, so updating only the child would not reach the tray.
		m.menu.Update()
	}
}

// ShowConfigWindow lazily creates the WebviewWindow on first call and brings it to front.
// Closing the window hides it instead of destroying WebView2 or exiting the daemon.
func (m *Manager) ShowConfigWindow() {
	if m == nil || m.app == nil {
		return
	}

	m.safeInvoke(func() {
		if m.configWindow == nil {
			win := m.app.Window.NewWithOptions(application.WebviewWindowOptions{
				Name:             "config",
				Title:            "Go2Drive — Configuración",
				Width:            880,
				Height:           620,
				MinWidth:         720,
				MinHeight:        520,
				InitialPosition:  application.WindowCentered,
				BackgroundColour: application.NewRGB(248, 250, 252),
				URL:              "/",
			})
			hideOnClose := func(e *application.WindowEvent) {
				if m.logger != nil {
					m.logger.Info("configuration window close intercepted, hiding")
				}
				win.Hide()
				e.Cancel()
			}
			// Cancel the native Windows close before the common-event mapping
			// runs, then cancel the common event as well. Both layers are
			// needed so the window can never be destroyed by the X button.
			win.RegisterHook(events.Windows.WindowClosing, hideOnClose)
			win.RegisterHook(events.Common.WindowClosing, hideOnClose)

			// Wails only sends WM_SETICON/ICON_BIG, so the title bar keeps the
			// generic system icon unless ICON_SMALL is set as well. The native
			// window may not exist yet when the options are applied, so retry on
			// the first show; the sync.Once keeps it a one-shot operation.
			var iconOnce sync.Once
			applyIcon := func() {
				hwnd := win.NativeWindow()
				if hwnd == nil || m.iconPath == "" {
					return
				}
				iconOnce.Do(func() {
					if err := win32.ApplyWindowIcon(uintptr(hwnd), m.iconPath); err != nil && m.logger != nil {
						m.logger.Warn("failed to apply configuration window icon", "error", err)
					}
				})
			}
			applyIcon()
			win.RegisterHook(events.Common.WindowShow, func(_ *application.WindowEvent) { applyIcon() })

			m.configWindow = win
			if m.logger != nil {
				m.logger.Info("configuration window created lazily")
			}
			win.Focus()
			return
		}

		if m.configWindow.IsMinimised() {
			m.configWindow.Restore()
		}
		m.configWindow.Show()
		m.configWindow.Focus()
	})
}

// IsPaused reports whether file interception is currently paused from the tray checkbox.
func (m *Manager) IsPaused() bool {
	return m.paused.Load()
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return fmt.Sprintf("%s…", s[:max-1])
}
