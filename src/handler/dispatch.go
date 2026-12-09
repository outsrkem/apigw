// src/handler/dispatch.go
package handler

import (
	"strings"

	"apigw/src/cache"

	"github.com/cloudwego/hertz/pkg/app"
)

const (
	MinBackendTimeoutMs = 200
	MaxBackendTimeoutMs = 30000
)

func GetSafeTimeout(raw int) int {
	if raw < MinBackendTimeoutMs {
		return MinBackendTimeoutMs
	}
	if raw > MaxBackendTimeoutMs {
		return MaxBackendTimeoutMs
	}
	return raw
}

// RewritePath 重写上游路径；params 非空时直接以 backendUri 为基础替换 {name}
// path: 原始请求路径
// rawPath: 路由配置的匹配路径（ReqUri）
// backendUri: 后端基础路径（可能含 {name}）
// mode: EXACT / PREFIX
// params: 参数路由匹配得到的参数
func RewritePath(path, rawPath, backendUri, mode string, params map[string]string) string {
	// 参数路由：直接替换 backendUri 中的占位符
	if len(params) > 0 {
		return cache.ReplacePathParams(backendUri, params)
	}
	if rawPath == "" || path == "" {
		return backendUri
	}
	if mode == "EXACT" {
		return backendUri
	}
	if backendUri == "" {
		return path
	}
	suffix := strings.TrimPrefix(path, rawPath)
	raw := backendUri + suffix
	for strings.HasPrefix(raw, "/") {
		raw = raw[1:]
	}
	return "/" + raw
}

func getRealClientIP(c *app.RequestContext) string {
	xRealIP := string(c.Request.Header.Get("X-Real-IP"))
	if xRealIP != "" {
		return strings.TrimSpace(xRealIP)
	}
	xff := c.Request.Header.Get("X-Forwarded-For")
	if xff != "" {
		ips := strings.Split(xff, ",")
		return strings.TrimSpace(ips[0])
	}
	return c.RemoteAddr().String()
}

const HeaderApigwPortalHost = "X-Apigw-Portal-Host"

func GetMatchHost(c *app.RequestContext) string {
	if h := strings.TrimSpace(c.Request.Header.Get(HeaderApigwPortalHost)); h != "" {
		return h
	}
	host := string(c.Request.Host())
	if idx := strings.Index(host, ":"); idx != -1 {
		host = host[:idx]
	}
	return host
}
