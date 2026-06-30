package server

import (
	"context"
	"io/fs"
	"net"
	"net/http"

	"github.com/vibeearning/grid-worker/internal/agent"
)

type HTTPServer struct {
	srv *http.Server
}

func NewHTTPServer(loop *agent.Loop, ollama *agent.OllamaClient, gateway *agent.GatewayClient, version string) *HTTPServer {
	handler := New(loop, ollama, gateway, version)
	return &HTTPServer{srv: &http.Server{Handler: handler.Routes()}}
}

// Serve binds to the provided listener so the caller controls the bound port.
func (h *HTTPServer) Serve(ln net.Listener) error {
	return h.srv.Serve(ln)
}

func (h *HTTPServer) Shutdown(ctx context.Context) error {
	return h.srv.Shutdown(ctx)
}

func uiFS() fs.FS {
	return embeddedUI
}
