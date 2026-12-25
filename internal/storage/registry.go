package storage

import (
	"fmt"
	"log/slog"
	"maps"
	"sort"
	"strings"
	"sync"

	"omniflow-go/internal/config"
)

// StorageRegistry 管理多个命名存储 provider 实例，支持热加载。
type StorageRegistry struct {
	// 文件监听和 HTTP 可同时重载。串行交接实例所有权，创建和清理期间仍允许读取。
	reloadMu     sync.Mutex
	mu           sync.RWMutex
	providers    map[string]ObjectStorage
	cleanups     map[string]func()
	defaultAlias string
	routingRules []config.RoutingRule
	storageCfg   *config.StorageConfig
	factory      ProviderFactory
}

// NewStorageRegistry 创建空的存储注册表。
func NewStorageRegistry() *StorageRegistry {
	return &StorageRegistry{
		providers: make(map[string]ObjectStorage),
		cleanups:  make(map[string]func()),
	}
}

// ProviderConfigByAlias 返回 provider 配置及最终匹配到的别名。
// 优先按别名精确匹配，其次大小写不敏感匹配；仅当 provider 类型唯一时才按类型兼容旧数据。
func (r *StorageRegistry) ProviderConfigByAlias(alias string) (config.ProviderConfig, string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.storageCfg == nil {
		return config.ProviderConfig{}, "", false
	}

	if pcfg, ok := r.storageCfg.Providers[alias]; ok {
		return pcfg, alias, true
	}

	lower := strings.ToLower(strings.TrimSpace(alias))
	if lower == "" {
		return config.ProviderConfig{}, "", false
	}

	for _, key := range sortedProviderAliases(r.storageCfg.Providers) {
		if strings.ToLower(key) == lower {
			return r.storageCfg.Providers[key], key, true
		}
	}

	var matchedAlias string
	var matchedCfg config.ProviderConfig
	for _, key := range sortedProviderAliases(r.storageCfg.Providers) {
		pcfg := r.storageCfg.Providers[key]
		if !strings.EqualFold(pcfg.Type, alias) {
			continue
		}
		if matchedAlias != "" {
			return config.ProviderConfig{}, "", false
		}
		matchedAlias = key
		matchedCfg = pcfg
	}
	if matchedAlias == "" {
		return config.ProviderConfig{}, "", false
	}
	return matchedCfg, matchedAlias, true
}

// GetExact 只接受选定的别名，防止新建文件在配置变化后误用历史兼容匹配。
func (r *StorageRegistry) GetExact(alias string) (ObjectStorage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	store := r.providers[alias]
	if store == nil {
		return nil, fmt.Errorf("%w: %s", ErrProviderUnknown, alias)
	}
	return store, nil
}

// Get 获取指定别名的 provider。依次尝试：精确别名、大小写不敏感别名、按 provider 类型匹配。
// 按类型匹配是为了兼容 storage_objects.provider 列存储的是标准类型值（如 MINIO）而非别名。
func (r *StorageRegistry) Get(alias string) (ObjectStorage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if store, ok := r.providers[alias]; ok {
		return store, nil
	}

	lower := strings.ToLower(alias)
	for _, k := range sortedObjectStorageAliases(r.providers) {
		if strings.ToLower(k) == lower {
			store, ok := r.providers[k]
			if !ok {
				continue
			}
			slog.Warn("storage provider alias case-insensitive fallback (consider migrating DB data)",
				"requested", alias, "matched", k)
			return store, nil
		}
	}

	// 按 provider 类型回退：DB 中存的可能是类型（如 MINIO）而非别名（如 local-minio）
	if r.storageCfg != nil {
		var matchedAlias string
		var matchedStore ObjectStorage
		for _, k := range sortedProviderAliases(r.storageCfg.Providers) {
			pcfg := r.storageCfg.Providers[k]
			if !strings.EqualFold(pcfg.Type, alias) {
				continue
			}
			store, ok := r.providers[k]
			if !ok {
				continue
			}
			if matchedAlias != "" {
				return nil, fmt.Errorf("%w: ambiguous provider type %s", ErrProviderUnknown, alias)
			}
			matchedAlias = k
			matchedStore = store
		}
		if matchedStore != nil {
			return matchedStore, nil
		}
	}

	return nil, fmt.Errorf("%w: %s", ErrProviderUnknown, alias)
}

// Default 获取默认 provider 及其别名。
func (r *StorageRegistry) Default() (ObjectStorage, string, error) {
	r.mu.RLock()
	alias := r.defaultAlias
	r.mu.RUnlock()

	if alias == "" {
		return nil, "", fmt.Errorf("%w: no default provider configured", ErrProviderUnknown)
	}
	store, err := r.Get(alias)
	if err != nil {
		return nil, alias, err
	}
	return store, alias, nil
}

// Resolve 根据文件元信息匹配路由规则，返回目标 provider 和别名。
// 未命中任何规则时回退到默认 provider。
// 若指定了 overrideAlias 则直接使用。
func (r *StorageRegistry) Resolve(fileSize int64, ext string, mimeType string) (ObjectStorage, string, error) {
	r.mu.RLock()
	rules := r.routingRules
	defaultAlias := r.defaultAlias
	r.mu.RUnlock()

	alias := MatchRoutingRules(rules, fileSize, ext, mimeType)
	if alias == "" {
		alias = defaultAlias
	}
	if alias == "" {
		return nil, "", fmt.Errorf("%w: no default provider configured", ErrProviderUnknown)
	}

	store, err := r.Get(alias)
	if err != nil {
		return nil, alias, err
	}
	return store, alias, nil
}

