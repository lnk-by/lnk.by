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

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/httpapi"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/stats/maxmind"
)

// loadEnv loads server/.env into the process environment. It MUST run before anything reads config
// (auth mode, session secret, mailer, …) — godotenv.Load does not override vars already set in the
// real environment, so OS env still wins.
func loadEnv() error {
	if err := godotenv.Load(); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("failed to load .env: %w", err)
		}
		slog.Info(".env file not found, continuing...")
	}
	return nil
}

func initDbConnection() error {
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
	// Load .env FIRST so AUTH_MODE/SESSION_SECRET/MAIL_* etc. are visible to everything below.
	if err := loadEnv(); err != nil {
		return err
	}

	authenticator, err := auth.FromEnv(context.Background())
	if err != nil {
		return fmt.Errorf("failed to configure authenticator: %w", err)
	}

	router := httpapi.BuildRouter(authenticator)

	// Static assets are server-only; on AWS they are served from S3/CloudFront. On the
	// dev server, tell browsers not to cache them so edits to the console show up on a
	// normal reload (applies only to routes registered below this point).
	router.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-cache"); c.Next() })
	router.Static("/ui", "../ui")
	router.Static("/landingpages/templates", "../landingpages/templates")
	router.Static("/landingpages/conf", "../landingpages/conf")
	_ = os.MkdirAll("../landingpages/images", 0o755)
	router.Static("/landingpages/images", "../landingpages/images")
	_ = os.MkdirAll("../landingpages/pages", 0o755)
	router.Static("/landingpages/pages", "../landingpages/pages")

	if err := initDbConnection(); err != nil {
		return fmt.Errorf("failed to init DB connnection: %w", err)
	}

	// Pick the page store (configuration, uploaded images). On the standalone server the
	// default is the local filesystem under ../landingpages; set PAGE_STORE=s3 to use S3.
	if os.Getenv("PAGE_STORE") == "" && os.Getenv("PAGE_STORE_DIR") == "" {
		_ = os.Setenv("PAGE_STORE_DIR", "..")
	}
	landingpage.InitStoreFromEnv(context.Background())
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
