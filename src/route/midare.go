package route

import (
	"apigw/src/zlog"
	"context"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/google/uuid"
)

func RequestId() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		klog := zlog.FromCtx(ctx)
		xRequestId := string(c.GetHeader("X-Request-Id"))
		if xRequestId == "" {
			xRequestId = strings.ReplaceAll(uuid.New().String(), "-", "")
			c.Request.Header.Set("X-Request-Id", xRequestId)
			zlog.Warnf(ctx, "request id is empty, set new request id: %s", xRequestId)
			klog.Warnf("request id is empty, Set a new request id: %s", xRequestId)
		}

		newCtx := zlog.NewCtxWithReqID(ctx, xRequestId)
		c.Set("xRequestId", xRequestId)

		klog.Infof("Accept the request. request id: [%s]", xRequestId)
		c.Next(newCtx)

		if c.Response.Header.Get("X-Request-Id") == "" {
			c.Response.Header.Set("X-Request-Id", xRequestId)
			klog.Debugf("Set X-Request-Id in response: %s", xRequestId)
		}
	}
}

func RequestRecorder() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		start := time.Now()
		c.Next(ctx)
		latency := time.Since(start)

		zlog.Infof(ctx, "|%14s | %d |%7s %s",
			latency,
			c.Response.StatusCode(),
			string(c.Request.Method()),
			c.Request.URI().String(),
		)
	}
}
