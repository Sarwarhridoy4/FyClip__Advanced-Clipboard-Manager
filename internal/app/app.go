// File: internal/app/app.go
package app

import (
	_ "embed"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/theme"

	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/clipboard"
	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/hotkey"
	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/config"
	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/tray"
	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/ui"
)

//go:embed assets/icon.ico
var iconICO []byte

//go:embed assets/icon.png
var iconPNG []byte

// App represents the FyClip application
type App struct {
	fyneApp fyne.App
	window  fyne.Window
	manager *clipboard.Manager
	mainUI  *ui.MainWindow
	tray    *tray.SystemTray
	configMgr *config.ConfigManager

	// unregisterHotkey releases the global Quick Panel hotkey.
	unregisterHotkey func()
}

// New creates a new FyClip application
func New() *App {
	a := &App{}

	// Initialize config manager first
	var err error
	a.configMgr, err = config.NewConfigManager()
	if err != nil {
		log.Printf("Failed to initialize config: %v, using defaults", err)
	}

	// Create Fyne app
	a.fyneApp = app.NewWithID("com.sarwar.fyclip")
	if a.fyneApp == nil {
		fmt.Fprintf(os.Stderr, "Failed to create Fyne app - this may be due to display issues or missing display server\n")
		log.Printf("Failed to create Fyne app - this may be due to display issues or stale lockfile")
		return nil
	}

	// Apply theme from config using custom theme to avoid deprecated LightTheme/DarkTheme
	if a.configMgr != nil {
		cfg := a.configMgr.Get()
		switch cfg.Theme {
		case "light":
			// Shared single definition lives in internal/ui (B7).
			a.fyneApp.Settings().SetTheme(ui.NewForcedVariantTheme(theme.VariantLight))
		case "dark":
			a.fyneApp.Settings().SetTheme(ui.NewForcedVariantTheme(theme.VariantDark))
		}
		// "system" theme uses default theme which follows system preference (no custom theme set)
	}

	icon := a.loadIcon()
	a.fyneApp.SetIcon(icon)

	// Create main window, restoring the persisted size if any (U2).
	a.window = a.fyneApp.NewWindow("FyClip - Clipboard Manager")
	winW, winH := 900, 600
	if prefs := a.fyneApp.Preferences(); prefs != nil {
		if w := prefs.Int("window_width"); w > 0 {
			winW = w
		}
		if h := prefs.Int("window_height"); h > 0 {
			winH = h
		}
	}
	a.window.Resize(fyne.NewSize(float32(winW), float32(winH)))

	// CRITICAL: Linux dock icon fix
	a.window.SetIcon(icon)

	// Initialize clipboard manager
	a.manager, err = clipboard.NewManager(clipboard.Config{
		StoragePath: "",
		OnUpdate: func() {
			fyne.Do(func() {
				if a.mainUI != nil {
					a.mainUI.Refresh()
				}
				// Also refresh the tray menu to update recent items
				if a.tray != nil {
					a.tray.RefreshRecentMenu()
				}
			})
		},
		OnError: func(err error) {
			log.Printf("Manager error: %v", err)
			fyne.Do(func() {
				if a.notificationsEnabled() {
					a.fyneApp.SendNotification(&fyne.Notification{
						Title:   "Error",
						Content: err.Error(),
					})
				}
			})
		},
		OnInfo: func(message string) {
			fyne.Do(func() {
				if a.notificationsEnabled() {
					a.fyneApp.SendNotification(&fyne.Notification{
						Title:   "FyClip",
						Content: message,
					})
				}
			})
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create clipboard manager: %v\n", err)
		log.Printf("Failed to create clipboard manager: %v", err)
		return nil
	}

	// Apply persisted config to the runtime (U8): previously
	// MaxHistoryItems / MonitoringInterval / PauseDuration /
	// EnableNotifications never reached the manager or monitor.
	if a.configMgr != nil {
		if cfg := a.configMgr.Get(); cfg != nil {
			if cfg.MaxHistoryItems > 0 {
				a.manager.SetMaxHistory(cfg.MaxHistoryItems)
			}
			if cfg.MonitoringInterval > 0 {
				a.manager.SetMonitorInterval(cfg.MonitoringInterval)
			}
			if cfg.PauseDuration > 0 {
				a.manager.SetPauseDuration(cfg.PauseDuration)
			}
			if cfg.AutoSaveInterval > 0 {
				a.manager.SetAutoSaveInterval(cfg.AutoSaveInterval)
			}
			ui.SetNotificationsEnabled(cfg.EnableNotifications)
		}
	}
	ui.SetAppIconResource(icon)

	// Create main UI
	a.mainUI = ui.NewMainWindow(a.window, a.fyneApp, a.manager)

	// Restore persisted split offset (U2).
	if prefs := a.fyneApp.Preferences(); prefs != nil {
		if off := prefs.Float("split_offset"); off > 0 && off < 1 {
			a.mainUI.SetSplitOffset(off)
		}
	}

	// Settings wiring (U8): provider reads current config; applier
	// validates, persists, and sets the notification gate live.
	ui.SetSettingsProvider(func() (ui.SettingsValues, bool) {
		if a.configMgr == nil {
			return ui.SettingsValues{}, false
		}
		cfg := a.configMgr.Get()
		if cfg == nil {
			return ui.SettingsValues{}, false
		}
		themeName := "System"
		switch strings.ToLower(cfg.Theme) {
		case "dark":
			themeName = "Dark"
		case "light":
			themeName = "Light"
		}
		return ui.SettingsValues{
			Theme:                themeName,
			StartMinimized:       cfg.StartMinimized,
			EnableNotifications:  cfg.EnableNotifications,
			MonitoringIntervalMS: int(cfg.MonitoringInterval / time.Millisecond),
			PauseSeconds:         int(cfg.PauseDuration / time.Second),
			MaxHistory:           cfg.MaxHistoryItems,
			AutoSaveSeconds:      int(cfg.AutoSaveInterval / time.Second),
			GlobalHotkey:         a.globalHotkeyPrefEnabled(),
		}, true
	})
	a.mainUI.SetSettingsHandler(func(vals ui.SettingsValues) error {
		if a.configMgr == nil {
			return fmt.Errorf("config manager unavailable")
		}
		current := a.configMgr.Get()
		if current == nil {
			return fmt.Errorf("config unavailable")
		}
		updated := *current
		updated.Theme = strings.ToLower(vals.Theme)
		updated.StartMinimized = vals.StartMinimized
		updated.EnableNotifications = vals.EnableNotifications
		updated.MonitoringInterval = time.Duration(vals.MonitoringIntervalMS) * time.Millisecond
		updated.PauseDuration = time.Duration(vals.PauseSeconds) * time.Second
		updated.MaxHistoryItems = vals.MaxHistory
		updated.AutoSaveInterval = time.Duration(vals.AutoSaveSeconds) * time.Second
		if err := updated.Validate(); err != nil {
			return err
		}
		if err := a.configMgr.Update(&updated); err != nil {
			return err
		}
		ui.SetNotificationsEnabled(updated.EnableNotifications)
		a.setGlobalHotkeyEnabled(vals.GlobalHotkey)
		return nil
	})

	// Persist toolbar theme choices to config so they survive restart
	// (B7: previously setTheme never wrote anywhere).
	a.mainUI.SetThemeChangeHandler(func(themeName string) {
		if a.configMgr == nil {
			return
		}
		cfg := a.configMgr.Get()
		if cfg == nil {
			return
		}
		cfg.Theme = strings.ToLower(themeName)
		if err := a.configMgr.Update(cfg); err != nil {
			log.Printf("Failed to persist theme choice: %v", err)
		}
	})

	a.window.SetContent(a.mainUI.Build())

	// Setup system tray
	a.tray = tray.New(a.fyneApp, a.window, a.manager, icon, func() {
		if a.mainUI != nil {
			a.mainUI.ShowQuickPanel()
		}
	}, func() {
		// Tray Quit bypasses the close intercept: persist window
		// geometry on the way out too (Phase 3).
		a.persistWindowGeometry()
	})
	a.tray.Setup()

	// Hide window instead of exit; also persist geometry (U2) so
	// size/split are remembered across restarts.
	a.window.SetCloseIntercept(func() {
		a.persistWindowGeometry()
		a.window.Hide()
	})

	// Global Quick Panel hotkey: Ctrl+Shift+V from any app (Phase 3).
	if a.globalHotkeyPrefEnabled() {
		a.enableGlobalHotkey()
	}

	return a
}

// Run starts the application
func (a *App) Run() error {
	if a == nil || a.window == nil {
		return fmt.Errorf("application not initialized")
	}

	defer func() {
		a.persistWindowGeometry()
		if a.unregisterHotkey != nil {
			a.unregisterHotkey()
			a.unregisterHotkey = nil
		}
		if a.manager != nil {
			a.manager.Shutdown()
		}
	}()

	if a.configMgr != nil {
		if cfg := a.configMgr.Get(); cfg != nil && cfg.StartMinimized {
			// Tray-only start: run the event loop without showing
			// the window (U2; tray menu provides Show/Quit).
			a.window.Hide()
			a.fyneApp.Run()
			return nil
		}
	}

	a.window.ShowAndRun()
	return nil
}

// notificationsEnabled reports the config notification gate (U9).
func (a *App) notificationsEnabled() bool {
	if a.configMgr == nil {
		return true
	}
	if cfg := a.configMgr.Get(); cfg != nil {
		return cfg.EnableNotifications
	}
	return true
}

// loadIcon loads the application icon (cross-platform safe)
func (a *App) loadIcon() fyne.Resource {
	switch runtime.GOOS {
	case "windows":
		if len(iconICO) > 0 {
			return fyne.NewStaticResource("icon.ico", iconICO)
		}
	default: // linux, darwin
		if len(iconPNG) > 0 {
			return fyne.NewStaticResource("icon.png", iconPNG)
		}
	}
	return theme.ContentPasteIcon()
}

// persistWindowGeometry saves window size and split offset (U2);
// called on close-to-tray, on tray Quit, and at Run exit (Phase 3).
func (a *App) persistWindowGeometry() {
	if a == nil || a.fyneApp == nil || a.window == nil {
		return
	}
	prefs := a.fyneApp.Preferences()
	if prefs == nil {
		return
	}
	size := a.window.Canvas().Size()
	if size.Width > 0 && size.Height > 0 {
		prefs.SetInt("window_width", int(size.Width))
		prefs.SetInt("window_height", int(size.Height))
	}
	if a.mainUI != nil {
		prefs.SetFloat("split_offset", a.mainUI.SplitOffset())
	}
}

// globalHotkeyPrefEnabled reports the persisted hotkey toggle
// (default on). The stored key is the inverse ("..._disabled")
// because Fyne's Preferences.Bool has no default-value parameter
// in v2.8: unset reads false, which we map to enabled.
func (a *App) globalHotkeyPrefEnabled() bool {
	if a.fyneApp != nil {
		if prefs := a.fyneApp.Preferences(); prefs != nil {
			return !prefs.Bool("global_hotkey_disabled")
		}
	}
	return true
}

// setGlobalHotkeyEnabled persists the toggle and applies it live.
func (a *App) setGlobalHotkeyEnabled(enabled bool) {
	if a.fyneApp != nil {
		if prefs := a.fyneApp.Preferences(); prefs != nil {
			prefs.SetBool("global_hotkey_disabled", !enabled)
		}
	}
	if enabled {
		a.enableGlobalHotkey()
	} else {
		a.disableGlobalHotkey()
	}
}

// enableGlobalHotkey registers Ctrl+Shift+V to open the Quick Panel
// from any application. Best-effort (Phase 3): where registration
// is impossible (pure Wayland session, another app owns the combo),
// F1-while-focused and the tray menu remain available.
func (a *App) enableGlobalHotkey() {
	if a.unregisterHotkey != nil {
		return
	}
	unregister, err := hotkey.Register(hotkey.ModCtrl|hotkey.ModShift, 'v', func() {
		fyne.Do(func() {
			if a.mainUI != nil {
				a.mainUI.ShowQuickPanel()
			}
		})
	})
	if err != nil {
		log.Printf("global hotkey unavailable (%v); use F1 or the tray for the Quick Panel", err)
		return
	}
	a.unregisterHotkey = unregister
	log.Printf("global hotkey Ctrl+Shift+V registered")
}

func (a *App) disableGlobalHotkey() {
	if a.unregisterHotkey != nil {
		a.unregisterHotkey()
		a.unregisterHotkey = nil
	}
}
