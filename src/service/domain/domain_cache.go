// src/service/domain/domain_cache.go
package domain

import (
	"context"
	"time"

	"apigw/src/cache"
	"apigw/src/core/helpers"
)

// addDomainCache 增量添加域名缓存；分组未加载时回退全量刷新
func addDomainCache(ctx context.Context, groupID, host string) error {
	if cache.GlobalCache.AddDomain(ctx, groupID, host) {
		return nil
	}
	// 分组未加载，回退全量刷新（透传 ctx，保证日志带真实 request_id）
	return helpers.LoadAndRefreshRoute(ctx, cache.GlobalCache)
}

// deleteDomainCache 增量删除域名缓存；分组未加载时回退全量刷新
func deleteDomainCache(ctx context.Context, groupID, host string) error {
	// DeleteDomain 无返回值，分组不在缓存时为空操作；
	// 为与 add 对称，这里在分组不在缓存时回退全量，确保最终一致
	if cache.GlobalCache.HasGroup(ctx, groupID) {
		cache.GlobalCache.DeleteDomain(ctx, groupID, host)
		return nil
	}
	return helpers.LoadAndRefreshRoute(ctx, cache.GlobalCache)
}

// addDomainCacheWithRetry 带有限重试的增量添加
func addDomainCacheWithRetry(ctx context.Context, groupID, host string) error {
	var err error
	for i := 0; i < 3; i++ {
		if err = addDomainCache(ctx, groupID, host); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 50 * time.Millisecond)
	}
	return err
}

// deleteDomainCacheWithRetry 带有限重试的增量删除
func deleteDomainCacheWithRetry(ctx context.Context, groupID, host string) error {
	var err error
	for i := 0; i < 3; i++ {
		if err = deleteDomainCache(ctx, groupID, host); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 50 * time.Millisecond)
	}
	return err
}

// BindDomainCache 绑定域名后刷新缓存（对外入口）
func BindDomainCache(ctx context.Context, groupID, host string) error {
	return addDomainCacheWithRetry(ctx, groupID, host)
}

// UnbindDomainCache 解绑域名后刷新缓存（对外入口）
func UnbindDomainCache(ctx context.Context, groupID, host string) error {
	return deleteDomainCacheWithRetry(ctx, groupID, host)
}
