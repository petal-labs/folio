package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/server"

	"github.com/petal-labs/cortex/v2/pkg/mcpauth"
)

const defaultReadyTimeout = 2 * time.Second

// HTTPServer wraps Folio's MCP server for Streamable HTTP or SSE with:
//   - Unauthenticated /health (liveness) and /ready (storage readiness) probes
//   - Protected MCP endpoints wrapped with Cortex's pkg/mcpauth Origin/CORS & Bearer/OAuth2 middleware
//   - Hot-reloadable authentication via ReloadAuthenticator without dropping active MCP sessions
type HTTPServer struct {
	cfg            mcpauth.RemoteConfig
	httpServer     *http.Server
	rootHandler    http.Handler
	streamableSrv  *mcpgo.StreamableHTTPServer
	sseSrv         *mcpgo.SSEServer
	endpointPath   string
	metadataPath   string
	transportLabel string

	mcpHandler atomic.Pointer[http.Handler]
}

// NewHTTPServer constructs a Folio HTTP/SSE MCP server with /health, /ready,
// and hot-reloadable authentication.
func (s *Server) NewHTTPServer(cfg *mcpauth.RemoteConfig) (*HTTPServer, error) {
	if cfg == nil {
		return nil, fmt.Errorf("RemoteConfig is required")
	}

	transport := strings.ToLower(strings.TrimSpace(cfg.Transport))
	if transport == "" || transport == "streamable-http" {
		transport = "http"
	}

	endpointPath := strings.TrimSpace(cfg.EndpointPath)
	if endpointPath == "" {
		endpointPath = "/mcp"
	}
	if !strings.HasPrefix(endpointPath, "/") {
		endpointPath = "/" + endpointPath
	}
	endpointPath = strings.TrimRight(endpointPath, "/")
	if endpointPath == "" {
		endpointPath = "/"
	}

	metadataPath := endpointPath
	if transport == "sse" {
		metadataPath = "/sse"
	}

	hs := &HTTPServer{
		cfg:            *cfg,
		endpointPath:   endpointPath,
		metadataPath:   metadataPath,
		transportLabel: transport,
	}

	switch transport {
	case "http":
		hs.streamableSrv = mcpgo.NewStreamableHTTPServer(s.mcp,
			mcpgo.WithEndpointPath(endpointPath),
			mcpgo.WithStateLess(cfg.Stateless),
			mcpgo.WithHTTPContextFunc(mcpauth.PropagateHTTPContext),
		)
	case "sse":
		hs.sseSrv = mcpgo.NewSSEServer(s.mcp,
			mcpgo.WithSSEEndpoint("/sse"),
			mcpgo.WithMessageEndpoint("/message"),
			mcpgo.WithKeepAlive(true),
			mcpgo.WithSSEContextFunc(mcpauth.PropagateHTTPContext),
		)
	default:
		return nil, fmt.Errorf("unsupported remote transport %q (supported: http, streamable-http, sse)", cfg.Transport)
	}

	hs.ReloadAuthenticator(cfg.Authenticator)

	topMux := http.NewServeMux()
	topMux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("ok\n"))
		}
	})
	topMux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		checkCtx, cancel := context.WithTimeout(r.Context(), defaultReadyTimeout)
		defer cancel()
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if err := s.engine.Ready(checkCtx); err != nil {
			s.logger.Error("readiness probe failed", "err", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte("not ready\n"))
			}
			return
		}
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("ready\n"))
		}
	})
	topMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		h := hs.mcpHandler.Load()
		if h == nil {
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			return
		}
		(*h).ServeHTTP(w, r)
	})

	hs.rootHandler = topMux
	hs.httpServer = &http.Server{
		Addr:              cfg.Addr,
		Handler:           topMux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	return hs, nil
}

// ReloadAuthenticator atomically swaps the active MCP authenticator and RFC 9728
// metadata routes while keeping the underlying Streamable HTTP / SSE server
// (and any active client sessions) intact.
func (h *HTTPServer) ReloadAuthenticator(authenticator *mcpauth.CompositeAuthenticator) {
	mux := http.NewServeMux()

	if authenticator != nil && authenticator.OAuth2Enabled() {
		mcpauth.MountProtectedResourceMetadata(mux, authenticator.OAuth2Config(), h.metadataPath)
	}

	authWrap := mcpauth.Middleware(authenticator, h.metadataPath)
	switch h.transportLabel {
	case "http":
		mux.Handle(h.endpointPath, authWrap(h.streamableSrv))
	case "sse":
		mux.Handle("/sse", authWrap(h.sseSrv.SSEHandler()))
		mux.Handle("/message", authWrap(h.sseSrv.MessageHandler()))
	}

	var wrapped http.Handler = mcpauth.OriginCORSMiddleware(h.cfg.Addr, h.cfg.AllowedOrigins)(mux)
	if hdr := strings.TrimSpace(h.cfg.RequestIDHeader); hdr != "" {
		wrapped = mcpauth.RequestIDMiddleware(hdr)(wrapped)
	}
	h.mcpHandler.Store(&wrapped)
}

// Handler returns the root HTTP handler (including /health, /ready, and MCP routes).
func (h *HTTPServer) Handler() http.Handler {
	return h.rootHandler
}

// EndpointPath returns the configured MCP HTTP endpoint path (e.g., "/mcp" or "/sse").
func (h *HTTPServer) EndpointPath() string {
	if h.transportLabel == "sse" {
		return "/sse"
	}
	return h.endpointPath
}

// Start begins listening for HTTP or HTTPS traffic. Returns nil on graceful Shutdown.
func (h *HTTPServer) Start() error {
	var err error
	if h.cfg.TLSCertFile != "" && h.cfg.TLSKeyFile != "" {
		err = h.httpServer.ListenAndServeTLS(h.cfg.TLSCertFile, h.cfg.TLSKeyFile)
	} else {
		err = h.httpServer.ListenAndServe()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Shutdown gracefully drains active HTTP requests and closes MCP transport sessions.
func (h *HTTPServer) Shutdown(ctx context.Context) error {
	var errs []error
	if h.httpServer != nil {
		if err := h.httpServer.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errs = append(errs, err)
		}
	}
	if h.streamableSrv != nil {
		if err := h.streamableSrv.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if h.sseSrv != nil {
		if err := h.sseSrv.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
