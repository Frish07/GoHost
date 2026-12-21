package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web/*
var assets embed.FS

func main() {
	bg := flag.Bool("background", false, "Do not open the panel")
	data := flag.String("data", "", "Data directory (optional)")
	flag.Parse()
	if err := run(*bg, *data); err != nil {
		showError(err.Error())
		os.Exit(1)
	}
}
func run(background bool, root string) error {
	if root == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		root = filepath.Join(dir, "GoHost")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return err
	}
	addr := "127.0.0.1:47781"
	tokenPath := filepath.Join(root, "session")
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		// A second launch only opens a verified already-running instance.
		b, e := os.ReadFile(tokenPath)
		if e == nil {
			token := strings.TrimSpace(string(b))
			client := &http.Client{Timeout: 2 * time.Second}
			req, _ := http.NewRequest("GET", "http://"+addr+"/api/health", nil)
			req.Header.Set("X-GoHost-Token", token)
			resp, e := client.Do(req)
			if e == nil {
				resp.Body.Close()
				if resp.StatusCode == 200 {
					openPanel("http://" + addr + "/#" + token)
					return nil
				}
			}
		}
		return fmt.Errorf("GoHost: порт %s уже занят: %w", addr, err)
	}
	defer ln.Close()
	m, err := newManager(root)
	if err != nil {
		return err
	}
	token := randomID() + randomID()
	if err = os.WriteFile(tokenPath, []byte(token), 0600); err != nil {
		return err
	}
	defer os.Remove(tokenPath)
	web, _ := fs.Sub(assets, "web")
	api := newAPI(m, token, addr, web)
	srv := &http.Server{Handler: api, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	done := make(chan struct{})
	var once sync.Once
	quit := func() { once.Do(func() { close(done) }) }
	signalCh := make(chan os.Signal, 1)
	signal.Notify(signalCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signalCh)
	go func() {
		select {
		case <-signalCh:
			quit()
		case <-done:
		}
	}()
	go func() {
		if e := srv.Serve(ln); e != nil && !errors.Is(e, http.ErrServerClosed) {
			quit()
		}
	}()
	for _, p := range m.all() {
		p.mu.Lock()
		start := p.cfg.AutoStart
		p.mu.Unlock()
		if start {
			_ = p.start()
		}
	}
	url := "http://" + addr + "/#" + token
	err = trayLoop(url, background, done, quit)
	quit()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	m.shutdown()
	return err
}
func isWindows() bool { return runtime.GOOS == "windows" }
