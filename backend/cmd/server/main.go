// Package main 是 YLReader 后端 Web API 入口：装配 PG 连接池、认证、书源服务、
// 引擎（fetcher/sandbox/parser）与 HTTP 路由。
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/migration"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/pkg/crypto"
	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/service"
)

func main() {
	var err error
	switch {
	case len(os.Args) == 1 || (len(os.Args) == 2 && os.Args[1] == "--browser-v2"):
		err = run()
	case len(os.Args) == 2 && os.Args[1] == "--v2-ready-probe":
		err = v2ReadyProbe()
	case len(os.Args) >= 2 && os.Args[1] == "--v2-reset-password":
		err = resetV2Password(os.Args[2:], os.Stdin, os.Getenv("DATABASE_URL"))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		} else {
			fmt.Fprintln(os.Stdout, "Password replaced; previous sessions revoked")
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: server [--browser-v2|--v2-ready-probe|--v2-reset-password]")
		os.Exit(2)
	}
	if err != nil {
		os.Exit(1)
	}
}

// run starts the YLReader v2 browser-session HTTPS server.
func run() error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	importTimeout, err := parseImportTimeout(os.Getenv("LOCAL_IMPORT_TIMEOUT"))
	if err != nil {
		log.Error("invalid import timeout", "error", err)
		return err
	}
	sandboxCfg, err := parseSandboxConfig(
		os.Getenv("YREADER_SANDBOX_INPUT_LIMIT_MB"),
		os.Getenv("YREADER_SANDBOX_INFLIGHT_MB"),
		os.Getenv("YREADER_SANDBOX_MAX_CONCURRENT"),
	)
	if err != nil {
		log.Error("invalid sandbox configuration", "error", err)
		return err
	}
	env := strings.TrimSpace(os.Getenv("ENVIRONMENT"))
	endpoints, err := v2Entrances()
	if err != nil {
		log.Error("invalid v2 HTTPS configuration", "reason", err.Error())
		return err
	}

	storageDir := strings.TrimSpace(os.Getenv("STORAGE_DIR"))
	sockets := strings.TrimSpace(os.Getenv("YREADER_SANDBOX_SOCKETS"))
	if err := validateRuntimeEnv(env, storageDir, sockets); err != nil {
		log.Error("invalid runtime configuration", "error", err)
		return err
	}

	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		log.Error("DATABASE_URL is required")
		return errors.New("DATABASE_URL is required")
	}

	ctx, cancelRuntime := context.WithCancelCause(context.Background())
	defer cancelRuntime(nil)
	dbCtx, dbCancel := context.WithTimeout(ctx, 5*time.Second)
	pool, err := openPostgresPool(dbCtx, dsn, log)
	dbCancel()
	if err != nil {
		return err
	}
	defer pool.Close()
	// On the single supported LocalFS volume, hold both leases for the
	// entire product lifetime (including job drain). Backups refuse an
	// active instance instead of pretending a PG dump covers its files.
	fileLease, e := storage.V2StorageLease(storageDir, false)
	if e != nil {
		log.Error("v2 storage requires a ready volume outside maintenance")
		return e
	}
	defer fileLease.Close()
	leaseCtx, stopLease := context.WithTimeout(ctx, 5*time.Second)
	holder, e := pool.Acquire(leaseCtx)
	if e != nil {
		stopLease()
		return errors.New("v2 maintenance connection unavailable")
	}
	session := holder.Hijack()
	defer func() {
		end, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = session.Close(end)
	}()
	e = migration.V2Lease(leaseCtx, session, false)
	stopLease()
	if e != nil {
		log.Error("v2 database maintenance in progress")
		return e
	}
	watchCtx, stopWatch := context.WithCancel(ctx)
	watchDone := make(chan struct{})
	defer func() { stopWatch(); <-watchDone }()
	go func() {
		defer close(watchDone)
		if e := migration.WatchV2Lease(watchCtx, session); e != nil {
			log.Error("v2 stopping: database maintenance lease lost")
			cancelRuntime(e)
		}
	}()
	checkSchema := func(c context.Context) error {
		var app bool
		if e := pool.QueryRow(c, "SELECT current_user=session_user AND current_user='ylreader_app' AND NOT pg_catalog.has_schema_privilege(current_user,'public','CREATE')").Scan(&app); e != nil || !app {
			return errors.New("v2 runtime requires the dedicated low-privilege app role")
		}
		_, e := migration.CheckV2(c, pool)
		return e
	}
	schemaCtx, schemaCancel := context.WithTimeout(ctx, 5*time.Second)
	err = checkSchema(schemaCtx)
	schemaCancel()
	if err != nil {
		log.Error("database schema is not ready; migration required", "error", err)
		return err
	}

	// v1.4（ADR-010）：书源 header 信封加密。配置了密钥就必须可解（否则 fail-fast），
	// 未配置则在开发环境降级为明文并告警；生产中必须配置，避免误以为已加密。
	ring, err := crypto.LoadKeyringFromEnv()
	switch {
	case err == nil:
		crypto.SetDefaultKeyring(ring)
		log.Info("book source header encryption enabled", "kid", ring.CurrentKID())
	case errors.Is(err, crypto.ErrNoKey):
		if !isDevelopmentEnv(env) {
			log.Error("YREADER_HEADER_KEY_<KID> is required unless ENVIRONMENT=development")
			return fmt.Errorf("YREADER_HEADER_KEY_<KID> is required unless ENVIRONMENT=development: %w", err)
		}
		log.Warn("book source header encryption disabled; set YREADER_HEADER_KEY_<KID> to enable")
	default:
		log.Error("load header keyring", "error", err)
		return err
	}

	keep := service.DefaultBrowserPersistenceDays
	if raw := os.Getenv("YLREADER_V2_REMEMBER_DAYS"); raw != "" {
		keep, err = strconv.Atoi(raw)
		if err != nil {
			log.Error("invalid v2 session retention")
			return err
		}
	}
	browserSessions, e := service.NewBrowserSessions(pool, keep)
	if e != nil {
		log.Error("invalid v2 browser session configuration")
		return e
	}
	authV2, e := api.NewBrowserAuthWithEntrance(browserSessions, endpoints.primary.entrance)
	if e != nil {
		log.Error("invalid v2 browser origin")
		return e
	}

	// 控制面 Valkey（VALKEY_URL）专职 V2 实例准入绑定与出网限流，不承载正文缓存；
	// 数据面正文缓存走独立的 VALKEY_CACHE_URL（allkeys-lru），未配置时降级为进程内有界 LRU。
	redisAdmission, redisContentCache, err := configureValkey(ctx, env, os.Getenv("VALKEY_URL"), os.Getenv("VALKEY_CACHE_URL"))
	if err != nil {
		return err
	}
	if redisAdmission != nil {
		bindCtx, stopBinding := context.WithTimeout(ctx, 5*time.Second)
		identity, e := migration.CheckV2(bindCtx, pool)
		var pristine bool
		if e == nil {
			e = pool.QueryRow(bindCtx, "SELECT NOT EXISTS(SELECT 1 FROM public.users)").Scan(&pristine)
		}
		if e == nil {
			e = redisAdmission.BindV2Admission(bindCtx, identity.InstanceID, pristine)
		}
		stopBinding()
		if e != nil {
			log.Error("v2 Valkey continuity unavailable; admission remains closed")
			return e
		}
		purgeCtx, stopPurge := context.WithTimeout(ctx, 5*time.Second)
		purged, purgeErr := redisAdmission.PurgeLegacyContentKeys(purgeCtx)
		stopPurge()
		if purgeErr != nil {
			log.Warn("legacy content cache cleanup on admission Valkey incomplete", "purged", purged)
		} else if purged > 0 {
			log.Info("purged legacy content cache keys from admission Valkey", "purged", purged)
		}
	}
	seedUser := strings.TrimSpace(os.Getenv("SEED_USERNAME"))
	seedPass := os.Getenv("SEED_PASSWORD")
	if seedUser != "" && seedPass != "" {
		created, err := browserSessions.SeedAdmin(ctx, seedUser, seedPass)
		if err != nil {
			log.Error("seed user", "error", err)
			return err
		} else if created {
			log.Info("seed user created", "username", seedUser)
		}
	} else {
		log.Warn("SEED_USERNAME/SEED_PASSWORD not set; no seed user will be created")
	}

	var contentCache cache.Cache
	if redisContentCache != nil {
		contentCache = redisContentCache
	} else {
		contentCache = cache.NewMemory()
	}
	var redisPing func(context.Context) error
	if redisAdmission != nil {
		redisPing = func(c context.Context) error {
			if e := redisAdmission.Ping(c); e != nil {
				return e
			}
			return redisAdmission.CheckV2Admission(c)
		}
	} else {
		log.Warn("Valkey not configured; admission uses in-memory limiter and readiness omits Redis")
	}
	var admission fetcher.AdmissionStore = fetcher.NewMemoryAdmission()
	if redisAdmission != nil {
		admission = redisAdmission
	}
	ft := fetcher.New(fetcher.Config{
		DomainLimiter:    fetcher.NewDomainLimiter(admission),
		OnBlockedRequest: api.RecordBlockedRequest,
	})
	sourceImportFetcher := ft.ForSourceImport()
	sandboxCfg.OnEvaluation = api.RecordSandboxEvaluation
	sb := sandbox.New(sandboxCfg, sandboxFetcher{ft: ft})
	var sandboxPing func(context.Context) error
	if sockets != "" {
		paths := strings.Split(sockets, ",")
		for i := range paths {
			paths[i] = strings.TrimSpace(paths[i])
		}
		sb, err = sandbox.NewRemote(sandboxCfg, sandboxFetcher{ft: ft}, paths)
		if err != nil {
			log.Error("isolated sandbox configuration unavailable")
			return err
		}
		err = probeSandboxStartup(ctx, sb.Probe, 5*time.Second, 150*time.Millisecond)
		if err != nil {
			log.Error("isolated sandbox workers unavailable")
			return err
		}
		sandboxPing = sb.Probe
		log.Info("isolated sandbox workers enabled", "workers", len(paths))
	}

	// 本地书库文件存储：非 development 环境已在启动校验中强制非空。
	if storageDir == "" {
		storageDir = filepath.Join(os.TempDir(), "yreader-storage")
		log.Warn("STORAGE_DIR not set; using temp dir", "dir", storageDir)
	}
	storageProvider, err := storage.NewLocalFS(storageDir)
	if err != nil {
		log.Error("init storage", "error", err)
		return err
	}

	// 后台异步任务：WorkerPool 以 DB 为权威队列（FOR UPDATE SKIP LOCKED），
	// Notify 仅降低延迟；shutdownCtx 由信号驱动，退出时 30s 内等待在跑任务收尾。
	shutdownCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	pruneCtx, cancelPrune := context.WithCancel(shutdownCtx)
	pruned := make(chan struct{})
	go func() {
		defer close(pruned)
		browserSessions.RunPruning(pruneCtx, 5*time.Minute, func(err error) {
			if err != nil {
				log.Warn("browser session pruning failed")
			}
		})
	}()
	defer func() { cancelPrune(); <-pruned }()

	tocSvc := service.NewTOCService(pool, ft, sb)
	contentSvc := service.NewContentService(pool, ft, sb, contentCache, storageProvider, log)
	wp := service.NewWorkerPool(pool, 4, log)
	jobSvc := service.NewJobService(pool, contentSvc, wp, log).
		WithTOC(tocSvc).
		WithJobMetric(func(jobType, status string) {
			api.YreaderJobsTotal.WithLabelValues(jobType, status).Inc()
		})
	wp.SetExecuteFunc(jobSvc.ExecuteJob)
	wp.Start(ctx)
	stopAccepting := context.AfterFunc(shutdownCtx, wp.StopAccepting)
	defer stopAccepting()
	var (
		wpShutdownOnce sync.Once
		wpShutdownDone = make(chan struct{})
	)
	shutdownWorkers := func(drainCtx context.Context) {
		wpShutdownOnce.Do(func() {
			defer close(wpShutdownDone)
			wp.Shutdown(drainCtx)
		})
		<-wpShutdownDone
	}
	var (
		drainMu       sync.Mutex
		drainDeadline time.Time
	)
	sharedDrainContext := func() (context.Context, context.CancelFunc) {
		drainMu.Lock()
		if drainDeadline.IsZero() {
			drainDeadline = time.Now().Add(30 * time.Second)
		}
		dl := drainDeadline
		drainMu.Unlock()
		return context.WithDeadline(context.Background(), dl)
	}
	defer func() {
		shutdownTimeout, cancel := sharedDrainContext()
		defer cancel()
		shutdownWorkers(shutdownTimeout)
	}()

	bookSvc := service.NewBookService(pool, storageProvider, log).WithFetcher(ft, sb).WithImportedCovers(true).WithJobNotifier(wp.Notify)
	if os.Getenv("YLREADER_V2_COVER_CACHE") == "1" {
		defer bookSvc.WithCoverCache(shutdownCtx, "/cover-cache", storageDir)()
	}
	srv := api.NewServer(api.Deps{
		Sources:            service.NewSourceService(pool).WithFetcher(sourceImportFetcher),
		Debug:              service.NewDebugService(pool, ft, sb),
		Search:             service.NewSearchService(pool, ft, sb).WithLogger(log).WithSearchDiagnostics(os.Getenv("YLREADER_SEARCH_DIAGNOSTICS") == "1").WithCoverRegistrar(bookSvc.AllowSearchCover),
		Books:              bookSvc,
		Progress:           service.NewProgressService(pool),
		Mapping:            service.NewMappingService(pool),
		Overrides:          service.NewOverrideService(pool).WithContent(contentSvc),
		TOC:                tocSvc,
		Content:            contentSvc,
		Import:             service.NewImportService(pool, storageProvider, log).WithJobNotifier(wp.Notify),
		ImportTimeout:      importTimeout,
		BoundImportStaging: true,
		ReportOverdueJobs:  true,
		Settings:           service.NewSettingsService(pool, log),
		Bookmarks:          service.NewBookmarkService(pool, log),
		ReplaceRules:       service.NewReplaceRuleService(pool, log),
		Jobs:               jobSvc,
		Storage:            storageProvider,
		DBPing:             func(c context.Context) error { return pool.Ping(c) },
		RedisPing:          redisPing,
		SandboxPing:        sandboxPing,
		SchemaPing:         checkSchema,
		Log:                log,
	})

	opsAddr := strings.TrimSpace(os.Getenv("OPS_ADDR"))
	if opsAddr == "" {
		opsAddr = "127.0.0.1:9090"
	}
	host, _, err := net.SplitHostPort(opsAddr)
	if err != nil || (host != "127.0.0.1" && host != "::1") {
		return errors.New("v2 operations listener must remain on loopback")
	}
	opsSrv := &http.Server{
		Addr:              opsAddr,
		Handler:           srv.OpsHandler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	handler := srv.BrowserHandler(authV2)
	root := os.Getenv("YLREADER_V2_STATIC_DIR")
	if root != "" {
		handler, err = v2StaticHandler(root, handler)
		if err != nil {
			log.Error("v2 application shell missing")
			return err
		}
	} else if !isDevelopmentEnv(env) {
		return errors.New("v2 production requires a built Vue shell")
	}
	httpSrv := v2HTTPServer(endpoints.primary, ctx, authV2.AtEntrance(endpoints.primary.entrance, handler))
	var publicHTTP *http.Server
	if endpoints.public != nil {
		ep := *endpoints.public
		publicHTTP = v2HTTPServer(ep, ctx, authV2.AtEntrance(ep.entrance, handler))
	}

	srvCtx, srvCancel := context.WithCancel(shutdownCtx)
	defer srvCancel()
	startWorkerDrain := context.AfterFunc(srvCtx, func() {
		wp.StopAccepting()
		go func() {
			drainCtx, cancel := sharedDrainContext()
			defer cancel()
			shutdownWorkers(drainCtx)
		}()
	})
	defer startWorkerDrain()
	opsErrCh := make(chan error, 1)
	go func() {
		err := serveUntilCanceledWithDrain(srvCtx, opsSrv, opsSrv.ListenAndServe, sharedDrainContext)
		if err != nil {
			srvCancel()
		}
		opsErrCh <- err
	}()

	log.Info("yreader backend listening", "port", port, "ops_addr", opsAddr)
	go endpoints.primary.cert.watch(srvCtx, log, "primary")
	if endpoints.public != nil {
		go endpoints.public.cert.watch(srvCtx, log, "public")
	}
	mainErr := serveV2WithDrain(srvCtx, httpSrv, publicHTTP, sharedDrainContext)
	srvCancel()
	opsErr := <-opsErrCh
	if mainErr != nil {
		log.Error("server exited", "error", mainErr)
		return mainErr
	}
	if opsErr != nil {
		log.Error("ops server exited", "error", opsErr)
		return opsErr
	}
	if e := context.Cause(ctx); e != nil {
		return e
	}
	return nil
}

