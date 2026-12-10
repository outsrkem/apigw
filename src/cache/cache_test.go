// src/cache/cache_test.go
// # 只跑 cache 包的测试
// go test ./src/cache/ -v
// # 只跑 cache 包、指定用例
// go test ./src/cache/ -v -run TestMatchParamAndReplace
// # 跑全部测试
// go test ./... -v
package cache

import (
	"context"
	"testing"

	"apigw/src/models"
)

func newRoute(id, groupID, method, reqUri, backendUri string) *models.OrmApiInterface {
	return &models.OrmApiInterface{
		ID:         id,
		GroupID:    groupID,
		Protocol:   "HTTP",
		Method:     method,
		ReqUri:     reqUri,
		BackendUri: backendUri,
		Mode:       RouteModeExact,
		Status:     1,
		Publish:    2,
	}
}

func newPrefixRoute(id, groupID, method, reqUri, backendUri string) *models.OrmApiInterface {
	r := newRoute(id, groupID, method, reqUri, backendUri)
	r.Mode = RouteModePrefix
	return r
}

func buildCache(routes []*models.OrmApiInterface) *GatewayCache {
	c := NewGatewayCache()
	c.Refresh(
		SystemContext(),
		[]*models.OrmApiGroup{{ID: "g1", Name: "g", Status: 1}},
		[]*models.OrmApiDomain{{GroupID: "g1", Name: "a.com", Status: 1}},
		routes,
		nil,
	)
	return c
}

// 1. 精确匹配
func TestMatchExact(t *testing.T) {
	c := buildCache([]*models.OrmApiInterface{
		newRoute("r1", "g1", "GET", "/v1/user/list", "/b/v1/user/list"),
	})
	r, p := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/user/list", "GET")
	if r == nil || r.ID != "r1" || len(p) != 0 {
		t.Fatalf("exact fail: %v %v", r, p)
	}
}

// 2. 参数匹配 + 替换
func TestMatchParamAndReplace(t *testing.T) {
	c := buildCache([]*models.OrmApiInterface{
		newRoute("r1", "g1", "GET", "/v1/{userid}/list", "/b/v1/{userid}/list"),
	})
	r, p := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/123456/list", "GET")
	if r == nil || r.ID != "r1" || p["userid"] != "123456" {
		t.Fatalf("param fail: %v %v", r, p)
	}
	if got := ReplacePathParams(r.BackendUri, p); got != "/b/v1/123456/list" {
		t.Fatalf("replace fail: %s", got)
	}
}

// 3. 静态与参数共存、静态优先
func TestStaticPriorityOverParam(t *testing.T) {
	c := buildCache([]*models.OrmApiInterface{
		newRoute("r1", "g1", "GET", "/v1/user/list", ""),
		newRoute("r2", "g1", "GET", "/v1/{userid}/list", ""),
	})
	if r, _ := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/user/list", "GET"); r == nil || r.ID != "r1" {
		t.Fatalf("static priority fail: %v", r)
	}
	if r, p := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/123/list", "GET"); r == nil || r.ID != "r2" || p["userid"] != "123" {
		t.Fatalf("param fail: %v %v", r, p)
	}
}

// 4. 参数优先于前缀
func TestParamPriorityOverPrefix(t *testing.T) {
	c := buildCache([]*models.OrmApiInterface{
		newPrefixRoute("r1", "g1", "GET", "/v1", ""),
		newRoute("r2", "g1", "GET", "/v1/{userid}/list", ""),
	})
	if r, _ := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/123/list", "GET"); r == nil || r.ID != "r2" {
		t.Fatalf("param > prefix fail: %v", r)
	}
}

// 5. 层内方法：具体 > Any
func TestLayerMethodPriority(t *testing.T) {
	c := buildCache([]*models.OrmApiInterface{
		newRoute("r1", "g1", RouteMethodAny, "/v1/x", ""),
		newRoute("r2", "g1", "GET", "/v1/x", ""),
	})
	if r, _ := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/x", "GET"); r == nil || r.ID != "r2" {
		t.Fatalf("specific > any fail: %v", r)
	}
	if r, _ := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/x", "POST"); r == nil || r.ID != "r1" {
		t.Fatalf("any fallback fail: %v", r)
	}
}

// 6. 层内方法不匹配 → 404，不降级
func TestNoDowngradeAcrossLayers(t *testing.T) {
	c := buildCache([]*models.OrmApiInterface{
		newRoute("r1", "g1", "GET", "/v1/user/list", ""),
		newRoute("r2", "g1", "POST", "/v1/{userid}/list", ""),
		newPrefixRoute("r3", "g1", "POST", "/v1", ""),
	})
	if r, _ := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/user/list", "POST"); r != nil {
		t.Fatalf("expect nil (no downgrade), got %v", r)
	}
}

// 7. 回溯：静态分支走不通 → 回退参数分支
func TestBacktracking(t *testing.T) {
	c := buildCache([]*models.OrmApiInterface{
		newRoute("r1", "g1", "GET", "/v1/user/{id}/profile", ""),
		newRoute("r2", "g1", "GET", "/v1/{userid}/list", ""),
	})
	r, p := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/user/list", "GET")
	if r == nil || r.ID != "r2" || p["userid"] != "user" {
		t.Fatalf("backtracking fail: %v %v", r, p)
	}
}

