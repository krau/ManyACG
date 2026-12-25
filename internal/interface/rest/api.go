package rest

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"
	"github.com/goccy/go-json"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/compress"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/etag"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/gofiber/fiber/v3/middleware/logger"
	recoverer "github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/interface/rest/common"
	"github.com/krau/ManyACG/internal/interface/rest/handlers"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared/errs"

	"github.com/samber/oops"
)

type RestApp struct {
	fiberApp        *fiber.App
	adminApp        *fiber.App
	cfg             runtimecfg.RestConfig
	tgbot           common.TelegramBot
	publishJobs     *service.PublishJobManager
	shutdownTimeout time.Duration
}

type RestAppOption func(app *RestApp) error

func WithTelegramBot(bot common.TelegramBot) RestAppOption {
	return func(app *RestApp) error {
		if bot == nil {
			return oops.New("telegram bot is nil")
		}
		app.tgbot = bot
		return nil
	}
}

func WithPublishJobManager(mgr *service.PublishJobManager) RestAppOption {
	return func(app *RestApp) error {
		if mgr == nil {
			return oops.New("publish job manager is nil")
		}
		app.publishJobs = mgr
		return nil
	}
}

const (
	pictureFileRoutePrefix = "/api/v1/picture/file/"
	adminRoutePrefix       = "/api/v1/admin/"
	legacyFetchRoute       = "/api/v1/artwork/fetch"
	legacySendInfoRoute    = "/api/v1/bot/send_artwork_info"
	ssrBypassHeader        = "X-SSR-Bypass"
	adminMaxBodyLimit      = 35 << 20 // 35 MiB to accommodate 32 MiB multipart dedup uploads
)

func isAPIKeyProtectedPath(p string) bool {
	return strings.HasPrefix(p, adminRoutePrefix) || p == legacyFetchRoute || p == legacySendInfoRoute
}

func shouldBypassLimiter(c fiber.Ctx, bypassToken string) bool {
	if bypassToken != "" {
		if got := c.Get(ssrBypassHeader); got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(bypassToken)) == 1 {
			return true
		}
	}
	// Only skip the public IP rate limiter on API-key-protected routes when a key is supplied;
	// RequireAPIKey enforces authentication and quota without querying DB on public routes.
	if isAPIKeyProtectedPath(c.Path()) && common.ExtractAPIKey(c) != "" {
		return true
	}
	if c.Get(fiber.HeaderXForwardedFor) == "" {
		if ip := c.RequestCtx().RemoteIP(); ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
			return true
		}
	}
	return false
}

func newBaseFiberApp(
	cfg runtimecfg.RestConfig,
	serv *service.Service,
	store kvstor.KVStore,
	tgbot common.TelegramBot,
	publishJobs *service.PublishJobManager,
	enablePublicMiddleware bool,
) *fiber.App {
	errHandler := func(c fiber.Ctx, err error) error {
		c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSONCharsetUTF8)
		if e, ok := errors.AsType[*common.Error](err); ok {
			if e.Status == fiber.StatusInternalServerError {
				log.Error("internal server error", "err", err, "url", c.OriginalURL())
			}
			return c.Status(e.Status).JSON(e.Response())
		}
		if fe, ok := errors.AsType[*fiber.Error](err); ok {
			return c.Status(fe.Code).JSON(common.NewError(fe.Code, fe.Message).Response())
		}
		if errors.Is(err, errs.ErrRecordNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(common.NewError(fiber.StatusNotFound, "resource not found").Response())
		}
		log.Error("internal server error", "err", err, "url", c.OriginalURL())
		code := fiber.StatusInternalServerError
		return c.Status(code).JSON(common.NewError(code, "internal server error").Response())
	}

	fiberCfg := fiber.Config{
		JSONEncoder:     json.Marshal,
		JSONDecoder:     json.Unmarshal,
		ErrorHandler:    errHandler,
		StructValidator: NewStructValidator(),
		TrustProxy:      true,
		TrustProxyConfig: fiber.TrustProxyConfig{
			LinkLocal: true,
			Private:   true,
			Loopback:  true,
		},
		ProxyHeader:        fiber.HeaderXForwardedFor,
		EnableIPValidation: true,
	}
	if !enablePublicMiddleware {
		fiberCfg.BodyLimit = adminMaxBodyLimit
	} else {
		// Allow multipart dedup uploads when admin routes are mounted on the main server too.
		fiberCfg.BodyLimit = adminMaxBodyLimit
	}

	fiberApp := fiber.New(fiberCfg)

	fiberApp.State().Set(common.StateKeyConfig, cfg)
	if serv != nil {
		fiberApp.State().Set(common.StateKeyService, serv)
	}
	if store != nil {
		fiberApp.State().Set(common.StateKeyKVStore, store)
	}
	if tgbot != nil {
		fiberApp.State().Set(common.StateKeyTelegramBot, tgbot)
	}
	if publishJobs != nil {
		fiberApp.State().Set(common.StateKeyPublishJobs, publishJobs)
	}

	if enablePublicMiddleware {
		if cfg.Limit.Enable {
			bypassToken := cfg.Limit.BypassToken
			fiberApp.Use(limiter.New(limiter.Config{
				Expiration: time.Duration(cfg.Limit.Expiration) * time.Second,
				Max:        cfg.Limit.Max,
				Next: func(c fiber.Ctx) bool {
					return shouldBypassLimiter(c, bypassToken)
				},
			}))
		}
		fiberApp.Use(cors.New())
		fiberApp.Use(etag.New(etag.Config{
			Next: func(c fiber.Ctx) bool {
				// Picture files are streamed from storage, hashing them would buffer the whole body in memory.
				return strings.HasPrefix(c.Path(), pictureFileRoutePrefix)
			},
		}))
	}

	fiberApp.Use(compress.New())
	fiberApp.Use(recoverer.New())

	loggerCfg := logger.ConfigDefault
	loggerCfg.Format = "${time} | ${status} | ${latency} | ${ip} | ${method} | ${path} | ${queryParams} | ${error}\n"
	fiberApp.Use(logger.New(loggerCfg))

	return fiberApp
}

