// src/main/main.go
package main

import (
	"apigw/src/cache"
	"apigw/src/config"
	"apigw/src/core/helpers"
	"apigw/src/core/proxy"
	"apigw/src/core/service"
	"apigw/src/database/mysql"
	"apigw/src/database/redis"
	"apigw/src/pkg/redisx"
	"apigw/src/pkg/session"
	"apigw/src/route"
	"apigw/src/zlog"
	"context"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
)

func main() {
	cfg := config.InitConfig()

	ctx := zlog.NewCtxWithReqID(context.Background(), "<SYSTEM>")

	zlog.InitLogger(&cfg.Apigw.Log)

	zlog.Info(ctx, "start apigw service...")

	app := cfg.Apigw.App
	rcfg := cfg.Apigw.Redis
	auth := cfg.Apigw.Auth
	proxy.AuthBackendUrl = auth.Backend.Host

	mysql.InitDB(ctx, &cfg.Apigw)
	redis.InitRedis(ctx, &cfg.Apigw.Redis)

	// Initialize gateway runtime cache instance and set as global singleton
	cacheIns := cache.NewGatewayCache()
	cache.SetGlobalCache(cacheIns)

	redisx.Manager = redisx.NewRedisManager(redis.Rdb)

	// Initialize global route matching service instance
	service.RouteSvc = service.NewRouteService(cacheIns)

	// Load full route data from database into cache on service startup
	err := helpers.LoadAndRefreshRoute(ctx, cacheIns)
	if err != nil {
		zlog.Error(ctx, "init route load failed", err)
	}

	// Load full channel configuration from database into cache on service startup
	err = helpers.LoadAndRefreshChannel(ctx, cacheIns)
	if err != nil {
		zlog.Error(ctx, "init channel load failed", err)
	}

	// Start background goroutine for redis pub/sub configuration hot-reload watcher
	bgCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go helpers.StartRouteWatcher(bgCtx, cacheIns)

	// Create hertz http server instance with basic parameters
	svc := server.Default(
		server.WithHostPorts(app.Bind),
		server.WithMaxRequestBodySize(200<<20), // Max request body limit: 200MB
		server.WithRedirectTrailingSlash(false),
		server.WithExitWaitTime(0*time.Second))

	route.Middleware(svc)
	session.InitSession(ctx, svc, &rcfg)
	route.ApigwRoute(svc)
	route.AuthRouter(svc, &auth)
	route.ProxyRoute(svc)

	// Block and start http service
	svc.Spin()
}
