package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// placeholder is the docker "agent" service: it exists so the deploy pipeline has an
// image to build and health-check at the deployed sha. `--check` is its healthcheck.
func placeholder(args []string) error {
	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}
	if len(args) > 0 && args[0] == "--check" {
		c := http.Client{Timeout: 5 * time.Second}
		res, err := c.Get("http://127.0.0.1:" + port + "/health")
		if err != nil {
			return err
		}
		res.Body.Close()
		if res.StatusCode != 200 {
			return fmt.Errorf("health %d", res.StatusCode)
		}
		return nil
	}
	gitSHA := os.Getenv("GIT_SHA")
	if gitSHA == "" {
		gitSHA = "dev"
	}
	started := time.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "sha": gitSHA, "uptimeSeconds": int(time.Since(started).Seconds())})
	})
	srv := &http.Server{Addr: "0.0.0.0:" + port, Handler: mux}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		srv.Shutdown(context.Background())
	}()
	log.Printf("neopoke agent %s listening on :%s", gitSHA, port)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}
	return nil
}
