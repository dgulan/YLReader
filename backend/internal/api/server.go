package api

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/service"
)

// Deps 是构造 API 服务的依赖集合。
type Deps struct {
	Sources            *service.SourceService
	Debug              *service.DebugService
	Search             *service.SearchService
	Books              *service.BookService
	Progress           *service.ProgressService
	Mapping            *service.MappingService
	Overrides          *service.OverrideService
	TOC                *service.TOCService
	Content            *service.ContentService
	Import             LocalImporter
	ImportTimeout      time.Duration
	BoundImportStaging bool
	ReportOverdueJobs  bool
	Settings           *service.SettingsService
	Bookmarks          *service.BookmarkService
	ReplaceRules       *service.ReplaceRuleService
	Jobs               *service.JobService
	Storage            storage.Provider
	DBPing             func(context.Context) error
	RedisPing          func(context.Context) error
	SchemaPing         func(context.Context) error
	SandboxPing        func(context.Context) error
	Log                *slog.Logger
}

// Server 实现全部已冻结的 OpenAPI 操作。
type Server struct {
	Unimplemented

	Sources           *service.SourceService
	Debug             *service.DebugService
	Search            *service.SearchService
	Books             *service.BookService
	Progress          *service.ProgressService
	Mapping           *service.MappingService
	Overrides         *service.OverrideService
	TOC               *service.TOCService
	Content           *service.ContentService
	Import            LocalImporter
	importTimeout     time.Duration
	importStage       chan struct{}
	reportOverdueJobs bool
	Settings          *service.SettingsService
	Bookmarks         *service.BookmarkService
	ReplaceRules      *service.ReplaceRuleService
	Jobs              *service.JobService
	Storage           storage.Provider

	dbPing      func(context.Context) error
	redisPing   func(context.Context) error
	schemaPing  func(context.Context) error
	sandboxPing func(context.Context) error
	log         *slog.Logger

	readyzMu       sync.Mutex
	readyzNow      func() time.Time
	readyzTTL      time.Duration
	readyzCachedAt time.Time
	readyzStatus   int
	readyzChecks   map[string]string
	readyzWait     chan struct{}
}

// NewServer 构造 API Server。
func NewServer(d Deps) *Server {
	if d.ImportTimeout <= 0 {
		d.ImportTimeout = 90 * time.Second
	}
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	var importStage chan struct{}
	if d.BoundImportStaging {
		// One 100 MiB staging file at a time in the 144 MiB v2 temporary filesystem.
		importStage = make(chan struct{}, 1)
	}
	return &Server{
		Sources:           d.Sources,
		Debug:             d.Debug,
		Search:            d.Search,
		Books:             d.Books,
		Progress:          d.Progress,
		Mapping:           d.Mapping,
		Overrides:         d.Overrides,
		TOC:               d.TOC,
		Content:           d.Content,
		Import:            d.Import,
		importTimeout:     d.ImportTimeout,
		importStage:       importStage,
		reportOverdueJobs: d.ReportOverdueJobs,
		Settings:          d.Settings,
		Bookmarks:         d.Bookmarks,
		ReplaceRules:      d.ReplaceRules,
		Jobs:              d.Jobs,
		Storage:           d.Storage,
		dbPing:            d.DBPing,
		redisPing:         d.RedisPing,
		schemaPing:        d.SchemaPing,
		sandboxPing:       d.SandboxPing,
		log:               log,
		readyzNow:         time.Now,
		readyzTTL:         time.Second,
	}
}

// BrowserHandler mounts the product routes behind the v2 same-origin browser
// session boundary. /metrics and /debug/pprof are mounted only on OpsHandler.
func (s *Server) BrowserHandler(auth *BrowserAuth) http.Handler {
	if auth == nil {
		panic("v2 browser auth is required")
	}
	return auth.defaultEntrance(s.handler(auth))
}

func (s *Server) baseRouter() chi.Router {
	r := chi.NewRouter()
	r.Use(securityHeaders)
	r.Use(RequestID)
	r.Use(Logging(s.log))
	r.Use(Recover(s.log))
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		writeErrorCode(w, req, http.StatusNotFound, "not_found")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		writeErrorCode(w, req, http.StatusMethodNotAllowed, "method_not_allowed")
	})
	return r
}