// 8. 同层参数名冲突：后注册者不插入
func TestParamNameConflict(t *testing.T) {
	c := buildCache([]*models.OrmApiInterface{
		newRoute("r1", "g1", "GET", "/v1/{userid}/list", ""),
		newRoute("r2", "g1", "GET", "/v1/{uid}/detail", ""),
	})
	if r, _ := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/123/list", "GET"); r == nil || r.ID != "r1" {
		t.Fatalf("r1 fail: %v", r)
	}
	if r, _ := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/123/detail", "GET"); r != nil {
		t.Fatalf("conflict should not insert, got %v", r)
	}
}

// 9. ReplacePathParams 三态
func TestReplacePathParams(t *testing.T) {
	p := map[string]string{"userid": "123", "id": "456"}
	if got := ReplacePathParams("/b/{userid}/items/{id}", p); got != "/b/123/items/456" {
		t.Fatalf("replace fail: %s", got)
	}
	if got := ReplacePathParams("/b/{userid}/{missing}", p); got != "/b/123/{missing}" {
		t.Fatalf("keep-missing fail: %s", got)
	}
	if got := ReplacePathParams("/b/static", p); got != "/b/static" {
		t.Fatalf("no-placeholder fail: %s", got)
	}
}

// 10. 规范化：尾斜杠、连续斜杠
func TestNormalize(t *testing.T) {
	c := buildCache([]*models.OrmApiInterface{
		newRoute("r1", "g1", "GET", "/v1/user/list/", ""),
	})
	if r, _ := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/user/list", "GET"); r == nil || r.ID != "r1" {
		t.Fatalf("tail-slash fail: %v", r)
	}
	if r, _ := c.MatchRouteWithParams(context.Background(), "a.com", "//v1//user//list", "GET"); r == nil || r.ID != "r1" {
		t.Fatalf("multi-slash fail: %v", r)
	}
}

// 11. 多参数 + 替换
func TestMultiParams(t *testing.T) {
	c := buildCache([]*models.OrmApiInterface{
		newRoute("r1", "g1", "GET", "/v1/{tenant}/user/{uid}/detail", "/b/{tenant}/{uid}"),
	})
	r, p := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/t1/user/u1/detail", "GET")
	if r == nil || p["tenant"] != "t1" || p["uid"] != "u1" {
		t.Fatalf("multi-params fail: %v %v", r, p)
	}
	if got := ReplacePathParams(r.BackendUri, p); got != "/b/t1/u1" {
		t.Fatalf("replace multi fail: %s", got)
	}
}

// 12. 兼容 MatchRoute
func TestMatchRouteCompat(t *testing.T) {
	c := buildCache([]*models.OrmApiInterface{
		newRoute("r1", "g1", "GET", "/v1/{userid}/list", ""),
	})
	if r := c.MatchRoute(context.Background(), "a.com", "/v1/123/list", "GET"); r == nil || r.ID != "r1" {
		t.Fatalf("compat fail: %v", r)
	}
}

// 13. 前缀最长匹配
func TestPrefixLongest(t *testing.T) {
	c := buildCache([]*models.OrmApiInterface{
		newPrefixRoute("r1", "g1", "GET", "/v1", ""),
		newPrefixRoute("r2", "g1", "GET", "/v1/user", ""),
	})
	if r, _ := c.MatchRouteWithParams(context.Background(), "a.com", "/v1/user/abc", "GET"); r == nil || r.ID != "r2" {
		t.Fatalf("longest prefix fail: %v", r)
	}
}

// 14. 增量：AddRoute / DeleteRoute
func TestIncrementalAddDelete(t *testing.T) {
	ctx := context.Background()
	c := buildCache(nil)
	c.AddRoute(ctx, newRoute("r1", "g1", "GET", "/v1/{userid}/list", ""))
	if r, _ := c.MatchRouteWithParams(ctx, "a.com", "/v1/123/list", "GET"); r == nil || r.ID != "r1" {
		t.Fatalf("add fail")
	}
	c.DeleteRoute(ctx, "r1")
	if r, _ := c.MatchRouteWithParams(ctx, "a.com", "/v1/123/list", "GET"); r != nil {
		t.Fatalf("delete fail: %v", r)
	}
}

// 15. 更新：UpdateRoute 参数路由
func TestUpdateRoute(t *testing.T) {
	ctx := context.Background()
	c := buildCache([]*models.OrmApiInterface{
		newRoute("r1", "g1", "GET", "/v1/{userid}/list", ""),
	})
	c.UpdateRoute(ctx, newRoute("r1", "g1", "GET", "/v1/{uid}/detail", ""))
	if r, _ := c.MatchRouteWithParams(ctx, "a.com", "/v1/123/list", "GET"); r != nil {
		t.Fatalf("old path should miss: %v", r)
	}
	if r, _ := c.MatchRouteWithParams(ctx, "a.com", "/v1/123/detail", "GET"); r == nil || r.ID != "r1" {
		t.Fatalf("new path fail")
	}
}
