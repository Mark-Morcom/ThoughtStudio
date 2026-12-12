package main

import (
	"embed"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"sync/atomic"
	"thoughtcompass/internal/db"
	"thoughtcompass/internal/tasks"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed VERSION
var version string

//go:embed build/thoughtcompass-icon.png
var trayIcon []byte

// Version returns the application version (embedded at build time).
func (s *TaskService) Version() string { return strings.TrimSpace(version) }

// windowProgramName picks the program name GTK derives the window app-id
// from. Inside snap confinement SNAP is always set, and the desktop file is
// thoughtstudio_thoughtstudio.desktop; everywhere else the freedesktop id
// matches the flatpak launcher.
func windowProgramName() string {
	if os.Getenv("SNAP") != "" {
		return "thoughtstudio_thoughtstudio"
	}
	return "com.guavatree.thoughtstudio"
}

// dataDir resolves the per-OS application data directory.
func dataDir() (string, error) {
	var base string
	switch runtime.GOOS {
	case "windows":
		base = os.Getenv("APPDATA")
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, "Library", "Application Support")
	default:
		base = os.Getenv("XDG_DATA_HOME")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			base = filepath.Join(home, ".local", "share")
		}
	}
	name := "TaskManager"
	if runtime.GOOS == "linux" {
		name = "taskmanager"
	}
	return filepath.Join(base, name), nil
}


func copyTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode())
	})
}

func main() {
	dir, err := dataDir()
	if err != nil {
		log.Fatal(err)
	}

	database, err := db.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer database.Close()

	svc := tasks.NewService(database)
	taskSvc := NewTaskService(svc)

	// The window is declared before application.New because the single
	// instance callback needs to reach it — a second launch must raise the
	// running window, not start a parallel instance against the same
	// database.
	var win *application.WebviewWindow
	app := application.New(application.Options{
		Name:        "Thought Studio",
		Description: "Hierarchical task manager",
		Services: []application.Service{
			application.NewService(taskSvc),
			application.NewService(notifications.New()),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		Linux: application.LinuxOptions{
			// Must match the flatpak app-id so WebKit's sandboxed web
			// process may own its a11y bus name.
			ApplicationID: "com.guavatree.thoughtstudio",
			// GTK takes the window's app-id from the program name, and GNOME
			// matches windows to launchers by that id. snapd renames desktop
			// files to <snap>_<app>.desktop, so inside a snap the program name
			// must differ from the flatpak one or the window shows a generic
			// fallback icon.
			ProgramName: windowProgramName(),
		},
		SingleInstance: &application.SingleInstanceOptions{
			// The lock name must be ownable inside both sandboxes: flatpak
			// permits names under the app id plus explicit own-name entries, and
			// snapd permits names matching the snap name — hence this shape.
			UniqueID: "thoughtstudio",
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				if win != nil {
					win.Show().Focus()
				}
			},
		},
	})

	// Backup service needs the app handle for dialogs.
	app.RegisterService(application.NewService(NewBackupService(database, app)))

	win = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:         "Thought Studio",
		Width:         1100,
		Height:        720,
		MinWidth:      640,
		MinHeight:     480,
		URL:           "/",
		BackgroundColour: application.NewRGB(250, 250, 248),
	})
	taskSvc.window = win

	// Close hides to the tray rather than quitting — ThoughtCompass is a
	// companion, and companions don't storm off when you're not looking.
	// Real quits happen deliberately, from the tray menu.
	var quitting atomic.Bool
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if quitting.Load() {
			return
		}
		e.Cancel()
		win.Hide()
	})

	tray := app.SystemTray.New()
	menu := application.NewMenu()
	menu.Add("Open Thought Studio").OnClick(func(*application.Context) {
		win.Show().Focus()
	})
	menu.AddSeparator()
	menu.Add("Quit Thought Studio").OnClick(func(*application.Context) {
		quitting.Store(true)
		app.Quit()
	})
	tray.SetIcon(trayIcon)
	tray.SetMenu(menu)
	tray.SetTooltip("Thought Studio")
	tray.AttachWindow(win)

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
