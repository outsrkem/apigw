// src/service/apinterface/api_cache.go
package apinterface

import (
	"context"
	"time"

	"apigw/src/cache"
	"apigw/src/models"
)

// refreshApiCache 查最新路由配置并刷新单路由缓存
func refreshApiCache(ctx context.Context, apiID string) error {
	dao, err := models.NewSystemDBModel()
	if err != nil {
		return err
	}
	newRoute, err := dao.GetApiById(ctx, apiID)
	if err != nil {
		return err
	}
	cache.GlobalCache.RefreshSingleRoute(ctx, apiID, newRoute)
	return nil
}

// refreshApiCacheWithRetry 带有限重试的缓存刷新
func refreshApiCacheWithRetry(ctx context.Context, apiID string) error {
	var err error
	for i := 0; i < 3; i++ {
		if err = refreshApiCache(ctx, apiID); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 50 * time.Millisecond)
	}
	return err
}

// OfflineApi 下线单个 API：改库状态 → 刷单路由缓存
func OfflineApi(ctx context.Context, apiID string) error {
	dao, err := models.NewSystemDBModel()
	if err != nil {
		return err
	}
	if err = dao.ApiInterface.OfflineApiById(ctx, apiID); err != nil {
		return err
	}
	return refreshApiCacheWithRetry(ctx, apiID)
}

// OnlineApi 上线单个 API：改库状态 → 刷单路由缓存
func OnlineApi(ctx context.Context, apiID string) error {
	dao, err := models.NewSystemDBModel()
	if err != nil {
		return err
	}
	if err = dao.ApiInterface.OnlineApiById(ctx, apiID); err != nil {
		return err
	}
	return refreshApiCacheWithRetry(ctx, apiID)
}