func New(cfg runtimecfg.RestConfig, app runtimecfg.AppConfig, serv *service.Service, store kvstor.KVStore, opts ...RestAppOption) (*RestApp, error) {
	if err := cfg.Validate(app.IsMain()); err != nil {
		return nil, err
	}
	if (app.IsMain() || app.Capabilities.Has(runtimecfg.CapabilityRead)) && serv == nil {
		return nil, oops.New("service is required for main or read REST routes")
	}
	if app.IsMain() && store == nil {
		return nil, oops.New("KV store is required for main REST routes")
	}

	restApp := &RestApp{
		cfg:             cfg,
		shutdownTimeout: app.ShutdownDuration(),
	}

	for _, opt := range opts {
		if err := opt(restApp); err != nil {
			return nil, oops.Wrapf(err, "applying option")
		}
	}

	separateAdmin := cfg.SeparateAdminListener(app.IsMain())
	hasTelegramBot := restApp.tgbot != nil

	if cfg.Enable {
		restApp.fiberApp = newBaseFiberApp(cfg, serv, store, restApp.tgbot, restApp.publishJobs, true)
		root := restApp.fiberApp.Group("/api/v1")
		// When admin_addr is unset (or matches main addr), mount /api/v1/admin on the main server.
		handlers.Register(root, cfg, app, hasTelegramBot, !separateAdmin)
	}

	if separateAdmin {
		restApp.adminApp = newBaseFiberApp(cfg, serv, store, restApp.tgbot, restApp.publishJobs, false)
		adminRoot := restApp.adminApp.Group("/api/v1/admin")
		handlers.RegisterAdmin(adminRoot, cfg, hasTelegramBot)
	}

	if restApp.fiberApp == nil && restApp.adminApp == nil {
		return nil, oops.New("rest app has neither main nor admin server enabled")
	}

	return restApp, nil
}

func (r *RestApp) MainApp() *fiber.App {
	return r.fiberApp
}

func (r *RestApp) AdminApp() *fiber.App {
	return r.adminApp
}

func warnIfExposedAdminAddr(addr string) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return
	}
	if host == "" {
		log.Warn("admin REST server is listening on all interfaces without IP rate limiting; consider binding loopback or a private network IP", "admin_addr", addr)
		return
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.IsUnspecified() {
		log.Warn("admin REST server is listening on a wildcard address without IP rate limiting; consider binding loopback or a private network IP", "admin_addr", addr)
	}
}

func (r *RestApp) serveFiber(stopCtx context.Context, app *fiber.App, addr, label string) error {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return oops.Wrapf(err, "listen %s on %s", label, addr)
	}
	defer listener.Close()
	// Closing the listener also handles cancellation before Serve registers it.
	stopClosing := context.AfterFunc(stopCtx, func() { _ = listener.Close() })
	defer stopClosing()
	err = app.Listener(listener)
	shutdownErr := app.ShutdownWithTimeout(r.shutdownTimeout)
	switch {
	case errors.Is(shutdownErr, context.DeadlineExceeded):
		log.Warn("REST server did not drain in time, exiting anyway", "server", label, "timeout", r.shutdownTimeout)
		shutdownErr = nil
	case errors.Is(shutdownErr, net.ErrClosed), errors.Is(shutdownErr, fiber.ErrNotRunning):
		shutdownErr = nil
	}
	if errors.Is(err, net.ErrClosed) {
		err = nil
	}
	return errors.Join(err, shutdownErr)
}

func (r *RestApp) Run(stopCtx context.Context) error {
	runCtx, cancel := context.WithCancel(stopCtx)
	defer cancel()

	type serverSpec struct {
		app   *fiber.App
		addr  string
		label string
	}
	var specs []serverSpec
	if r.fiberApp != nil {
		specs = append(specs, serverSpec{app: r.fiberApp, addr: strings.TrimSpace(r.cfg.Addr), label: "public"})
	}
	if r.adminApp != nil {
		adminAddr := strings.TrimSpace(r.cfg.AdminAddr)
		warnIfExposedAdminAddr(adminAddr)
		specs = append(specs, serverSpec{app: r.adminApp, addr: adminAddr, label: "admin"})
	}
	if len(specs) == 1 {
		s := specs[0]
		log.Info("Starting RESTful API server", "server", s.label, "addr", s.addr)
		return r.serveFiber(runCtx, s.app, s.addr, s.label)
	}

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for _, spec := range specs {
		log.Info("Starting RESTful API server", "server", spec.label, "addr", spec.addr)
		wg.Add(1)
		go func(s serverSpec) {
			defer wg.Done()
			if err := r.serveFiber(runCtx, s.app, s.addr, s.label); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
				cancel()
			}
		}(spec)
	}
	wg.Wait()
	return errors.Join(errs...)
}
