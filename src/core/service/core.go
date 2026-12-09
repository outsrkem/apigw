// src/core/service/core.go
package service

import (
	"apigw/src/cache"
	"context"
)

const (
	RouteModeExact  = "EXACT"
	RouteModePrefix = "PREFIX"
	RouteMethodAny  = "Any"
)

var RouteSvc *RouteService

type RouteService struct {
	globalCache *cache.GatewayCache
}

func NewRouteService(c *cache.GatewayCache) *RouteService {
	return &RouteService{globalCache: c}
}

// MatchRoute 兼容原接口，丢弃 params
func (s *RouteService) MatchRoute(ctx context.Context, host, path, method string) (*cache.CachedRoute, error) {
	route := s.globalCache.MatchRoute(host, path, method)
	return route, nil
}

// MatchRouteWithParams 返回命中路由与路径参数
func (s *RouteService) MatchRouteWithParams(ctx context.Context, host, path, method string) (*cache.CachedRoute, map[string]string) {
	return s.globalCache.MatchRouteWithParams(host, path, method)
}

func (s *RouteService) GetChannel(lcID string) *cache.CachedChannel {
	return s.globalCache.GetChannel(lcID)
}
