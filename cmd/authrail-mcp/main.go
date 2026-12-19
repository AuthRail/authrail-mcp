package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/AuthRail/authrail-mcp/internal/config"
	"github.com/AuthRail/authrail-mcp/internal/healthprobe"
	"github.com/AuthRail/authrail-mcp/internal/mcpserver"
	"github.com/AuthRail/authrail-mcp/internal/serviceauth"
	"github.com/AuthRail/authrail-mcp/internal/telemetry"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "health" {
		if healthprobe.Run("http://127.0.0.1:3016/health/ready") != nil {
			os.Exit(1)
		}
		return
	}
	settings, err := config.Load(os.Args[1:])
	if err != nil {
		slog.Error("Invalid MCP configuration", "error", err)
		os.Exit(1)
	}
	token := settings.ServiceToken
	if settings.ServiceTokenFile != "" {
		token, err = readCredential(settings.ServiceTokenFile)
		if err != nil {
			slog.Error("Cannot load private service credential")
			os.Exit(1)
		}
	}
	var signer *serviceauth.Signer
	if key := os.Getenv("SERVICE_SIGNING_KEY_ARN"); key != "" {
		signer, err = serviceauth.New(context.Background(), "authrail-mcp", key)
		if err != nil {
			slog.Error("Invalid MCP signing configuration")
			os.Exit(1)
		}
	}
	backend, err := mcpserver.NewBackend(mcpserver.Config{Signer: signer, APIURL: settings.APIURL, ResourceURL: settings.ResourceURL, AuthorizationServerURL: settings.AuthorizationServerURL, ServiceToken: token, AllowLoopback: settings.AllowLoopback, TrustedAPIOrigin: settings.TrustedAPIOrigin})
	if err != nil {
		slog.Error("Invalid MCP configuration", "error", err)
		os.Exit(1)
	}
	shutdownTelemetry := telemetry.Start(context.Background(), "authrail-mcp")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := shutdownTelemetry(ctx); err != nil {
			slog.Warn("Telemetry shutdown did not complete")
		}
	}()
	server := &http.Server{Addr: settings.Listen, Handler: telemetry.HTTP("mcp.request", mcpserver.Handler(backend)), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	slog.Info("AuthRail MCP listening", "address", settings.Listen)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("MCP listener failed")
		os.Exit(1)
	}
	<-drained
}
func readCredential(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 8192 {
		return "", errors.New("credential file must be private")
	}
	data := make([]byte, 8193)
	n, err := file.Read(data)
	if err != nil {
		return "", err
	}
	token := strings.TrimSuffix(strings.TrimSuffix(string(data[:n]), "\n"), "\r")
	if len(token) < 32 || strings.ContainsAny(token, "\r\n\x00 ") {
		return "", errors.New("invalid credential")
	}
	return token, nil
}