// Reload 使用新配置重新加载 provider 实例。
// 首次装载时传入工厂，之后传 nil 复用上次成功装载的工厂。
// 同名且配置未变的 provider 复用现有实例。
// 返回被移除的旧 provider 别名列表。
func (r *StorageRegistry) Reload(cfg *config.StorageConfig, factory ProviderFactory) ([]string, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()

	newProviders := make(map[string]ObjectStorage, len(cfg.Providers))
	newCleanups := make(map[string]func(), len(cfg.Providers))
	reused := make(map[string]bool, len(cfg.Providers))

	r.mu.RLock()
	oldProviders := r.providers
	oldCleanups := r.cleanups
	oldCfg := r.storageCfg
	if factory == nil {
		factory = r.factory
	}
	r.mu.RUnlock()
	if factory == nil {
		return nil, fmt.Errorf("storage provider factory is not configured")
	}

	for _, alias := range sortedProviderAliases(cfg.Providers) {
		pcfg := cfg.Providers[alias]
		if oldCfg != nil {
			if oldPcfg, ok := oldCfg.Providers[alias]; ok && providerConfigEqual(oldPcfg, pcfg) {
				if store, ok := oldProviders[alias]; ok {
					newProviders[alias] = store
					newCleanups[alias] = oldCleanups[alias]
					reused[alias] = true
					continue
				}
			}
		}

		store, cleanup, err := factory(alias, pcfg)
		if err != nil {
			// 失败只清理本轮创建的实例，原配置和复用实例仍然有效。
			closeUnretainedProviders(newCleanups, reused)
			return nil, fmt.Errorf("create provider %q: %w", alias, err)
		}
		newProviders[alias] = store
		newCleanups[alias] = cleanup
	}

	var removed []string
	for alias := range oldProviders {
		if _, exists := newProviders[alias]; !exists {
			removed = append(removed, alias)
		}
	}

	r.mu.Lock()
	r.providers = newProviders
	r.cleanups = newCleanups
	r.defaultAlias = cfg.DefaultProvider
	r.routingRules = cfg.RoutingRules
	r.storageCfg = cfg
	r.factory = factory
	r.mu.Unlock()

	// 切换成功后再释放被替换或移除的旧实例。同名替换不计入移除列表。
	closeUnretainedProviders(oldCleanups, reused)
	if len(removed) > 0 {
		slog.Info("storage providers removed during reload", "aliases", removed)
	}

	return removed, nil
}

// Aliases 返回当前所有活跃的 provider 别名。
func (r *StorageRegistry) Aliases() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	aliases := make([]string, 0, len(r.providers))
	for k := range r.providers {
		aliases = append(aliases, k)
	}
	return aliases
}

// DefaultAlias 返回当前默认 provider 的别名。
func (r *StorageRegistry) DefaultAlias() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.defaultAlias
}

// RoutingRules 返回当前路由规则的副本。
func (r *StorageRegistry) RoutingRules() []config.RoutingRule {
	r.mu.RLock()
	defer r.mu.RUnlock()

	rules := make([]config.RoutingRule, len(r.routingRules))
	copy(rules, r.routingRules)
	return rules
}

// StorageConfig 返回当前配置快照（密钥脱敏）。
func (r *StorageRegistry) StorageConfig() *config.StorageConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.storageCfg == nil {
		return nil
	}
	masked := r.storageCfg.MaskSecrets()
	return &masked
}

// RawStorageConfig 返回当前配置快照（含密钥，仅限内部写回文件使用）。
func (r *StorageRegistry) RawStorageConfig() *config.StorageConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.storageCfg == nil {
		return nil
	}
	cp := *r.storageCfg
	providers := make(map[string]config.ProviderConfig, len(cp.Providers))
	maps.Copy(providers, cp.Providers)
	cp.Providers = providers
	return &cp
}

// ProviderType 返回指定别名对应的 provider 类型（大写，如 MINIO、S3、LOCAL）。
// 用于写入 storage_objects.provider 列，该列有 CHECK 约束只允许标准类型值。
func (r *StorageRegistry) ProviderType(alias string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.storageCfg == nil {
		return strings.ToUpper(alias)
	}
	if pcfg, ok := r.storageCfg.Providers[alias]; ok {
		return strings.ToUpper(strings.TrimSpace(pcfg.Type))
	}
	lower := strings.ToLower(alias)
	for k, pcfg := range r.storageCfg.Providers {
		if strings.ToLower(k) == lower {
			return strings.ToUpper(strings.TrimSpace(pcfg.Type))
		}
	}
	return strings.ToUpper(alias)
}

// Close 关闭所有 provider 连接。
func (r *StorageRegistry) Close() {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()

	r.mu.Lock()
	cleanups := r.cleanups
	r.providers = make(map[string]ObjectStorage)
	r.cleanups = make(map[string]func())
	r.factory = nil
	r.mu.Unlock()
	closeUnretainedProviders(cleanups, nil)
}

func closeUnretainedProviders(cleanups map[string]func(), reused map[string]bool) {
	for alias, cleanup := range cleanups {
		if !reused[alias] && cleanup != nil {
			cleanup()
		}
	}
}

func providerConfigEqual(a, b config.ProviderConfig) bool {
	return a.Type == b.Type &&
		a.Endpoint == b.Endpoint &&
		a.PublicEndpoint == b.PublicEndpoint &&
		a.AccessKey == b.AccessKey &&
		a.SecretKey == b.SecretKey &&
		a.UseSSL == b.UseSSL &&
		a.Bucket == b.Bucket &&
		a.Region == b.Region
}

func sortedProviderAliases(providers map[string]config.ProviderConfig) []string {
	aliases := make([]string, 0, len(providers))
	for alias := range providers {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	return aliases
}

func sortedObjectStorageAliases(providers map[string]ObjectStorage) []string {
	aliases := make([]string, 0, len(providers))
	for alias := range providers {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	return aliases
}
