package server

import (
	"context"
	"io/fs"
	"net"
	"net/http"

	"github.com/vibeearning/grid-worker/internal/agent"
)

type HTTPServer struct {
	srv    *http.Server
	logger *agent.Logger
}

func NewHTTPServer(loop *agent.Loop, ollama *agent.OllamaClient, gateway *agent.GatewayClient, logger *agent.Logger, version string) *HTTPServer {
	handler := New(loop, ollama, gateway, logger, version)
	return &HTTPServer{
		srv:    &http.Server{Handler: handler.Routes()},
		logger: logger,
	}
}

// Serve binds to the provided listener. Use this instead of Start so the
// caller controls which port was actually bound.
func (h *HTTPServer) Serve(ln net.Listener) error {
	return h.srv.Serve(ln)
}

func (h *HTTPServer) Shutdown(ctx context.Context) error {
	return h.srv.Shutdown(ctx)
}

func uiFS() fs.FS {
	return embeddedUI
}
