//go:build windows

package tray

import (
	"log/slog"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// Manager owns the native Wails v3 System Tray and lazily creates the settings window.
type Manager struct {
	app          *application.App
	systray      *application.SystemTray
	menu         *application.Menu
	pauseItem    *application.MenuItem
	recentMenu   *application.Menu
	configWindow *application.WebviewWindow
	paused       atomic.Bool
	logger       *slog.Logger
	onQuit       func()
}

// NewManager configures the native Wails v3 SystemTray and menu without creating any WebviewWindow.
// WebView2 is strictly deferred until ShowConfigWindow is triggered.
func NewManager(app *application.App, icon []byte, logger *slog.Logger, onQuit func()) *Manager {
	m := &Manager{
		app:    app,
		logger: logger,
		onQuit: onQuit,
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
	m.recentMenu = recentSubmenu
	return m
}

// ShowConfigWindow lazily creates the WebviewWindow on first call and brings it to front.
// Closing the window hides it instead of destroying WebView2 or exiting the daemon.
func (m *Manager) ShowConfigWindow() {
	if m == nil || m.app == nil {
		return
	}

	application.InvokeAsync(func() {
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
			win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
				win.Hide()
				e.Cancel()
			})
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
