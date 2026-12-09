package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/joho/godotenv"
	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/campaign"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/shorturl"
	"github.com/lnk.by/shared/service/stats"
	"github.com/lnk.by/shared/service/stats/maxmind"
	"github.com/lnk.by/shared/transport"
)

const (
	accessControlAllowOriginHeader  = "Access-Control-Allow-Origin"
	accessControlAllowMethodsHeader = "Access-Control-Allow-Methods"
	accessControlAllowHeadersHeader = "Access-Control-Allow-Headers"
	authorizationHeader             = "Authorization"
	contentTypeHeader               = "Content-Type"
	retryAfterHeader                = "Retry-After"
)

const contentTypeJSON = "application/json"
const allowAnyOrigin = "*"

const principalContextKey = "principal"

// authenticator validates incoming requests. Configured from AUTH_MODE at startup.
var authenticator auth.Authenticator

// authMiddleware resolves the caller into a Principal and stores it in the gin
// context. A request with no credentials proceeds as anonymous; a request with
// present-but-invalid credentials is rejected with 401 (this is what replaces
// the old unverified-JWT trust).
func authMiddleware(c *gin.Context) {
	p, err := authenticator.Authenticate(c.Request)
	switch {
	case err == nil:
		c.Set(principalContextKey, p)
	case errors.Is(err, auth.ErrNoCredentials):
		c.Set(principalContextKey, auth.Anonymous)
	default:
		slog.Warn("authentication failed", "error", err)
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	c.Next()
}

// principalOf returns the authenticated principal for the request, or anonymous.
func principalOf(c *gin.Context) *auth.Principal {
	if v, ok := c.Get(principalContextKey); ok {
		if p, ok := v.(*auth.Principal); ok {
			return p
		}
	}
	return auth.Anonymous
}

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

func list[K any, T service.Retrievable[K]](c *gin.Context, sql service.ListSQL[T]) {
	listAndTransform(c, sql, func(t T) (T, error) { return t, nil })
}

func listAndTransform[K any, T service.Retrievable[K]](c *gin.Context, sql service.ListSQL[T], transformer func(t T) (T, error)) {
	userID := principalOf(c).UserID()
	offset, err := parseQueryInt(c, "offset", 0)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, err)
		return
	}
	limit, err := parseQueryInt(c, "limit", math.MaxInt32)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, err)
		return
	}
	value, err := service.List(c.Request.Context(), sql, userID, offset, limit, transformer)
	respond(c, http.StatusOK, value, err)
}

func parseQueryInt(c *gin.Context, key string, defaultValue int) (int, error) {
	valStr := c.Query(key)
	if valStr == "" {
		return defaultValue, nil
	}

	val, err := strconv.Atoi(valStr)
	if err != nil {
		return 0, fmt.Errorf("%w: %q is not an integer for %q", service.ErrInvalidInput, valStr, key)
	}

	return val, nil
}

func retrieve[K any, T service.Retrievable[K]](c *gin.Context, sql service.RetrieveSQL[T]) {
	retrieveAndTransform(c, sql, func(t T) (T, error) { return t, nil })
}

func retrieveAndTransform[K any, T service.Retrievable[K]](c *gin.Context, sql service.RetrieveSQL[T], transformer func(t T) (T, error)) {
	value, err := service.Retrieve(c.Request.Context(), sql, c.Param("id"), transformer)
	respond(c, http.StatusOK, value, err)
}

func create[T service.Creatable](c *gin.Context, sql service.CreateSQL[T]) {
	value, err := service.CreateFromReqBody(c.Request.Context(), sql, c.Request.Body)
	respond(c, http.StatusCreated, value, err)
}

func update[K any, T service.Updatable[K]](c *gin.Context, sql service.UpdateSQL[T]) {
	updateAndFinalize(c, sql, func(id K, t T) error { return nil })
}

func updateAndFinalize[K any, T service.Updatable[K]](c *gin.Context, sql service.UpdateSQL[T], finalizer func(id K, t T) error) {
	value, err := service.UpdateFromReqBody(c.Request.Context(), sql, c.Param("id"), c.Request.Body, finalizer)
	respond(c, http.StatusOK, value, err)
}
func deleteEntity[K any, T service.Retrievable[K]](c *gin.Context, sql service.DeleteSQL[T]) {
	deleteEntityAndFinalize(c, sql, func(id K) error { return nil })
}

