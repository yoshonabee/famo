package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"famo/internal/agent"
	"famo/internal/server"
	"famo/internal/syncclient"
	"famo/internal/tasks"
	"famo/web"
)

// checkListenAddr refuses non-loopback listen addresses unless allowRemote is
// set, and prints a warning when it is.
func checkListenAddr(addr string, allowRemote bool, warn io.Writer) error {
	if agent.IsLoopbackListenAddr(addr) {
		return nil
	}
	if !allowRemote {
		return fmt.Errorf("refusing to listen on non-loopback address %q; use a loopback IP such as 127.0.0.1:8787, or pass -allow-remote to opt in", addr)
	}
	fmt.Fprintf(warn, "WARNING: listening on non-loopback address %q (-allow-remote). Famo has no authentication. Requests whose Host header is not a loopback name are always rejected, so remote access requires a reverse proxy or tunnel that rewrites the Host header to a loopback name; anyone who can reach that proxy can read and change your data.\n", addr)
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 && os.Args[1] == "sync" {
		if err := syncclient.Command(ctx, os.Args[2:], os.Stdout, "data/famo.db"); err != nil && !errors.Is(err, flag.ErrHelp) {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "cleanup" {
		if err := runCleanup(ctx, os.Args[2:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
			log.Fatal(err)
		}
		return
	}
	for command, run := range map[string]func(context.Context, []string, io.Writer) error{"export": runExport, "import": runImport} {
		if len(os.Args) > 1 && os.Args[1] == command {
			if err := run(ctx, os.Args[2:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
				log.Fatal(err)
			}
			return
		}
	}
	addr := flag.String("addr", "127.0.0.1:8787", "本機監聽位址")
	data := flag.String("db", "data/famo.db", "SQLite 檔案位置")
	allowRemote := flag.Bool("allow-remote", false, "Allow -addr to listen on a non-loopback address")
	dev := flag.Bool("dev", false, "Development mode: also accept requests from the Vite dev server (http://localhost:5173)")
	syncPath := flag.String("sync-config", "", "Sync configuration file")
	flag.Parse()
	if err := checkListenAddr(*addr, *allowRemote, os.Stderr); err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(*data), 0700); err != nil {
		log.Fatal(err)
	}
	store, err := tasks.Open(*data)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()
	if *syncPath != "" {
		cfg, err := syncclient.ReadConfig(*syncPath)
		if err != nil {
			log.Fatal(err)
		}
		runner, err := syncclient.New(ctx, store, cfg, nil)
		if err != nil {
			log.Fatal(err)
		}
		syncCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			runner.Run(syncCtx, func(err error) { log.Printf("Sync: %v", err) })
		}()
		defer func() {
			cancel()
			<-done
		}()
	}
	handler := server.New(store, web.Assets())
	if *dev {
		handler = server.NewDev(store, web.Assets())
	}
	srv := &http.Server{Addr: *addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			log.Print(err)
		}
	}()
	log.Printf("Famo → http://%s（資料：%s）", *addr, *data)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
