// src/service/apinterface/api_cache.go
package apinterface

import (
	"time"

	"apigw/src/cache"
	"apigw/src/models"
)

// refreshApiCache 查最新路由配置并刷新单路由缓存
func refreshApiCache(apiID string) error {
	dao, err := models.NewSystemDBModel()
	if err != nil {
		return err
	}
	newRoute, err := dao.GetApiById(apiID)
	if err != nil {
		return err
	}
	cache.GlobalCache.RefreshSingleRoute(apiID, newRoute)
	return nil
}

// refreshApiCacheWithRetry 带有限重试的缓存刷新
func refreshApiCacheWithRetry(apiID string) error {
	var err error
	for i := 0; i < 3; i++ {
		if err = refreshApiCache(apiID); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 50 * time.Millisecond)
	}
	return err
}

// OfflineApi 下线单个 API：改库状态 → 刷单路由缓存
func OfflineApi(apiID string) error {
	dao, err := models.NewSystemDBModel()
	if err != nil {
		return err
	}
	if err = dao.ApiInterface.OfflineApiById(apiID); err != nil {
		return err
	}
	return refreshApiCacheWithRetry(apiID)
}

// OnlineApi 上线单个 API：改库状态 → 刷单路由缓存
func OnlineApi(apiID string) error {
	dao, err := models.NewSystemDBModel()
	if err != nil {
		return err
	}
	if err = dao.ApiInterface.OnlineApiById(apiID); err != nil {
		return err
	}
	return refreshApiCacheWithRetry(apiID)
}
