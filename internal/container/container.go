package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"google.golang.org/grpc"

	"github.com/larkovsasha/course-go/internal/config"
	"github.com/larkovsasha/course-go/internal/consumer/tripcommands"
	"github.com/larkovsasha/course-go/internal/gateway/push"
	grpcserver "github.com/larkovsasha/course-go/internal/grpc"
	grpctrip "github.com/larkovsasha/course-go/internal/grpc/trip"
	"github.com/larkovsasha/course-go/internal/http/health"
	"github.com/larkovsasha/course-go/internal/http/router"
	createhandler "github.com/larkovsasha/course-go/internal/http/trip/create"
	finishhandler "github.com/larkovsasha/course-go/internal/http/trip/finish"
	gethandler "github.com/larkovsasha/course-go/internal/http/trip/get"
	createpositionhandler "github.com/larkovsasha/course-go/internal/http/trip/positioncreate"
	listpositionshandler "github.com/larkovsasha/course-go/internal/http/trip/positionlist"
	"github.com/larkovsasha/course-go/internal/infra/kafka"
	"github.com/larkovsasha/course-go/internal/infra/postgres"
	"github.com/larkovsasha/course-go/internal/infra/postgres/transaction"
	"github.com/larkovsasha/course-go/internal/infra/telemetry"
	triprepository "github.com/larkovsasha/course-go/internal/repository/trip"
	"github.com/larkovsasha/course-go/internal/stream/trippositions"
	createusecase "github.com/larkovsasha/course-go/internal/usecase/trip/create"
	finishusecase "github.com/larkovsasha/course-go/internal/usecase/trip/finish"
	getusecase "github.com/larkovsasha/course-go/internal/usecase/trip/get"
	createpositionusecase "github.com/larkovsasha/course-go/internal/usecase/trip/positioncreate"
	listpositionsusecase "github.com/larkovsasha/course-go/internal/usecase/trip/positionlist"
	"github.com/larkovsasha/course-go/internal/worker/idempotencycleanup"
	"github.com/larkovsasha/course-go/internal/worker/positions"
)

type Container struct {
	server          *http.Server
	grpcServer      *grpc.Server
	grpcAddr        string
	runCleanup      func(context.Context)
	runPositions    func(context.Context, context.Context)
	runCommands     func(context.Context, context.Context)
	stopStreams     func()
	closeResources  func(context.Context)
	logger          *slog.Logger
	shutdownTimeout time.Duration
}

