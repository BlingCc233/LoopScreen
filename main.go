package main

import (
	"embed"
	_ "embed"
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// Wails uses Go's `embed` package to embed the frontend files into the binary.
// Any files in the frontend/dist folder will be embedded into the binary and
// made available to the frontend.
// See https://pkg.go.dev/embed for more information.

//go:embed all:frontend/dist
var assets embed.FS

func init() {
	application.RegisterEvent[MediaItem]("media-selected")
	application.RegisterEvent[[]MediaItem]("playlist-changed")
	application.RegisterEvent[string]("player-command")
}

// main function serves as the application's entry point. It initializes the application, creates a window,
// and starts a goroutine that emits a time-based event every second. It subsequently runs the application and
// logs any error that might occur.
func main() {
	media := NewMediaService()

	// Create a new Wails application by providing the necessary options.
	// Variables 'Name' and 'Description' are for application metadata.
	// 'Assets' configures the asset server with the 'FS' variable pointing to the frontend files.
	// 'Bind' is a list of Go struct instances. The frontend has access to the methods of these instances.
	// 'Mac' options tailor the application when running an macOS.
	app := application.New(application.Options{
		Name:        "VibeScreen",
		Description: "Seamless ambient video loop player",
		Services: []application.Service{
			application.NewService(media),
		},
		Assets: application.AssetOptions{
			Handler:        application.AssetFileServerFS(assets),
			DisableLogging: true,
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		Windows: application.WindowsOptions{
			AdditionalBrowserArgs: []string{
				"--autoplay-policy=no-user-gesture-required",
				"--enable-zero-copy",
				"--ignore-gpu-blocklist",
			},
		},
	})
	media.setEvents(app.Event)

	contextMenu := application.NewContextMenu("player-menu")
	contextMenu.Add("Open Video or Folder").OnClick(func(*application.Context) {
		_ = media.HandleContextCommand(ContextCommand{Command: "open-files"})
	})
	contextMenu.Add("Reveal Current Video").OnClick(func(ctx *application.Context) {
		_ = media.HandleContextCommand(ContextCommand{Command: "reveal", Path: ctx.ContextMenuData()})
	})
	contextMenu.AddSeparator()
	contextMenu.Add("Play / Pause").OnClick(func(*application.Context) {
		_ = media.HandleContextCommand(ContextCommand{Command: "pause-toggle"})
	})
	contextMenu.Add("Mute / Unmute").OnClick(func(*application.Context) {
		_ = media.HandleContextCommand(ContextCommand{Command: "mute-toggle"})
	})
	contextMenu.Add("Previous").OnClick(func(*application.Context) {
		_ = media.HandleContextCommand(ContextCommand{Command: "previous"})
	})
	contextMenu.Add("Next").OnClick(func(*application.Context) {
		_ = media.HandleContextCommand(ContextCommand{Command: "next"})
	})
	contextMenu.AddSeparator()
	contextMenu.Add("Fill Window").OnClick(func(*application.Context) {
		_ = media.HandleContextCommand(ContextCommand{Command: "fit-cover"})
	})
	contextMenu.Add("Fit Entire Video").OnClick(func(*application.Context) {
		_ = media.HandleContextCommand(ContextCommand{Command: "fit-contain"})
	})
	contextMenu.AddSeparator()
	contextMenu.Add("Toggle Fullscreen").OnClick(func(*application.Context) {
		_ = media.HandleContextCommand(ContextCommand{Command: "fullscreen"})
	})
	contextMenu.Add("Minimise").OnClick(func(*application.Context) {
		_ = media.HandleContextCommand(ContextCommand{Command: "minimise"})
	})
	contextMenu.Add("Quit VibeScreen").OnClick(func(*application.Context) {
		_ = media.HandleContextCommand(ContextCommand{Command: "close"})
	})

	// Create a new window with the necessary options.
	// 'Title' is the title of the window.
	// 'Mac' options tailor the window when running on macOS.
	// 'BackgroundColour' is the background colour of the window.
	// 'URL' is the URL that will be loaded into the webview.
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:           "main",
		Title:          "VibeScreen",
		Width:          1280,
		Height:         720,
		MinWidth:       520,
		MinHeight:      320,
		Frameless:      true,
		EnableFileDrop: true,
		BackgroundType: application.BackgroundTypeTransparent,
		Mac: application.MacWindow{
			Backdrop:                     application.MacBackdropTransparent,
			TitleBar:                     application.MacTitleBarHiddenInset,
			InvisibleTitleBarHeight:      44,
			DisableShadow:                false,
			DisableEscapeExitsFullscreen: true,
			WebviewPreferences: application.MacWebviewPreferences{
				FullscreenEnabled: application.Enabled,
			},
		},
		Windows: application.WindowsWindow{
			BackdropType: application.Acrylic,
			Theme:        application.Dark,
		},
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		URL:              "/",
	})
	win.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		files := event.Context().DroppedFiles()
		if len(files) == 0 {
			return
		}
		if _, err := media.OpenPaths(files); err != nil {
			app.Event.Emit("player-command", "drop-error:"+err.Error())
		}
	})
	app.Event.OnApplicationEvent(events.Common.ApplicationOpenedWithFile, func(event *application.ApplicationEvent) {
		filename := event.Context().Filename()
		if filename == "" {
			return
		}
		_, _ = media.OpenPaths([]string{filename})
	})

	// Run the application. This blocks until the application has been exited.
	err := app.Run()

	// If an error occurred while running the application, log it and exit.
	if err != nil {
		log.Fatal(err)
	}
}