func deleteEntityAndFinalize[K any, T service.Retrievable[K]](c *gin.Context, sql service.DeleteSQL[T], finalizer func(id K) error) {
	err := service.Delete(c.Request.Context(), sql, c.Param("id"), finalizer)
	respond(c, http.StatusNoContent, nil, err)
}

func respond(c *gin.Context, successStatus int, value any, err error) {
	if err != nil {
		slog.Warn("request failed", "error", err)
	}
	status, body := transport.Respond(successStatus, value, err)
	c.Header(contentTypeHeader, contentTypeJSON)
	c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
	c.String(status, body)
}

func createLandingPage(c *gin.Context) {
	content, err := io.ReadAll(c.Request.Body)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read request body: %w", err))
		return
	}
	page, err := landingpage.CreateLandingPage(c.Request.Context(), string(content), principalOf(c).UserID())
	respond(c, http.StatusCreated, page, err)
}

func createShortURL(c *gin.Context) {
	requestBody, err := io.ReadAll(c.Request.Body)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read request body: %w", err))
		return
	}
	url, err := shorturl.CreateShortURL(c.Request.Context(), requestBody, principalOf(c).UserID())
	respond(c, http.StatusCreated, url, err)
}

// devLogin is mounted only in AUTH_MODE=dev. It finds-or-creates a local customer
// by email and returns a locally-signed token the DevAuthenticator accepts, so the
// full authenticated flow works offline. INSECURE — local development only.
func devLogin(c *gin.Context) {
	var body struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Email == "" {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: email is required", service.ErrValidation))
		return
	}

	id, err := findOrCreateCustomer(c.Request.Context(), body.Email, body.Name)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, err)
		return
	}

	token, err := auth.GenerateDevToken(auth.DevSecret(), id, body.Email, nil, 24*time.Hour)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"accessToken": token, "idToken": token, "sub": id.String(), "email": body.Email})
}

func findOrCreateCustomer(ctx context.Context, email, name string) (uuid.UUID, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	defer conn.Release()

	var id uuid.UUID
	err = conn.QueryRow(ctx, "SELECT id FROM customer WHERE email=$1 AND status='active'", email).Scan(&id)
	switch {
	case err == nil:
		return id, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return uuid.Nil, fmt.Errorf("lookup customer by email: %w", err)
	}

	if name == "" {
		name = email
	}
	payload, _ := json.Marshal(map[string]string{"email": email, "name": name})
	created, err := service.Create(ctx, customer.CreateSQL, payload)
	if err != nil {
		return uuid.Nil, err
	}
	return created.ID, nil
}

var (
	allowedMethods = strings.Join([]string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}, ",")
	allowedHeaders = strings.Join([]string{authorizationHeader, contentTypeHeader}, ",")
)

func corsMiddleware(c *gin.Context) {
	if c.Request.Method != "OPTIONS" {
		c.Next()
		return
	}

	c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
	c.Header(accessControlAllowMethodsHeader, allowedMethods)
	c.Header(accessControlAllowHeadersHeader, allowedHeaders)
	c.AbortWithStatus(http.StatusNoContent)
}

func jsonErrorHandler(c *gin.Context) {
	c.Next()

	if c.Writer.Written() {
		return
	}

	if len(c.Errors) > 0 {
		err := c.Errors[0].Err
		c.JSON(-1, gin.H{"error": err.Error()})
		return
	}

	if c.Writer.Status() >= http.StatusBadRequest {
		c.JSON(c.Writer.Status(), gin.H{"error": http.StatusText(c.Writer.Status())})
	}
}

func redirect(c *gin.Context) {
	key := c.Param("id")
	now := time.Now()
	day := fmt.Sprintf("day%03d", now.YearDay())
	hour := fmt.Sprintf("hour%02d", now.Hour())
	url, err := service.RetrieveValue(c.Request.Context(), shorturl.RetrieveValidSQL, key, day, hour)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}

	if limitExceeded, retryAfter := shorturl.GetLimitExceededMessage(url); limitExceeded != "" {
		c.Header(retryAfterHeader, strconv.Itoa(retryAfter))
		c.JSON(http.StatusTooManyRequests, gin.H{"error": limitExceeded})
		c.Writer.Written()
		return
	}

	if err := sendStatistics(c, key); err != nil {
		slog.Warn("Failed to send stats", "error", err)
	}

	c.Redirect(http.StatusFound, url.Target)
}

