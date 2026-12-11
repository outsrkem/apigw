// src/service/channel/channel_cache.go
package channel

import (
	"context"
	"time"

	"apigw/src/cache"
	"apigw/src/models"
	"apigw/src/zlog"
)

// refreshLcCache 查最新通道配置并刷新单通道缓存
func refreshLcCache(ctx context.Context, lcID string) error {
	dao, err := models.NewDBModel("SYSTEM")
	if err != nil {
		return err
	}
	newLc, err := dao.GetLoadChannelByID(ctx, lcID)
	if err != nil {
		return err
	}
	cache.GlobalCache.RefreshSingleChannel(ctx, lcID, newLc)
	return nil
}

// refreshLcCacheWithRetry 带有限重试的缓存刷新，降低 DB 与缓存短暂不一致概率
func refreshLcCacheWithRetry(ctx context.Context, lcID string) error {
	lg := zlog.FromCtx(ctx)
	var err error
	for i := 0; i < 3; i++ {
		err = refreshLcCache(ctx, lcID)
		if err == nil {
			lg.Info("refreshLcCache success", "lc_id", lcID, "try", i+1)
			return nil
		}
		lg.Warn("refreshLcCache try failed", "lc_id", lcID, "try", i+1, "err", err.Error())
		time.Sleep(time.Duration(i+1) * 50 * time.Millisecond)
	}
	lg.Error("refreshLcCache all retry failed", "lc_id", lcID, "err", err.Error())
	return err
}

// deleteLcCache 删除单通道缓存
func deleteLcCache(ctx context.Context, lcID string) {
	cache.GlobalCache.DeleteSingleChannel(ctx, lcID)
}
