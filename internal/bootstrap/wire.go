//go:build wireinject
// +build wireinject

package bootstrap

import (
	"net/http"

	"omniflow-go/internal/app"
	"omniflow-go/internal/audit"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/config"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/server"
	httpHandler "omniflow-go/internal/transport/http/handler"
	httpRouter "omniflow-go/internal/transport/http/router"
	"omniflow-go/internal/usecase"

	"github.com/gin-gonic/gin"
	"github.com/google/wire"
)

// InitializeApplication 装配服务并返回按资源依赖逆序执行的清理函数。
func InitializeApplication(configPath string) (*app.App, func(), error) {
	wire.Build(
		config.Load,
		NewLogger,
		NewDatabase,
		NewRedis,
		NewStorageRegistry,
		auditSinks,
		storageRegistries,
		newStorageConfigHandler,
		authz.NewLibraryUnlocks,
		authz.NewLibraryAuthorizerWithAccessLocks,
		audit.NewLogSink,
		repository.NewObjectStorage,
		wire.Bind(new(authz.Authorizer), new(*authz.LibraryAuthorizer)),
		wire.Bind(new(authz.LibraryAccessLookup), new(*repository.LibraryRepository)),
		wire.Bind(new(audit.Sink), new(*audit.LogSink)),
		wire.Bind(new(http.Handler), new(*gin.Engine)),
		repository.NewSessionRepository,
		repository.NewTransactor,
		repository.NewUserRepository,
		repository.NewUserPreferenceRepository,
		repository.NewLibraryRepository,
		repository.NewNodeRepository,
		repository.NewTagRepository,
		repository.NewBrowserBookmarkRepository,
		repository.NewBrowserFileMappingRepository,
		repository.NewUploadSessionRepository,
		repository.NewMigrationRepository,
		repository.NewResourceMonitorRepository,
		repository.NewResourceMonitorRedisProbeRepository,
		usecase.NewHealthUseCase,
		usecase.NewAuthUseCase,
		usecase.NewUserUseCase,
		newUserPreferenceUseCase,
		usecase.NewLibraryUseCaseWithAccessLocks,
		usecase.NewNodeUseCase,
		usecase.NewDirectoryUseCase,
		usecase.NewUploadSessionUseCaseWithJanitor,
		newMigrationUseCaseWithWorkers,
		usecase.NewResourceMonitorUseCaseWithAuthorizer,
		usecase.NewFileUseCase,
		usecase.NewTagUseCase,
		newBrowserBookmarkUseCase,
		newBrowserFileMappingUseCase,
		httpHandler.NewHealthHandler,
		httpHandler.NewAuthHandler,
		httpHandler.NewUserHandlerWithPreferences,
		httpHandler.NewLibraryHandler,
		httpHandler.NewNodeHandler,
		httpHandler.NewDirectoryHandler,
		httpHandler.NewUploadHandler,
		httpHandler.NewFileHandler,
		httpHandler.NewTagHandler,
		httpHandler.NewBrowserBookmarkHandler,
		httpHandler.NewBrowserFileMappingHandler,
		httpHandler.NewMigrationHandler,
		httpHandler.NewResourceMonitorHandler,
		httpRouter.New,
		server.NewHTTPServer,
		app.New,
	)

	return nil, nil, nil
}
