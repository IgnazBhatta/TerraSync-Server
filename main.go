package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func main() {
	flag.Parse()

	exe, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	exeDir := filepath.Dir(exe)

	app, err := NewApp(exeDir)
	if err != nil {
		showFatal(err)
		return
	}
	defer app.logs.Close()

	cfg := app.Config()
	addr := cfg.ListenAddr
	if addr == "" {
		addr = "127.0.0.1:8720"
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// Almost always means the app is already running: just show it.
		openBrowser("http://" + addr)
		return
	}

	app.Background()
	app.logs.Infof("Web UI listening on http://%s", addr)
	if cfg.OpenBrowser {
		go func() {
			time.Sleep(700 * time.Millisecond)
			openBrowser("http://" + addr)
		}()
	}

	srv := &http.Server{
		Handler:           app.Routes(),
		ReadHeaderTimeout: 15 * time.Second,
	}
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		app.logs.Errorf("web server stopped: %v", err)
	}
}

func showFatal(err error) {
	dir, derr := appDataDir()
	msg := fmt.Sprintf("TerrariaSync could not start:\n\n%v\n", err)
	if derr == nil {
		p := filepath.Join(dir, "last-error.txt")
		_ = os.WriteFile(p, []byte(msg), 0o644)
		showErrorFile(p)
	}
}
