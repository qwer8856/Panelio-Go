package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

//go:embed schema.sql
var schema string

//go:embed audit.sql
var auditSchema string

//go:embed operations.sql
var operationsSchema string

//go:embed catalog_v4.sql
var catalogSchema string

//go:embed integrations_v5.sql
var integrationsSchema string

//go:embed integrations_v6.sql
var webhookAuditSchema string

//go:embed integrations_v7.sql
var storageAccessSchema string

//go:embed configuration_v8.sql
var configurationSchema string

//go:embed workflows_v9.sql
var workflowsSchema string

//go:embed workspace_v10.sql
var workspaceSchema string

//go:embed emby_v11.sql
var embySchema string

//go:embed emby_workflow_v12.sql
var embyWorkflowSchema string

//go:embed metadata_v13.sql
var metadataProvidersSchema string

//go:embed strm_v14.sql
var strmGenerationSchema string

//go:embed classification_v15.sql
var classificationSchema string

//go:embed organized_v16.sql
var organizedSchema string

//go:embed scrape_activity_v17.sql
var scrapeActivitySchema string

//go:embed console_logs_v18.sql
var consoleLogsSchema string

//go:embed playback_cache_v19.sql
var playbackCacheSchema string

//go:embed library_presentation_v20.sql
var libraryPresentationSchema string

//go:embed library_operations_v21.sql
var libraryOperationsSchema string

