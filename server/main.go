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
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/httpapi"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/stats/maxmind"
)

// serveSPA makes this one server ALSO serve the built React app (unified deployment). Static files
// under dir are served directly; any other non-API path falls back to index.html so the SPA's
// client-side routes (/login, /auth/callback, …) resolve. Short-URL redirects live under /go, and the
// API under its own prefixes, so the fallback never shadows them. Set SERVE_UI=<dist dir> to enable;
// leave it unset for a split deployment (UI served elsewhere, this process is API-only).
func serveSPA(router *gin.Engine, dir string) {
	// Paths this server owns (API + redirect + docs + landing assets) must 404 as themselves, not the
	// SPA shell. Everything else is a static asset or an SPA route.
	owned := []string{
		"/config", "/me", "/auth", "/dev", "/customers", "/organizations", "/shorturls", "/campaigns",
		"/routers", "/admin", "/entitlements", "/plans", "/settings", "/protections", "/invitations",
		"/superadmins", "/superadmin-invites", "/link-previews", "/page-preview", "/page-templates",
		"/go", "/docs", "/openapi", "/ui", "/images", "/landingpages",
	}
	index := filepath.Join(dir, "index.html")
	router.NoRoute(func(c *gin.Context) {
		p := c.Request.URL.Path
		for _, pre := range owned {
			if p == pre || strings.HasPrefix(p, pre+"/") {
				c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
				return
			}
		}
		if p != "/" { // a real static asset (hashed JS/CSS, favicon, env-config.js)?
			if f := filepath.Join(dir, filepath.Clean("/"+strings.TrimPrefix(p, "/"))); fileExists(f) {
				c.File(f)
				return
			}
		}
		c.File(index) // SPA client route
	})
	slog.Info("serving UI (unified mode)", "dir", dir)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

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

	// Unified deployment: also serve the built React app from SERVE_UI. Unset = split (API only).
	if uiDir := os.Getenv("SERVE_UI"); uiDir != "" {
		serveSPA(router, uiDir)
	}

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
