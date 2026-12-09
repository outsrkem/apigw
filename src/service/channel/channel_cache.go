// src/service/channel/channel_cache.go
package channel

import (
	"time"

	"apigw/src/cache"
	"apigw/src/models"
)

// refreshLcCache 查最新通道配置并刷新单通道缓存
func refreshLcCache(lcID string) error {
	dao, err := models.NewDBModel("SYSTEM")
	if err != nil {
		return err
	}
	newLc, err := dao.GetLoadChannelByID(lcID)
	if err != nil {
		return err
	}
	cache.GlobalCache.RefreshSingleChannel(lcID, newLc)
	return nil
}

// refreshLcCacheWithRetry 带有限重试的缓存刷新，降低 DB 与缓存短暂不一致概率
func refreshLcCacheWithRetry(lcID string) error {
	var err error
	for i := 0; i < 3; i++ {
		if err = refreshLcCache(lcID); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 50 * time.Millisecond)
	}
	return err
}

// deleteLcCache 删除单通道缓存
func deleteLcCache(lcID string) {
	cache.GlobalCache.DeleteSingleChannel(lcID)
}