const mediaSchemaVersion = 21

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"serve"}
	}
	if len(args) == 1 && args[0] == "healthcheck" {
		return checkLocalHealth(ctx, os.Getenv("PANELIO_MEDIA_LISTEN"))
	}
	if len(args) == 2 && args[0] == "google-network-check" {
		return googleNetworkCheck(ctx, args[1])
	}
	switch {
	case len(args) == 1 && (args[0] == "migrate" || args[0] == "scan" || args[0] == "serve"):
	case len(args) == 2 && (args[0] == "user-add" || args[0] == "admin-add"):
	default:
		return errors.New("usage: panelio-media [serve | migrate | scan | healthcheck | user-add USERNAME | admin-add USERNAME | google-network-check HOST]")
	}

	dbURL := os.Getenv("PANELIO_MEDIA_DATABASE_URL")
	if dbURL == "" {
		return errors.New("PANELIO_MEDIA_DATABASE_URL is required")
	}
	serverID, err := strconv.ParseInt(os.Getenv("PANELIO_MEDIA_SERVER_ID"), 10, 64)
	if err != nil || serverID <= 0 {
		return errors.New("PANELIO_MEDIA_SERVER_ID must be a positive integer")
	}
	cfg, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		return errors.New("invalid PostgreSQL configuration")
	}
	cfg.MaxConns = 8
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return errors.New("could not configure PostgreSQL pool")
	}
	defer db.Close()

	probeCtx, stopProbe := context.WithTimeout(ctx, 5*time.Second)
	err = db.Ping(probeCtx)
	stopProbe()
	if err != nil {
		return errors.New("could not connect to PostgreSQL")
	}

	switch args[0] {
	case "migrate":
		return migrate(ctx, db, serverID)
	case "user-add", "admin-add":
		return addUser(ctx, db, serverID, args[1], os.Stdin, args[0] == "admin-add")
	}

	rootPath := os.Getenv("PANELIO_MEDIA_ROOT")
	if rootPath == "" {
		return errors.New("PANELIO_MEDIA_ROOT is required")
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return errors.New("could not open the configured media directory")
	}
	defer root.Close()

	if args[0] == "scan" {
		count, err := scanLibrary(ctx, db, root, serverID)
		if err != nil {
			return err
		}
		log.Printf("indexed %d media files", count)
		return nil
	}

	addr := os.Getenv("PANELIO_MEDIA_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:8097"
	}
	api := newMediaAPI(db, root, serverID)
	api.cacheRoot = os.Getenv("PANELIO_MEDIA_CACHE_ROOT")
	if api.cacheRoot == "" {
		api.cacheRoot = "/cache"
	}
	if err = os.MkdirAll(api.cacheRoot, 0700); err != nil {
		return errors.New("could not open cache directory")
	}
	api.tmdb = newTMDBClient(os.Getenv("PANELIO_MEDIA_TMDB_TOKEN"))
	api.publicURL, err = parsePublicURL(os.Getenv("PANELIO_MEDIA_PUBLIC_URL"))
	if err != nil {
		return err
	}
	api.integrations, err = loadIntegrationConfigFromEnv()
	if err != nil {
		return err
	}
	api.integrations.tmdbToken = os.Getenv("PANELIO_MEDIA_TMDB_TOKEN")
	integrationDefaults := api.integrations
	api.integrationDefaults = &integrationDefaults
	api.integrations, err = loadRuntimeIntegrationConfig(ctx, db, serverID, api.integrations)
	if err != nil {
		return err
	}
	if err = validateIntegrationConfig(api.integrations); err != nil {
		return err
	}
	if api.integrations.transferRoot != "" {
		api.transferRoot, err = os.OpenRoot(api.integrations.transferRoot)
		if err != nil {
			return errors.New("could not open configured transfer directory")
		}
		defer api.transferRoot.Close()
	}
	if api.integrations.qbRoot != "" {
		api.qbRoot, err = os.OpenRoot(api.integrations.qbRoot)
		if err != nil {
			return errors.New("could not open configured qBittorrent download directory")
		}
		defer api.qbRoot.Close()
	}
	api.installIntegrationConfig(api.integrations)
	if organizedPath := os.Getenv("PANELIO_MEDIA_ORGANIZED_ROOT"); organizedPath != "" {
		api.organizedRoot, err = os.OpenRoot(organizedPath)
		if err != nil {
			return errors.New("could not open MoviePilot organized directory")
		}
		defer api.organizedRoot.Close()
	}
	if err = api.refreshIntegrationConfig(ctx); err != nil {
		return err
	}
	optimize := os.Getenv("PANELIO_MEDIA_GOOGLE_IP_OPTIMIZE")
	if optimize != "" && optimize != "true" && optimize != "false" {
		return errors.New("PANELIO_MEDIA_GOOGLE_IP_OPTIMIZE must be true or false")
	}
	api.googleNetwork = newGoogleNetwork(optimize == "true")
	defer api.googleNetwork.closeIdleConnections()
	if key := os.Getenv("PANELIO_MEDIA_LINE_KEY"); key != "" {
		if !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`).MatchString(key) {
			return errors.New("invalid media line key")
		}
		api.lineKey = key
	}
	if name := os.Getenv("PANELIO_MEDIA_NODE_NAME"); name != "" {
		api.nodeName = safeLogText(name, 128)
	}
	api.trustedProxies, err = parseTrustedProxies(os.Getenv("PANELIO_MEDIA_TRUSTED_PROXIES"))
	if err != nil {
		return err
	}
	api.secureCookies = os.Getenv("PANELIO_MEDIA_COOKIE_SECURE") != "false"
	api.redis, err = openRedis(os.Getenv("PANELIO_MEDIA_REDIS_URL"))
	if err != nil {
		return err
	}
	if api.redis != nil {
		defer api.redis.Close()
	}
	readyCtx, stopReady := context.WithTimeout(ctx, 5*time.Second)
	err = api.ready(readyCtx)
	stopReady()
	if err != nil {
		return errors.New("media dependencies are unavailable; check schema migration and configured Redis")
	}
	api.webListen = addr
	api.playbackBaseListen = os.Getenv("PANELIO_MEDIA_PLAYBACK_LISTEN")
	playback, _, err := api.playbackConfig(ctx)
	if err != nil || !validPlaybackSettings(playback) {
		return errors.New("could not load playback settings")
	}
	api.playbackListen, err = playbackAddress(api.playbackBaseListen, playback.ListenPort)
	if err != nil {
		return err
	}
	if listenPort(addr) == listenPort(api.playbackListen) {
		return errors.New("management and playback ports must be different")
	}
	workerCtx, stopWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		api.runBackgroundServices(workerCtx)
	}()
	defer func() {
		stopWorker()
		<-workerDone
	}()
	log.Printf("Panelio management listening on %s; Emby playback listening on %s", addr, api.playbackListen)
	return serveMediaListeners(ctx, addr, api.playbackListen, api.managementHandler(), api.playbackHandler())
}

func migrate(ctx context.Context, db *pgxpool.Pool, serverID int64) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tx, err := db.Begin(ctx)
	if err != nil {
		return errors.New("could not start migration")
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(67403391001)"); err != nil {
		return errors.New("could not lock schema migration")
	}
	if _, err := tx.Exec(ctx, `
		CREATE SCHEMA IF NOT EXISTS panelio_media;
		CREATE TABLE IF NOT EXISTS panelio_media.schema_version (
			singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
			version integer NOT NULL
		);
		INSERT INTO panelio_media.schema_version (version)
		VALUES (0) ON CONFLICT (singleton) DO NOTHING`); err != nil {
		return errors.New("could not initialize migration version")
	}
	var version int
	if err := tx.QueryRow(ctx, "SELECT version FROM panelio_media.schema_version").Scan(&version); err != nil {
		return errors.New("could not read migration version")
	}
	if version < 0 || version > mediaSchemaVersion {
		return errors.New("unsupported media schema version")
	}
	steps := []string{schema, auditSchema, operationsSchema, catalogSchema, integrationsSchema, webhookAuditSchema, storageAccessSchema, configurationSchema, workflowsSchema, workspaceSchema, embySchema, embyWorkflowSchema, metadataProvidersSchema, strmGenerationSchema, classificationSchema, organizedSchema, scrapeActivitySchema, consoleLogsSchema, playbackCacheSchema, libraryPresentationSchema, libraryOperationsSchema}
	for version < mediaSchemaVersion {
		if _, err := tx.Exec(ctx, steps[version]); err != nil {
			return fmt.Errorf("could not apply media migration %d: %w", version+1, err)
		}
		version++
		if _, err := tx.Exec(ctx, "UPDATE panelio_media.schema_version SET version = $1", version); err != nil {
			return errors.New("could not record migration version")
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO panelio_media.servers (id) VALUES ($1)
		ON CONFLICT (id) DO NOTHING`, serverID); err != nil {
		return errors.New("could not register media server")
	}
	if _, err := tx.Exec(ctx, `INSERT INTO panelio_media.integration_revisions(server_id) VALUES($1) ON CONFLICT DO NOTHING`, serverID); err != nil {
		return errors.New("could not register integration configuration revision")
	}
	if err := seedTasks(ctx, tx, serverID); err != nil {
		return errors.New("could not register built-in tasks")
	}
	if err := seedCatalog(ctx, tx, serverID); err != nil {
		return errors.New("could not register default library")
	}
	return tx.Commit(ctx)
}

func addUser(ctx context.Context, db *pgxpool.Pool, serverID int64, username string, input io.Reader, admin bool) error {
	if username == "" || username != strings.TrimSpace(username) || len(username) > 128 {
		return errors.New("username must be 1 to 128 bytes, without outer whitespace")
	}
	password, err := io.ReadAll(io.LimitReader(input, 76))
	if err != nil {
		return errors.New("could not read password from standard input")
	}
	password = []byte(strings.TrimSuffix(strings.TrimSuffix(string(password), "\n"), "\r"))
	if len(password) < 12 || len(password) > 72 {
		return errors.New("password must be 12 to 72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword(password, bcrypt.DefaultCost)
	clear(password)
	if err != nil {
		return errors.New("could not hash password")
	}
	tag, err := db.Exec(ctx, `
		INSERT INTO panelio_media.users (server_id, username, password_hash, is_admin)
		VALUES ($1, $2, $3, $4) ON CONFLICT (server_id, username) DO NOTHING`, serverID, username, hash, admin)
	if err != nil {
		return errors.New("could not create media user")
	}
	if tag.RowsAffected() == 0 {
		return errors.New("media username already exists")
	}
	return nil
}
