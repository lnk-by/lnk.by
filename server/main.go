// Command server runs the application as a standalone HTTP server. It builds the shared
// router (package httpapi) — the same one the AWS API lambda runs — adds static-asset
// serving, and listens on :8080.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"

	"github.com/joho/godotenv"
	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/httpapi"
	"github.com/lnk.by/shared/service/stats/maxmind"
)

func initDbConnection() error {
	if err := godotenv.Load(); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("failed to load .env: %w", err)
		}
		slog.Info(".env file not found, continuing...")
	}

	ctx := context.Background()

	if err := db.InitFromEnvironment(ctx); err != nil {
		return fmt.Errorf("failed to init DB: %w", err)
	}

	initScript := os.Getenv("DB_INIT_SCRIPT")
	if initScript != "" {
		if err := db.RunScript(ctx, initScript); err != nil {
			return fmt.Errorf("failed to run SQL script: %w", err)
		}
	}

	return nil
}

func run() error {
	authenticator, err := auth.FromEnv(context.Background())
	if err != nil {
		return fmt.Errorf("failed to configure authenticator: %w", err)
	}

	router := httpapi.BuildRouter(authenticator)

	// Static assets are server-only; on AWS they are served from S3/CloudFront.
	router.Static("/ui", "../ui")
	router.Static("/landingpages/templates", "../landingpages/templates")
	router.Static("/landingpages/conf", "../landingpages/conf")

	if err := initDbConnection(); err != nil {
		return fmt.Errorf("failed to init DB connnection: %w", err)
	}
	if err := maxmind.Init(); err != nil {
		slog.Error("Failed to intialize mixmind", "error", err)
	}

	if err := router.Run(":8080"); err != nil {
		return fmt.Errorf("failed to start server: %w", err)
	}

	return nil
}

func main() {
	if err := run(); err != nil {
		slog.Error("Failed to run server", "error", err.Error())
		os.Exit(1)
	}
}