func sendStatistics(c *gin.Context, key string) error {
	header := c.Request.Header
	event := stats.Event{
		Key:       key,
		IP:        c.ClientIP(),
		UserAgent: header.Get("user-agent"),
		Referer:   header.Get("referer"),
		Timestamp: time.Now().UTC(),
		Language:  header.Get("accept-language"),
	}
	return stats.Process(c.Request.Context(), event)
}

func run() error {
	var err error
	if authenticator, err = auth.FromEnv(context.Background()); err != nil {
		return fmt.Errorf("failed to configure authenticator: %w", err)
	}

	router := gin.Default()
	router.Use(gin.Recovery(), jsonErrorHandler, corsMiddleware, authMiddleware)

	if os.Getenv("AUTH_MODE") == "dev" {
		slog.Warn("AUTH_MODE=dev enabled — INSECURE local login at POST /dev/login")
		router.POST("/dev/login", devLogin)
	}
	router.RemoveExtraSlash = true

	router.POST("/customers", func(c *gin.Context) { create(c, customer.CreateSQL) })
	router.PUT("/customers/:id", func(c *gin.Context) { update(c, customer.UpdateSQL) })
	router.GET("/customers", func(c *gin.Context) { list(c, customer.ListSQL) })
	router.GET("/customers/:id", func(c *gin.Context) { retrieve(c, customer.RetrieveSQL) })
	router.DELETE("/customers/:id", func(c *gin.Context) { deleteEntity(c, customer.DeleteSQL) })

	router.POST("/organizations", func(c *gin.Context) { create(c, organization.CreateSQL) })
	router.PUT("/organizations/:id", func(c *gin.Context) { update(c, organization.UpdateSQL) })
	router.GET("/organizations", func(c *gin.Context) { list(c, organization.ListSQL) })
	router.GET("/organizations/:id", func(c *gin.Context) { retrieve(c, organization.RetrieveSQL) })
	router.DELETE("/organizations/:id", func(c *gin.Context) { deleteEntity(c, organization.DeleteSQL) })

	router.POST("/campaigns", func(c *gin.Context) { create(c, campaign.CreateSQL) })
	router.PUT("/campaigns/:id", func(c *gin.Context) { update(c, campaign.UpdateSQL) })
	router.GET("/campaigns", func(c *gin.Context) { list(c, campaign.ListSQL) })
	router.GET("/campaigns/:id", func(c *gin.Context) { retrieve(c, campaign.RetrieveSQL) })
	router.DELETE("/campaigns/:id", func(c *gin.Context) { deleteEntity(c, campaign.DeleteSQL) })

	router.POST("/shorturls", func(c *gin.Context) { createShortURL(c) })
	router.PUT("/shorturls/:id", func(c *gin.Context) { update(c, shorturl.UpdateSQL) })
	router.GET("/shorturls", func(c *gin.Context) { list(c, shorturl.ListSQL) })
	router.GET("/shorturls/:id", func(c *gin.Context) { retrieve(c, shorturl.RetrieveSQL) })
	router.DELETE("/shorturls/:id", func(c *gin.Context) { deleteEntity(c, shorturl.DeleteSQL) })

	router.POST("/landingpages", func(c *gin.Context) { createLandingPage(c) })
	router.PUT("/landingpages/:id", func(c *gin.Context) {
		updateAndFinalize(c, landingpage.UpdateSQL, func(id uuid.UUID, p *landingpage.LandingPage) error {
			_, err := landingpage.SetConfiguration(c.Request.Context(), p)
			return err
		})
	})
	router.GET("/landingpages", func(c *gin.Context) {
		listAndTransform(c, landingpage.ListSQL,
			func(p *landingpage.LandingPage) (*landingpage.LandingPage, error) {
				return landingpage.SetConfiguration(c.Request.Context(), p)
			})
	})
	router.GET("/landingpages/:id", func(c *gin.Context) {
		retrieveAndTransform(c, landingpage.RetrieveSQL, func(p *landingpage.LandingPage) (*landingpage.LandingPage, error) {
			return landingpage.SetConfiguration(c.Request.Context(), p)
		})
	})
	router.DELETE("/landingpages/:id", func(c *gin.Context) {
		deleteEntityAndFinalize(c, landingpage.DeleteSQL, func(id uuid.UUID) error { return landingpage.DeleteConfiguration(c.Request.Context(), id) })
	})

	router.GET("/go/:id", redirect)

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
