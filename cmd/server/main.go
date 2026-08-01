package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	bookingv1 "github.com/aniqaqill/learn-redis/api/booking/v1"
	"github.com/aniqaqill/learn-redis/internal/booking"
	"github.com/aniqaqill/learn-redis/internal/config"
	"github.com/aniqaqill/learn-redis/internal/observability"
	"github.com/aniqaqill/learn-redis/internal/platform/postgres"
	"github.com/aniqaqill/learn-redis/internal/platform/redisstore"
	"github.com/aniqaqill/learn-redis/internal/transport/grpcapi"
	"github.com/aniqaqill/learn-redis/internal/transport/httpapi"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := postgres.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.EnsureSchema(ctx); err != nil {
		return err
	}

	redisDB := redisstore.Open(&redis.Options{
		Addr: cfg.RedisAddr, DB: cfg.RedisDB, MaxRetries: -1,
		DialTimeout: 500 * time.Millisecond, DialerRetries: 1, DialerRetryTimeout: 50 * time.Millisecond,
		ReadTimeout: 500 * time.Millisecond, WriteTimeout: 500 * time.Millisecond,
	}, cfg.RedisKeyPrefix)
	defer redisDB.Close()
	if err := redisDB.Ping(ctx); err != nil {
		return err
	}

	metrics := observability.New()
	service := booking.NewService(db, redisDB, metrics, cfg.EventCacheTTL, cfg.IdempotencyTTL, cfg.LockTTL)
	httpServer := &http.Server{
		Addr: cfg.HTTPAddr, Handler: httpapi.New(service, metrics),
		ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second,
	}

	listener, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		return err
	}
	grpcServer := grpc.NewServer(grpc.UnaryInterceptor(grpcapi.UnaryMetrics(metrics)))
	bookingv1.RegisterBookingServiceServer(grpcServer, grpcapi.New(service))
	healthServer := health.NewServer()
	healthServer.SetServingStatus("", healthv1.HealthCheckResponse_SERVING)
	healthv1.RegisterHealthServer(grpcServer, healthServer)

	errorsChannel := make(chan error, 2)
	go func() {
		logger.Info("HTTP server listening", "address", cfg.HTTPAddr)
		if err := httpServer.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errorsChannel <- err
		}
	}()
	go func() {
		logger.Info("gRPC server listening", "address", cfg.GRPCAddr)
		if err := grpcServer.Serve(listener); err != nil {
			errorsChannel <- err
		}
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown requested")
	case err := <-errorsChannel:
		return err
	}

	healthServer.SetServingStatus("", healthv1.HealthCheckResponse_NOT_SERVING)
	grpcServer.GracefulStop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpServer.Shutdown(shutdownCtx)
}
