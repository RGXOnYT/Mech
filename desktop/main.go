// Command mech is the MechGo desktop GUI.
//
// The window is a WebView2 surface onto the same app, runtime and host the
// app uses. The front end talks to the app over a small JSON API, so
// the same bundle runs in the window and in a plain browser.
//
//	mech.exe                 open the desktop window
//	mech.exe -headless       serve the UI over HTTP instead (for the browser,
//	                         for tests, and for machines without WebView2)
package main

import (
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	headless := flag.Bool("headless", false, "serve the UI over HTTP instead of opening a window")
	addr := flag.String("addr", "127.0.0.1:8749", "address for the headless server")
	flag.Parse()

	app := NewApp()
	if *headless {
		if err := serve(app, *addr); err != nil {
			fmt.Fprintln(os.Stderr, "mech:", err)
			os.Exit(1)
		}
		return
	}

	err := wails.Run(&options.App{
		Title:  "MechGo",
		Width:  1440,
		Height: 900,
		// The window is the design's own frame: the macOS-style titlebar in
		// the page, with working traffic lights. The native Windows title bar
		// would sit above it and read as a second, wrong window.
		//
		// Frameless keeps the Aero shadow and the rounded corners on Windows
		// 11. Resize stays on: Wails puts a 6px hit border around the client
		// area and drives the drag from the page's --wails-draggable regions.
		Frameless: true,
		MinWidth:  420,
		MinHeight: 360,
		AssetServer: &assetserver.Options{
			Assets: assets,
			// Anything the embedded files do not serve falls through to the
			// API, so the window's fetches use the same origin as the page.
			Handler: app.api(),
		},
		BackgroundColour: &options.RGBA{R: 5, G: 8, B: 11, A: 1},
		OnStartup:        app.startup,
		OnShutdown:       app.shutdown,
	})
	if err != nil {
		println("Error:", err.Error())
	}
}

// serve runs the UI and the API over plain HTTP.
func serve(app *App, addr string) error {
	sub, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", app.api())
	mux.Handle("/", http.FileServer(http.FS(sub)))

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	app.startup(nil)
	fmt.Println("mech gui:", "http://"+ln.Addr().String())
	return http.Serve(ln, mux)
}
