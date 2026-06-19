package server

import (
	"context"
	"io/fs"
	"net/http"

	"github.com/vibeearning/grid-worker/internal/agent"
)

type HTTPServer struct {
	srv    *http.Server
	logger *agent.Logger
}

func NewHTTPServer(addr string, loop *agent.Loop, ollama *agent.OllamaClient, gateway *agent.GatewayClient, logger *agent.Logger, version string) *HTTPServer {
	handler := New(loop, ollama, gateway, logger, version)
	return &HTTPServer{
		srv:    &http.Server{Addr: addr, Handler: handler.Routes()},
		logger: logger,
	}
}

func (h *HTTPServer) Start() error {
	h.logger.Info("Local dashboard starting", map[string]interface{}{"addr": h.srv.Addr})
	return h.srv.ListenAndServe()
}

func (h *HTTPServer) Shutdown(ctx context.Context) error {
	return h.srv.Shutdown(ctx)
}

func uiFS() fs.FS {
	return embeddedUI
}
