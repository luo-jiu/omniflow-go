package bootstrap

import (
	"omniflow-go/internal/audit"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/config"
	"omniflow-go/internal/repository"
	"omniflow-go/internal/storage"
	"omniflow-go/internal/transport/http/handler"
	"omniflow-go/internal/usecase"
)

// 由 Go 编译器检查用例包的私有接口，避免为 wire.Bind 导出业务内部类型。
func newUserPreferenceUseCase(repo *repository.UserPreferenceRepository, tx repository.Transactor, sink audit.Sink) *usecase.UserPreferenceUseCase {
	return usecase.NewUserPreferenceUseCase(repo, tx, sink)
}

func newBrowserBookmarkUseCase(repo *repository.BrowserBookmarkRepository, tx repository.Transactor, sink audit.Sink) *usecase.BrowserBookmarkUseCase {
	return usecase.NewBrowserBookmarkUseCase(repo, tx, sink)
}

func newBrowserFileMappingUseCase(repo *repository.BrowserFileMappingRepository, tx repository.Transactor, sink audit.Sink) *usecase.BrowserFileMappingUseCase {
	return usecase.NewBrowserFileMappingUseCase(repo, tx, sink)
}

// Wire 以切片注入可变参数。生产环境只使用当前应用的审计和存储实例。
func auditSinks(sink audit.Sink) []audit.Sink { return []audit.Sink{sink} }

func storageRegistries(registry *storage.StorageRegistry) []*storage.StorageRegistry {
	return []*storage.StorageRegistry{registry}
}

func newStorageConfigHandler(registry *storage.StorageRegistry, cfg *config.Config) *handler.StorageConfigHandler {
	return handler.NewStorageConfigHandler(registry, resolveStorageConfigPath(cfg))
}

// 工作池随唯一的迁移用例启动。返回清理函数，确保先停工作池再关闭存储和数据库。
func newMigrationUseCaseWithWorkers(
	repo *repository.MigrationRepository, registry *storage.StorageRegistry,
	authorizer authz.Authorizer, sink audit.Sink, tx repository.Transactor, cfg *config.Config,
) (*usecase.MigrationUseCase, func()) {
	uc := usecase.NewMigrationUseCase(repo, registry, authorizer, sink, tx, cfg)
	_, stop := usecase.NewMigrationWorkerPool(uc, 0)
	return uc, stop
}