func New(ctx context.Context, cfg *config.Config) (*Container, error) {
	serviceTelemetry, err := telemetry.New(ctx, cfg)
	if err != nil {
		return nil, err
	}

	pgxTracer, err := telemetry.NewPGXTracer(
		serviceTelemetry.TracerProvider,
		serviceTelemetry.MeterProvider,
	)
	if err != nil {
		_ = serviceTelemetry.Shutdown(ctx)
		return nil, err
	}

	pool, err := postgres.NewPool(ctx, cfg, pgxTracer)
	if err != nil {
		_ = serviceTelemetry.Shutdown(ctx)
		return nil, err
	}

	tripRepo := triprepository.NewRepository(pool, cfg.DatabaseQueryTimeout)
	historyRepo := triprepository.NewHistoryRepository(pool, cfg.DatabaseQueryTimeout)
	idempotencyRepo := triprepository.NewIdempotencyRepository(pool, cfg.DatabaseQueryTimeout)
	txManager := transaction.NewManager(pool, cfg.DatabaseQueryTimeout)
	tripMetrics, err := telemetry.NewTripMetrics(serviceTelemetry.MeterProvider, tripRepo)
	if err != nil {
		pool.Close()
		_ = serviceTelemetry.Shutdown(ctx)
		return nil, err
	}
	closeTripResources := func(ctx context.Context) {
		if err := errors.Join(tripMetrics.Close(), serviceTelemetry.Shutdown(ctx)); err != nil {
			serviceTelemetry.Logger.ErrorContext(ctx, "stop telemetry", "error", err)
		}
		pool.Close()
	}
	httpMetrics, err := telemetry.NewHTTPMetrics(serviceTelemetry.MeterProvider)
	if err != nil {
		closeTripResources(ctx)
		return nil, err
	}
	positionMetrics, err := telemetry.NewPositionMetrics(serviceTelemetry.MeterProvider)
	if err != nil {
		closeTripResources(ctx)
		return nil, err
	}
	positionConfig := &cfg.Positions
	pushGateway, closePush, err := newPositionGateway(positionConfig, serviceTelemetry)
	if err != nil {
		closeTripResources(ctx)
		return nil, err
	}
	positionPool := positions.New(positions.Settings{
		CheckInterval:  positionConfig.CheckInterval,
		StaleAfter:     positionConfig.StaleAfter,
		RequestTimeout: positionConfig.PushRequestTimeout,
		Workers:        positionConfig.Workers,
		QueueSize:      positionConfig.QueueSize,
		ScanBatchSize:  positionConfig.ScanBatchSize,
	}, tripRepo, pushGateway, positionMetrics, serviceTelemetry.TracerProvider.Tracer("trip-service/positions"), serviceTelemetry.Logger)
	positionRegistration, err := positionMetrics.ObservePool(positionPool)
	if err != nil {
		closePush(ctx)
		closeTripResources(ctx)
		return nil, fmt.Errorf("observe position pool: %w", err)
	}
	closePositionResources := func(ctx context.Context) {
		closePush(ctx)
		if err := positionRegistration.Unregister(); err != nil {
			serviceTelemetry.Logger.ErrorContext(ctx, "stop position metrics", "error", err)
		}
		closeTripResources(ctx)
	}

	createUsecase := createusecase.New(
		tripRepo,
		historyRepo,
		idempotencyRepo,
		txManager,
		tripMetrics,
		serviceTelemetry.Logger,
		cfg.IdempotencyTTL,
	)
	kafkaTracer := serviceTelemetry.TracerProvider.Tracer("trip-service/kafka")
	kafkaMeter := serviceTelemetry.MeterProvider.Meter("trip-service/kafka")
	producer, err := kafka.NewProducer(cfg.Events.Brokers, cfg.Events.TripEventsTopic, kafkaTracer, kafkaMeter)
	if err != nil {
		closePositionResources(ctx)
		return nil, err
	}
	inbox := triprepository.NewCommandInbox(pool, cfg.DatabaseQueryTimeout)
	commands := tripcommands.New(createusecase.NewCommand(createUsecase, inbox))
	consumer, err := kafka.NewConsumer(cfg.Events, commands, producer, serviceTelemetry.Logger, kafkaTracer, kafkaMeter)
	if err != nil {
		producer.Close()
		closePositionResources(ctx)
		return nil, err
	}
	closeResources := func(ctx context.Context) {
		consumer.Close()
		producer.Close()
		closePositionResources(ctx)
	}
	getUsecase := getusecase.New(tripRepo)
	positionStreams := trippositions.New(16)
	finishUsecase := positionStreams.ObserveFinishes(finishusecase.New(tripRepo, historyRepo, txManager, tripMetrics, serviceTelemetry.Logger, producer))
	createPosition := positionStreams.ObservePositions(createpositionusecase.New(tripRepo, txManager, positionPool, tripMetrics, time.Now))
	listPositions := listpositionsusecase.New(tripRepo)

	createHandler := createhandler.NewHandler(createUsecase, serviceTelemetry.Logger)
	getHandler := gethandler.NewHandler(getUsecase, serviceTelemetry.Logger)
	finishHandler := finishhandler.NewHandler(finishUsecase, serviceTelemetry.Logger)
	createPositionHandler := createpositionhandler.NewHandler(createPosition, serviceTelemetry.Logger)
	listPositionsHandler := listpositionshandler.NewHandler(listPositions, serviceTelemetry.Logger)
	healthHandler := health.NewHandler(pool, cfg.DatabaseQueryTimeout, serviceTelemetry.Logger)
	httpHandler := router.NewHandler(
		createHandler, getHandler, finishHandler, healthHandler, createPositionHandler, listPositionsHandler,
	)
	grpcService := grpctrip.New(createUsecase, getUsecase, finishUsecase, createPosition, listPositions, serviceTelemetry.Logger, positionStreams)
	grpcServer, err := grpcserver.New(grpcService, serviceTelemetry.Logger,
		serviceTelemetry.TracerProvider.Tracer("trip-service/grpc"), serviceTelemetry.MeterProvider.Meter("trip-service/grpc"))
	if err != nil {
		closeResources(ctx)
		return nil, err
	}

	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           router.New(httpHandler, serviceTelemetry.Logger, httpMetrics),
		ReadTimeout:       cfg.HTTPReadTimeout,
		ReadHeaderTimeout: cfg.HTTPReadHeaderTimeout,
		WriteTimeout:      cfg.HTTPWriteTimeout,
		IdleTimeout:       cfg.HTTPIdleTimeout,
	}

	cleanup := idempotencycleanup.New(idempotencyRepo, cfg.IdempotencyTTLCleanupInterval, serviceTelemetry.Logger)
	return &Container{
		server:          server,
		grpcServer:      grpcServer,
		grpcAddr:        cfg.GRPCAddr,
		runCleanup:      cleanup.Run,
		runPositions:    positionPool.Run,
		runCommands:     consumer.Run,
		stopStreams:     positionStreams.Close,
		closeResources:  closeResources,
		logger:          serviceTelemetry.Logger,
		shutdownTimeout: cfg.ShutdownTimeout,
	}, nil
}

func newPositionGateway(cfg *config.PositionsConfig, serviceTelemetry *telemetry.Telemetry) (positions.PushGateway, func(context.Context), error) {
	if cfg.PushGRPCAddr == "" {
		gateway := push.New(*cfg.PushHTTPURL, cfg.PushRequestTimeout)
		return gateway, func(context.Context) { gateway.CloseIdleConnections() }, nil
	}
	gateway, err := push.NewGRPC(cfg.PushGRPCAddr, cfg.PushRequestTimeout,
		serviceTelemetry.TracerProvider.Tracer("trip-service/push"), serviceTelemetry.MeterProvider.Meter("trip-service/push"))
	if err != nil {
		return nil, nil, err
	}
	return gateway, func(ctx context.Context) {
		if err := gateway.Close(); err != nil {
			serviceTelemetry.Logger.ErrorContext(ctx, "close Push Service connection", "error", err)
		}
	}, nil
}
