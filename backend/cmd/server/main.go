// Package main 是 YLReader 后端 Web API 入口：装配 PG 连接池、认证、书源服务、
// 引擎（fetcher/sandbox/parser）与 HTTP 路由。
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/pkg/crypto"
	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/service"
)

func main() {
	if err := run(); err != nil {
		os.Exit(1)
	}
}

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
	secret := os.Getenv("JWT_SECRET")
	if err := validateJWTSecret(secret, env); err != nil {
		log.Error("invalid JWT_SECRET", "error", err)
		return err
	}
	if len(secret) == 0 {
		ephemeral := make([]byte, 32)
		if _, err := rand.Read(ephemeral); err != nil {
			log.Error("generate development JWT_SECRET", "error", err)
			return err
		}
		secret = base64.RawStdEncoding.EncodeToString(ephemeral)
		log.Warn("JWT_SECRET not set; using ephemeral development secret")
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

	ctx := context.Background()
	dbCtx, dbCancel := context.WithTimeout(ctx, 5*time.Second)
	pool, err := pgxpool.New(dbCtx, dsn)
	if err != nil {
		dbCancel()
		log.Error("connect postgres", "error", err)
		return err
	}
	defer pool.Close()
	if err := pool.Ping(dbCtx); err != nil {
		dbCancel()
		log.Error("ping postgres", "error", err)
		return err
	}
	dbCancel()
	schemaCtx, schemaCancel := context.WithTimeout(ctx, 5*time.Second)
	err = repository.CheckSchema(schemaCtx, pool)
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

	authSvc := service.NewAuthService(pool, []byte(secret), service.DefaultAccessTTL, 30*24*time.Hour)

	seedUser := strings.TrimSpace(os.Getenv("SEED_USERNAME"))
	seedPass := os.Getenv("SEED_PASSWORD")
	if seedUser != "" && seedPass != "" {
		created, err := authSvc.EnsureSeedUser(ctx, seedUser, seedPass)
		if err != nil {
			log.Error("seed user", "error", err)
			return err
		} else if created {
			log.Info("seed user created", "username", seedUser)
		}
	} else {
		log.Warn("SEED_USERNAME/SEED_PASSWORD not set; no seed user will be created")
	}

	// 缓存与就绪探针共享一个 Redis 客户端，避免双配置探测错位。
	var contentCache cache.Cache
	redisCache, err := cache.ConfiguredRedis(os.Getenv("REDIS_URL"), os.Getenv("REDIS_ADDR"), time.Second)
	if err != nil {
		log.Error("invalid Redis configuration", "error", err)
		return err
	}
	var redisPing func(context.Context) error
	if redisCache != nil {
		contentCache = redisCache
		redisPing = redisCache.Ping
	} else {
		log.Warn("Redis not configured; content cache falls back to in-memory and readiness omits Redis")
		contentCache = cache.NewMemory()
	}
	var admission fetcher.AdmissionStore = fetcher.NewMemoryAdmission()
	if redisCache != nil {
		admission = redisCache
	}
	ft := fetcher.New(fetcher.Config{
		DomainLimiter:    fetcher.NewDomainLimiter(admission),
		OnBlockedRequest: api.RecordBlockedRequest,
	})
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
		probeCtx, probeCancel := context.WithTimeout(ctx, 5*time.Second)
		err = sb.Probe(probeCtx)
		probeCancel()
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
	shutdownCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	tocSvc := service.NewTOCService(pool, ft, sb)
	contentSvc := service.NewContentService(pool, ft, sb, contentCache, storageProvider, log)
	wp := service.NewWorkerPool(pool, 4, log)
	jobSvc := service.NewJobService(pool, contentSvc, wp, log).
		WithTOC(tocSvc).
		WithJobMetric(func(jobType, status string) {
			api.YreaderJobsTotal.WithLabelValues(jobType, status).Inc()
		})
	wp.SetExecuteFunc(jobSvc.ExecuteJob)
	wp.Start(shutdownCtx)
	defer func() {
		shutdownTimeout, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		wp.Shutdown(shutdownTimeout)
	}()

	srv := api.NewServer(api.Deps{
		Auth:          authSvc,
		Sources:       service.NewSourceService(pool).WithFetcher(ft),
		Debug:         service.NewDebugService(pool, ft, sb),
		Search:        service.NewSearchService(pool, ft, sb).WithLogger(log),
		Books:         service.NewBookService(pool, storageProvider, log).WithFetcher(ft, sb),
		Progress:      service.NewProgressService(pool),
		Mapping:       service.NewMappingService(pool),
		Overrides:     service.NewOverrideService(pool).WithContent(contentSvc),
		TOC:           tocSvc,
		Content:       contentSvc,
		Import:        service.NewImportService(pool, storageProvider, log),
		ImportTimeout: importTimeout,
		Settings:      service.NewSettingsService(pool, log),
		Bookmarks:     service.NewBookmarkService(pool, log),
		ReplaceRules:  service.NewReplaceRuleService(pool, log),
		Jobs:          jobSvc,
		Storage:       storageProvider,
		DBPing:        func(c context.Context) error { return pool.Ping(c) },
		RedisPing:     redisPing,
		SandboxPing:   sandboxPing,
		SchemaPing:    func(c context.Context) error { return repository.CheckSchema(c, pool) },
		Log:           log,
	})

	opsAddr := strings.TrimSpace(os.Getenv("OPS_ADDR"))
	if opsAddr == "" {
		opsAddr = "127.0.0.1:9090"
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
	httpSrv := &http.Server{
		Addr:              ":" + port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	srvCtx, srvCancel := context.WithCancel(shutdownCtx)
	defer srvCancel()
	opsErrCh := make(chan error, 1)
	go func() {
		err := serveUntilCanceled(srvCtx, opsSrv)
		if err != nil {
			srvCancel()
		}
		opsErrCh <- err
	}()

	log.Info("yreader backend listening", "port", port, "ops_addr", opsAddr)
	mainErr := serveUntilCanceled(srvCtx, httpSrv)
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
	return nil
}

// Wait for Shutdown to finish draining requests before releasing service dependencies.
func serveUntilCanceled(ctx context.Context, srv *http.Server) error {
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	resp, err := s.ft.Fetch(ctx, method, rawURL, nil, reader)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}
