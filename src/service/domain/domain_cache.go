// src/service/domain/domain_cache.go
package domain

import (
	"time"

	"apigw/src/cache"
	"apigw/src/core/helpers"
)

// addDomainCache 增量添加域名缓存；分组未加载时回退全量刷新
func addDomainCache(groupID, host string) error {
	if cache.GlobalCache.AddDomain(groupID, host) {
		return nil
	}
	// 分组未加载，回退全量刷新
	return helpers.LoadAndRefreshRoute(cache.GlobalCache)
}

// deleteDomainCache 增量删除域名缓存；分组未加载时回退全量刷新
func deleteDomainCache(groupID, host string) error {
	// DeleteDomain 无返回值，分组不在缓存时为空操作；
	// 为与 add 对称，这里在分组不在缓存时回退全量，确保最终一致
	if cache.GlobalCache.HasGroup(groupID) {
		cache.GlobalCache.DeleteDomain(groupID, host)
		return nil
	}
	return helpers.LoadAndRefreshRoute(cache.GlobalCache)
}

// addDomainCacheWithRetry 带有限重试的增量添加
func addDomainCacheWithRetry(groupID, host string) error {
	var err error
	for i := 0; i < 3; i++ {
		if err = addDomainCache(groupID, host); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 50 * time.Millisecond)
	}
	return err
}

// deleteDomainCacheWithRetry 带有限重试的增量删除
func deleteDomainCacheWithRetry(groupID, host string) error {
	var err error
	for i := 0; i < 3; i++ {
		if err = deleteDomainCache(groupID, host); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 50 * time.Millisecond)
	}
	return err
}

// BindDomainCache 绑定域名后刷新缓存（对外入口）
func BindDomainCache(groupID, host string) error {
	return addDomainCacheWithRetry(groupID, host)
}

// UnbindDomainCache 解绑域名后刷新缓存（对外入口）
func UnbindDomainCache(groupID, host string) error {
	return deleteDomainCacheWithRetry(groupID, host)
}
