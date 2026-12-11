// src/core/helpers
package helpers

import (
	"context"

	"apigw/src/cache"
	"apigw/src/models"
)

// LoadAndRefreshRoute queries api route data from database and refreshes route cache
// It filters valid routes that are enabled and published, then updates global gateway route cache.
// ctx 会被透传给 cache 层，保证日志携带真实 request_id；
// 系统触发（启动/定时/redis 监听）请传入 cache.SystemContext()。
func LoadAndRefreshRoute(ctx context.Context, c *cache.GatewayCache) error {
	dao, err := models.NewDBModel("instanceId")
	if err != nil {
		return err
	}

	// 1. 加载分组
	groups, _, err := dao.ListApiGroup(ctx, 99999, 0)
	if err != nil {
		return err
	}

	// 2. 加载域名
	domains, _, err := dao.ListApiDomain(ctx, 99999, 0)
	if err != nil {
		return err
	}

	// 3. 加载路由
	routes, _, err := dao.ListApiInterface(ctx, 99999, 0)
	if err != nil {
		return err
	}

	// 4. 过滤有效路由
	var valid []*models.OrmApiInterface
	for _, item := range routes {
		if item.Status == 1 && item.Publish == 2 {
			valid = append(valid, item)
		}
	}

	// 5. 构建域名索引并刷新路由（透传 ctx）
	c.RefreshRoute(ctx, groups, domains, valid)
	return nil
}

// LoadAndRefreshChannel loads all channel configurations from database and refreshes channel cache.
// ctx 会被透传给 cache 层，保证日志携带真实 request_id；
// 系统触发（启动/定时/redis 监听）请传入 cache.SystemContext()。
func LoadAndRefreshChannel(ctx context.Context, c *cache.GatewayCache) error {
	dao, err := models.NewDBModel("instanceId")
	if err != nil {
		return err
	}

	list, _, err := dao.ListLoadChannel(ctx, 99999, 0)
	if err != nil {
		return err
	}
	c.RefreshChannel(ctx, list)
	return nil
}
