package main

import (
	"context"
	"log"

	"github.com/darrel26/go-service-k8s/internal/config"
	"github.com/darrel26/go-service-k8s/internal/grace"
	"github.com/darrel26/go-service-k8s/internal/server"
)

func main() {
	cfg, err := config.InitConfig()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	tp, err := server.InitTracer(context.Background())
	if err != nil {
		log.Fatalf("init tracer: %v", err)
	}

	httpServer := server.NewHTTP(
		server.NewRouter(),
		&cfg.HTTP,
	)

	app := grace.New(cfg.Grace.ShutDownTimeout, httpServer, server.NewTracerServer(tp))
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}

	log.Println("server exited gracefully")
}