func (s *Server) handler(auth *BrowserAuth) http.Handler {
	r := s.baseRouter()

	r.Group(func(protected chi.Router) {
		protected.Use(func(next http.Handler) http.Handler {
			guard := auth.Handler(next)
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.Method + " " + req.URL.Path {
				case "GET /healthz", "GET /readyz", "GET /api/v1/healthz", "GET /api/v1/readyz":
					next.ServeHTTP(w, req)
				default:
					guard.ServeHTTP(w, req)
				}
			})
		})
		protected.Use(IdempotencyKeyValidation(s.log))
		// Account and session routes are handled directly by BrowserAuth.Handler.
		unreachable := func(w http.ResponseWriter, req *http.Request) {
			writeErrorCode(w, req, http.StatusNotFound, "not_found")
		}
		protected.Post("/api/v1/auth/password", unreachable)
		protected.Post("/api/v1/auth/username", unreachable)
		protected.Post("/api/v1/auth/credentials", unreachable)
		protected.Get("/api/v1/auth/users", unreachable)
		protected.Post("/api/v1/auth/users", unreachable)
		protected.Patch("/api/v1/auth/users/{userId}", unreachable)
		protected.Get("/api/v1/auth/sessions", unreachable)
		protected.Delete("/api/v1/auth/sessions", unreachable)
		protected.Delete("/api/v1/auth/sessions/{deviceSessionId}", unreachable)

		protected.Get("/healthz", s.Healthz)
		protected.Get("/readyz", s.Readyz)
		HandlerWithOptions(s, ChiServerOptions{
			BaseURL:    "/api/v1",
			BaseRouter: protected,
			ErrorHandlerFunc: func(w http.ResponseWriter, req *http.Request, err error) {
				var headerErr *RequiredHeaderError
				if errors.As(err, &headerErr) && strings.EqualFold(headerErr.ParamName, "If-Match") {
					writeErrorCode(w, req, http.StatusPreconditionRequired, "precondition_required")
					return
				}
				writeErrorCode(w, req, http.StatusBadRequest, "validation_error")
			},
		})
		protected.Get("/api/v1/books/{bookId}/cover", s.BookCover)
		protected.Get("/api/v1/search/cover", s.SearchCover)
	})
	return r
}

// OpsHandler 返回仅用于内网/回环运维端口（OPS_ADDR，默认 127.0.0.1:9090）的路由，
// 承载 /metrics 与按 PPROF_ENABLED=true 启用的 /debug/pprof。
func (s *Server) OpsHandler() http.Handler {
	r := chi.NewRouter()
	r.Use(securityHeaders)
	r.Use(Recover(s.log))
	r.Get("/metrics", promhttp.Handler().ServeHTTP)
	if os.Getenv("PPROF_ENABLED") == "true" {
		r.Mount("/debug", middleware.Profiler())
	}
	return r
}

// Healthz 处理 GET /healthz（存活检查）。
func (s *Server) Healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Readyz 检查 PG、已配置的 Redis 及应用结构要求；可选依赖不伪造成功。
func (s *Server) Readyz(w http.ResponseWriter, r *http.Request) {
	status, checks, ok := s.probeReadyz(r.Context())
	if !ok {
		status = http.StatusServiceUnavailable
		checks = map[string]string{"postgres": "fail"}
	}
	// Keep the frozen OpenAPI response shape. Outside the authorized probe
	// this object is always empty and never discloses a component name.
	payload := map[string]any{"status": "ok", "checks": map[string]string{}}
	if e := browserTarget(r); e.auth == nil || e.privateProbe {
		payload["checks"] = checks
	}
	if browserTarget(r).auth != nil {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	if status != http.StatusOK {
		payload["status"] = "degraded"
	}
	writeJSON(w, status, payload)
}

func (s *Server) probeReadyz(reqCtx context.Context) (int, map[string]string, bool) {
	nowFn := s.readyzNow
	if nowFn == nil {
		nowFn = time.Now
	}
	for {
		s.readyzMu.Lock()
		now := nowFn()
		if s.readyzChecks != nil && s.readyzTTL > 0 && now.Sub(s.readyzCachedAt) < s.readyzTTL {
			status, checks := s.readyzStatus, maps.Clone(s.readyzChecks)
			s.readyzMu.Unlock()
			return status, checks, true
		}
		if wait := s.readyzWait; wait != nil {
			s.readyzMu.Unlock()
			select {
			case <-wait:
				continue
			case <-reqCtx.Done():
				return 0, nil, false
			}
		}
		wait := make(chan struct{})
		s.readyzWait = wait
		s.readyzMu.Unlock()

		// Release every waiter even if a dependency panics. The router
		// handles the panic and the next caller can run a fresh probe.
		defer func() {
			s.readyzMu.Lock()
			s.readyzWait = nil
			close(wait)
			s.readyzMu.Unlock()
		}()
		status, checks := s.runReadyzProbe()
		cachedAt := nowFn()

		s.readyzMu.Lock()
		s.readyzStatus = status
		s.readyzChecks = checks
		s.readyzCachedAt = cachedAt
		out := maps.Clone(checks)
		s.readyzMu.Unlock()
		return status, out, true
	}
}

func (s *Server) runReadyzProbe() (int, map[string]string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	checks := map[string]string{"postgres": "fail"}
	status := http.StatusOK
	if s.dbPing == nil || s.dbPing(ctx) != nil {
		status = http.StatusServiceUnavailable
	} else {
		checks["postgres"] = "ok"
	}
	if s.redisPing != nil {
		checks["redis"] = "ok"
		if err := s.redisPing(ctx); err != nil {
			checks["redis"] = "fail"
			status = http.StatusServiceUnavailable
		}
	}
	if s.schemaPing != nil {
		checks["schema"] = "ok"
		if s.schemaPing(ctx) != nil {
			checks["schema"] = "fail"
			status = http.StatusServiceUnavailable
		}
	}
	if s.sandboxPing != nil {
		checks["sandbox"] = "ok"
		if s.sandboxPing(ctx) != nil {
			checks["sandbox"] = "fail"
			status = http.StatusServiceUnavailable
		}
	}
	return status, checks
}

func uuidNil() uuid.UUID { return uuid.Nil }