// Wait for Shutdown to finish draining requests before releasing service dependencies.
func serveUntilCanceled(ctx context.Context, srv *http.Server) error {
	return serveUntilCanceledWith(ctx, srv, srv.ListenAndServe)
}

func serveUntilCanceledWith(ctx context.Context, srv *http.Server, serve func() error) error {
	return serveUntilCanceledWithDrain(ctx, srv, serve, func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 30*time.Second)
	})
}

func serveUntilCanceledWithDrain(ctx context.Context, srv *http.Server, serve func() error, drainContext func() (context.Context, context.CancelFunc)) error {
	done := make(chan error, 1)
	go func() { done <- serve() }()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := drainContext()
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
			<-done
			return err
		}
		<-done
		return nil
	}
}

// sandboxFetcher 把 fetcher.Fetcher 适配为 sandbox.HTTPClient（java.ajax/get/post）。
type sandboxFetcher struct {
	ft *fetcher.Fetcher
}

func (s sandboxFetcher) Do(ctx context.Context, method, rawURL string, body []byte) ([]byte, error) {
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	resp, err := s.ft.Fetch(ctx, method, rawURL, service.ScriptRequestHeaders(ctx, rawURL, body), reader)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// probeSandboxStartup bounds the isolated worker readiness check.
func probeSandboxStartup(ctx context.Context, probe func(context.Context) error, timeout, interval time.Duration) error {
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last error
	for {
		if err := probeCtx.Err(); err != nil {
			if last != nil {
				return last
			}
			return err
		}
		last = probe(probeCtx)
		if last == nil {
			return probeCtx.Err()
		}
		timer := time.NewTimer(interval)
		select {
		case <-probeCtx.Done():
			timer.Stop()
			return last
		case <-timer.C:
		}
	}
}

func openPostgresPool(ctx context.Context, dsn string, log *slog.Logger) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		log.Error("connect postgres", "stage", "parse", "reason", "invalid DATABASE_URL configuration")
		return nil, errors.New("invalid DATABASE_URL configuration")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		log.Error("connect postgres", "stage", "connect", "reason", "postgres pool initialization failed")
		return nil, errors.New("postgres pool initialization failed")
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			log.Error("ping postgres", "stage", "ping", "reason", "postgres ping failed", "cause", context.DeadlineExceeded.Error())
			return nil, fmt.Errorf("postgres ping failed: %w", context.DeadlineExceeded)
		case errors.Is(err, context.Canceled):
			log.Error("ping postgres", "stage", "ping", "reason", "postgres ping failed", "cause", context.Canceled.Error())
			return nil, fmt.Errorf("postgres ping failed: %w", context.Canceled)
		default:
			log.Error("ping postgres", "stage", "ping", "reason", "postgres ping failed")
			return nil, errors.New("postgres ping failed")
		}
	}
	return pool, nil
}

func configureValkey(ctx context.Context, environment, admissionURL, contentURL string) (*cache.Redis, *cache.Redis, error) {
	control, err := cache.ConfiguredRedis(strings.TrimSpace(admissionURL), "", time.Second)
	if err != nil {
		return nil, nil, errors.New("invalid VALKEY_URL configuration")
	}
	if control == nil && !isDevelopmentEnv(environment) {
		return nil, nil, errors.New("VALKEY_URL is required for v2 production")
	}
	content, err := cache.ConfiguredRedis(contentURL, "", time.Second)
	if err != nil {
		return nil, nil, errors.New("invalid VALKEY_CACHE_URL configuration")
	}
	if control != nil && content != nil {
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if cache.RequireSeparateServers(probe, control, content) != nil {
			return nil, nil, errors.New("cannot verify separate VALKEY_URL and VALKEY_CACHE_URL instances")
		}
	}
	return control, content, nil
}
