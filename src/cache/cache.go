// src/cache/cache.go
package cache

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"apigw/src/models"
	"apigw/src/zlog"
)

const (
	RouteModeExact  = "EXACT"  // Exact path matching mode
	RouteModePrefix = "PREFIX" // Prefix the longest matching mode
	RouteMethodAny  = "Any"    // Represent matching all HTTP request methods
	SystemRequestID = "<SYSTEM>"
)

// ==================== Data Structures ====================

// CachedRoute cached api route rule
type CachedRoute struct {
	ID, GroupId, Protocol, Method, ReqUri, BackendUri, Mode, Auth, LcID string
	RateLimit                                                           int
}

// CachedChannel cached load-balance backend channel
type CachedChannel struct {
	ID, Name, CaCert    string
	Timeout, HcInterval int
	Status              int8
	Nodes               []string
}

// CachedGroup cached api group
type CachedGroup struct {
	ID, Name   string
	Status     int8
	ValidHosts map[string]bool
}

// MethodRoutes route container grouped by match mode
type MethodRoutes struct {
	exactRoutes     []*CachedRoute // Mode = "exact"
	prefixRoutes    []*CachedRoute // Mode = "prefix"
	anyExactRoutes  []*CachedRoute // Method = "Any" + Mode = "exact"
	anyPrefixRoutes []*CachedRoute // Method = "Any" + Mode = "prefix"
	paramTree       *paramTrieNode // parameter route prefix tree
}

// paramTrieNode prefix-tree node for {name} parameter routes
type paramTrieNode struct {
	staticChildren map[string]*paramTrieNode
	paramChild     *paramTrieNode
	paramName      string
	routeByMethod  map[string]*CachedRoute
	anyRoute       *CachedRoute
}

// GatewayCache in-memory cache for gateway config
type GatewayCache struct {
	sync.RWMutex
	hostIndex     map[string]string // host → groupID
	defaultGroups []string          // groups without bound domain
	groupRoutes   map[string]*MethodRoutes
	groupMap      map[string]*CachedGroup
	channelMap    map[string]*CachedChannel
	roundRobinIdx sync.Map // channelID → round-robin counter
}

var GlobalCache *GatewayCache

// NewGatewayCache create new gateway cache instance
func NewGatewayCache() *GatewayCache {
	return &GatewayCache{
		hostIndex:     make(map[string]string),
		defaultGroups: make([]string, 0),
		groupRoutes:   make(map[string]*MethodRoutes),
		groupMap:      make(map[string]*CachedGroup),
		channelMap:    make(map[string]*CachedChannel),
	}
}

// SetGlobalCache set global cache singleton
func SetGlobalCache(c *GatewayCache) { GlobalCache = c }

// ==================== System Context ====================

// SystemContext returns a context with system request-id.
// Used for background jobs: full refresh, init, scheduled tasks.
// HTTP request context shall override it to carry real request_id.
func SystemContext() context.Context {
	return zlog.NewCtxWithReqID(context.Background(), SystemRequestID)
}

// ==================== Private Helper Functions ====================

// isValidRoute check whether route can be loaded into cache
func isValidRoute(r *models.OrmApiInterface) bool {
	return r != nil && r.Status == 1 && r.Publish == 2
}

// cleanChannelSchedule remove channel and its round-robin state
func (c *GatewayCache) cleanChannelSchedule(lcID string) {
	delete(c.channelMap, lcID)
	c.roundRobinIdx.Delete(lcID)
}

// toCachedChannel convert db model to cached channel struct
func toCachedChannel(ch *models.OrmLoadChannel) *CachedChannel {
	nodes := strings.Split(ch.Backend, ",")
	valid := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if n = strings.TrimSpace(n); n != "" {
			valid = append(valid, n)
		}
	}
	return &CachedChannel{
		ID:         ch.ID,
		Name:       ch.Name,
		Timeout:    ch.Timeout,
		HcInterval: ch.HcInterval,
		Status:     ch.Status,
		CaCert:     ch.CaCert,
		Nodes:      valid,
	}
}

// filterRoute remove target route by id from slice
func filterRoute(routes []*CachedRoute, id string) []*CachedRoute {
	result := make([]*CachedRoute, 0, len(routes))
	for _, r := range routes {
		if r.ID != id {
			result = append(result, r)
		}
	}
	return result
}

// ==================== Path Helpers & Param Trie ====================

// normalizePath ensure leading '/', collapse multiple '/', strip trailing '/' except root "/"
func normalizePath(p string) string {
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	var b strings.Builder
	b.Grow(len(p))
	prevSlash := false
	for _, c := range p {
		if c == '/' {
			if prevSlash {
				continue
			}
			prevSlash = true
		} else {
			prevSlash = false
		}
		b.WriteRune(c)
	}
	s := b.String()
	if len(s) > 1 && strings.HasSuffix(s, "/") {
		s = s[:len(s)-1]
	}
	return s
}

// splitPath split path by '/'; root "/" returns nil slice
func splitPath(p string) []string {
	if p == "" || p == "/" {
		return nil
	}
	return strings.Split(strings.TrimPrefix(p, "/"), "/")
}

// isParamSeg check whether segment is valid {name} placeholder
func isParamSeg(seg string) bool {
	if len(seg) < 3 || seg[0] != '{' || seg[len(seg)-1] != '}' {
		return false
	}
	name := seg[1 : len(seg)-1]
	return name != "" && !strings.ContainsAny(name, "{}")
}

// isParamTemplate detect whether ReqUri contains at least one {name} param segment
func isParamTemplate(reqUri string) bool {
	for _, seg := range splitPath(reqUri) {
		if isParamSeg(seg) {
			return true
		}
	}
	return false
}

// insert route into param trie; reject insert if param-name conflict at same level
func (n *paramTrieNode) insert(segs []string, r *CachedRoute) {
	if len(segs) == 0 {
		if r.Method == RouteMethodAny {
			n.anyRoute = r
		} else {
			if n.routeByMethod == nil {
				n.routeByMethod = make(map[string]*CachedRoute)
			}
			n.routeByMethod[r.Method] = r
		}
		return
	}
	seg := segs[0]
	if isParamSeg(seg) {
		name := seg[1 : len(seg)-1]
		if n.paramChild == nil {
			n.paramChild = &paramTrieNode{paramName: name}
		} else if n.paramChild.paramName != name {
			return
		}
		n.paramChild.insert(segs[1:], r)
		return
	}
	if n.staticChildren == nil {
		n.staticChildren = make(map[string]*paramTrieNode)
	}
	child := n.staticChildren[seg]
	if child == nil {
		child = &paramTrieNode{}
		n.staticChildren[seg] = child
	}
	child.insert(segs[1:], r)
}

// matchPath static first, fallback to param-child; return end node on hit
func (n *paramTrieNode) matchPath(segs []string, params map[string]string) *paramTrieNode {
	if len(segs) == 0 {
		if len(n.routeByMethod) > 0 || n.anyRoute != nil {
			return n
		}
		return nil
	}
	seg := segs[0]
	if child := n.staticChildren[seg]; child != nil {
		if end := child.matchPath(segs[1:], params); end != nil {
			return end
		}
	}
	if n.paramChild != nil && seg != "" {
		params[n.paramChild.paramName] = seg
		if end := n.paramChild.matchPath(segs[1:], params); end != nil {
			return end
		}
		delete(params, n.paramChild.paramName)
	}
	return nil
}

// deleteParamRoute recursively remove route with given id from trie
func deleteParamRoute(n *paramTrieNode, routeID string) {
	if n == nil {
		return
	}
	for m, r := range n.routeByMethod {
		if r.ID == routeID {
			delete(n.routeByMethod, m)
		}
	}
	if n.anyRoute != nil && n.anyRoute.ID == routeID {
		n.anyRoute = nil
	}
	for _, child := range n.staticChildren {
		deleteParamRoute(child, routeID)
	}
	if n.paramChild != nil {
		deleteParamRoute(n.paramChild, routeID)
	}
}

// isEmptyTree check whether trie contains no effective route
func isEmptyTree(n *paramTrieNode) bool {
	if n == nil {
		return true
	}
	if len(n.routeByMethod) > 0 || n.anyRoute != nil {
		return false
	}
	for _, child := range n.staticChildren {
		if !isEmptyTree(child) {
			return false
		}
	}
	if n.paramChild != nil && !isEmptyTree(n.paramChild) {
		return false
	}
	return true
}

// ReplacePathParams substitute {name} placeholders; keep unknown placeholders untouched
func ReplacePathParams(template string, params map[string]string) string {
	if len(params) == 0 {
		return template
	}
	var b strings.Builder
	b.Grow(len(template))
	i := 0
	for i < len(template) {
		if template[i] == '{' {
			if end := strings.IndexByte(template[i:], '}'); end >= 0 {
				name := template[i+1 : i+end]
				if v, ok := params[name]; ok {
					b.WriteString(v)
				} else {
					b.WriteString(template[i : i+end+1])
				}
				i += end + 1
				continue
			}
			b.WriteString(template[i:])
			break
		}
		b.WriteByte(template[i])
		i++
	}
	return b.String()
}

// ==================== Matching ====================

// matchSingleGroupRoute priority: EXACT > PARAM > PREFIX; concrete-method before Any
func matchSingleGroupRoute(mr *MethodRoutes, path, method string) (*CachedRoute, map[string]string) {
	if mr == nil {
		return nil, nil
	}
	// layer 1: EXACT
	exactPathHit := false
	for _, r := range mr.exactRoutes {
		if r.ReqUri == path {
			exactPathHit = true
			if r.Method == method {
				return r, nil
			}
		}
	}
	for _, r := range mr.anyExactRoutes {
		if r.ReqUri == path {
			return r, nil
		}
	}
	if exactPathHit {
		return nil, nil
	}

	// layer 2: PARAM trie
	if mr.paramTree != nil {
		params := make(map[string]string)
		if end := mr.paramTree.matchPath(splitPath(path), params); end != nil {
			if r := end.routeByMethod[method]; r != nil {
				return r, params
			}
			if end.anyRoute != nil {
				return end.anyRoute, params
			}
			return nil, nil
		}
	}

	// layer3: PREFIX longest match
	bestLen := -1
	for _, r := range mr.prefixRoutes {
		if strings.HasPrefix(path, r.ReqUri) && len(r.ReqUri) > bestLen {
			bestLen = len(r.ReqUri)
		}
	}
	for _, r := range mr.anyPrefixRoutes {
		if strings.HasPrefix(path, r.ReqUri) && len(r.ReqUri) > bestLen {
			bestLen = len(r.ReqUri)
		}
	}
	if bestLen < 0 {
		return nil, nil
	}
	for _, r := range mr.prefixRoutes {
		if r.Method == method && len(r.ReqUri) == bestLen && strings.HasPrefix(path, r.ReqUri) {
			return r, nil
		}
	}
	for _, r := range mr.anyPrefixRoutes {
		if len(r.ReqUri) == bestLen && strings.HasPrefix(path, r.ReqUri) {
			return r, nil
		}
	}
	return nil, nil
}

// MatchRoute compatibility wrapper, discard path-params
func (c *GatewayCache) MatchRoute(ctx context.Context, host, path, method string) *CachedRoute {
	r, _ := c.MatchRouteWithParams(ctx, host, path, method)
	return r
}

// MatchRouteWithParams return matched route and extracted path-parameters
func (c *GatewayCache) MatchRouteWithParams(ctx context.Context, host, path, method string) (*CachedRoute, map[string]string) {
	lg := zlog.FromCtx(ctx)
	c.RLock()
	defer c.RUnlock()
	path = normalizePath(path)
	if gid, ok := c.hostIndex[host]; ok {
		lg.Debugf("cache match: host bound to group, host=%s, group_id=%s, path=%s, method=%s", host, gid, path, method)
		r, p := matchSingleGroupRoute(c.groupRoutes[gid], path, method)
		if r == nil {
			lg.Debugf("cache match: no route in bound group, host=%s, group_id=%s, path=%s, method=%s", host, gid, path, method)
			return nil, nil
		}
		lg.Debugf("cache match: route hit, host=%s, group_id=%s, path=%s, method=%s, route_id=%s, req_uri=%s, mode=%s, lc_id=%s",
			host, gid, path, method, r.ID, r.ReqUri, r.Mode, r.LcID)
		return r, p
	}
	lg.Debugf("cache match: host not bound, try default groups, host=%s, path=%s, method=%s, default_group_count=%d",
		host, path, method, len(c.defaultGroups))
	for _, defGid := range c.defaultGroups {
		if r, p := matchSingleGroupRoute(c.groupRoutes[defGid], path, method); r != nil {
			lg.Debugf("cache match: route hit in default group, host=%s, group_id=%s, path=%s, method=%s, route_id=%s, req_uri=%s, mode=%s, lc_id=%s",
				host, defGid, path, method, r.ID, r.ReqUri, r.Mode, r.LcID)
			return r, p
		}
	}
	lg.Debugf("cache match: no route hit in any default group, host=%s, path=%s, method=%s", host, path, method)
	return nil, nil
}

// ==================== Core Query ====================

// GetChannel get load-balance channel by id
func (c *GatewayCache) GetChannel(ctx context.Context, lcID string) *CachedChannel {
	lg := zlog.FromCtx(ctx)
	c.RLock()
	defer c.RUnlock()
	ch := c.channelMap[lcID]
	if ch == nil {
		lg.Debugf("cache get channel: not found, lc_id=%s", lcID)
		return nil
	}
	lg.Debugf("cache get channel: hit, lc_id=%s, name=%s, nodes=%d", lcID, ch.Name, len(ch.Nodes))
	return ch
}

// ==================== Full Refresh Methods ====================

// Refresh full reload: groups + domains + routes + channels
func (c *GatewayCache) Refresh(ctx context.Context, groups []*models.OrmApiGroup, domains []*models.OrmApiDomain, routes []*models.OrmApiInterface, channels []*models.OrmLoadChannel) {
	lg := zlog.FromCtx(ctx)
	lg.Infof("cache full refresh start, in_groups=%d, in_domains=%d, in_routes=%d, in_channels=%d",
		len(groups), len(domains), len(routes), len(channels))
	c.Lock()
	c.refreshGroups(ctx, groups, domains)
	c.refreshRoutes(ctx, routes)
	c.refreshChannels(ctx, channels)
	stats := c.snapshotStatsLocked()
	c.Unlock()
	lg.Infof("cache full refresh done, loaded_groups=%d, loaded_route_groups=%d, loaded_routes=%d, loaded_channels=%d, host_index=%d, default_groups=%d",
		stats.groups, stats.routeGroups, stats.routes, stats.channels, stats.hosts, stats.defaultGroups)
}

// RefreshRoute reload groups, domains and routes, keep channels unchanged
func (c *GatewayCache) RefreshRoute(ctx context.Context, groups []*models.OrmApiGroup, domains []*models.OrmApiDomain, routes []*models.OrmApiInterface) {
	lg := zlog.FromCtx(ctx)
	lg.Infof("cache refresh route start, in_groups=%d, in_domains=%d, in_routes=%d",
		len(groups), len(domains), len(routes))
	c.Lock()
	c.refreshGroups(ctx, groups, domains)
	c.refreshRoutes(ctx, routes)
	stats := c.snapshotStatsLocked()
	c.Unlock()
	lg.Infof("cache refresh route done, loaded_groups=%d, loaded_route_groups=%d, loaded_routes=%d, host_index=%d, default_groups=%d, kept_channels=%d",
		stats.groups, stats.routeGroups, stats.routes, stats.hosts, stats.defaultGroups, stats.channels)
}

// RefreshChannel reload load-balance channels only
func (c *GatewayCache) RefreshChannel(ctx context.Context, channels []*models.OrmLoadChannel) {
	lg := zlog.FromCtx(ctx)
	lg.Infof("cache refresh channel start, in_channels=%d", len(channels))
	c.Lock()
	c.refreshChannels(ctx, channels)
	stats := c.snapshotStatsLocked()
	c.Unlock()
	lg.Infof("cache refresh channel done, loaded_channels=%d, kept_groups=%d, kept_route_groups=%d",
		stats.channels, stats.groups, stats.routeGroups)
}

// cacheStats snapshot of cache metrics
type cacheStats struct {
	groups        int
	routeGroups   int
	routes        int
	channels      int
	hosts         int
	defaultGroups int
}

// snapshotStatsLocked collect cache statistics; MUST be called under write-lock
func (c *GatewayCache) snapshotStatsLocked() cacheStats {
	s := cacheStats{
		groups:        len(c.groupMap),
		routeGroups:   len(c.groupRoutes),
		channels:      len(c.channelMap),
		hosts:         len(c.hostIndex),
		defaultGroups: len(c.defaultGroups),
	}
	for _, mr := range c.groupRoutes {
		s.routes += len(mr.exactRoutes) + len(mr.prefixRoutes) +
			len(mr.anyExactRoutes) + len(mr.anyPrefixRoutes)
		s.routes += countParamRoutes(mr.paramTree)
	}
	return s
}

// dumpStatsDebug obtains cache statistics snapshot and prints as ASCII table at debug level.
// It acquires lock internally. Skip heavy computation if debug log is disabled.
func (c *GatewayCache) dumpStatsDebug(ctx context.Context, action string) {
	lg := zlog.FromCtx(ctx)
	if !lg.IsDebug() {
		return
	}

	c.Lock()
	stats := c.snapshotStatsLocked()
	c.Unlock()

	var sb strings.Builder
	sb.WriteString("\ncache stats snapshot[action=")
	sb.WriteString(action)
	sb.WriteString("]\n")
	sb.WriteString("+---------------+-------+\n")
	sb.WriteString("| Item          | Value |\n")
	sb.WriteString("+---------------+-------+\n")

	fmt.Fprintf(&sb, "| groups        | %-5d |\n", stats.groups)
	fmt.Fprintf(&sb, "| routeGroups   | %-5d |\n", stats.routeGroups)
	fmt.Fprintf(&sb, "| routes        | %-5d |\n", stats.routes)
	fmt.Fprintf(&sb, "| channels      | %-5d |\n", stats.channels)
	fmt.Fprintf(&sb, "| hosts         | %-5d |\n", stats.hosts)
	fmt.Fprintf(&sb, "| defaultGroups | %-5d |\n", stats.defaultGroups)

	sb.WriteString("+---------------+-------+")

	lg.Debug(sb.String())
}

// countParamRoutes count total routes stored inside param-trie
func countParamRoutes(n *paramTrieNode) int {
	if n == nil {
		return 0
	}
	cnt := len(n.routeByMethod)
	if n.anyRoute != nil {
		cnt++
	}
	for _, child := range n.staticChildren {
		cnt += countParamRoutes(child)
	}
	if n.paramChild != nil {
		cnt += countParamRoutes(n.paramChild)
	}
	return cnt
}

// ==================== Internal Full-Refresh Private Methods ====================

func (c *GatewayCache) refreshGroups(ctx context.Context, groups []*models.OrmApiGroup, domains []*models.OrmApiDomain) {
	lg := zlog.FromCtx(ctx)
	c.hostIndex = make(map[string]string)
	c.defaultGroups = make([]string, 0)
	c.groupMap = make(map[string]*CachedGroup)

	domainCount := make(map[string]int)
	skippedDomain := 0
	for _, d := range domains {
		if d.Status != 1 {
			skippedDomain++
			lg.Debugf("cache refresh groups: skip domain, status != 1, host=%s, group_id=%s, status=%d", d.Name, d.GroupID, d.Status)
			continue
		}
		if domainCount[d.GroupID] >= 8 {
			skippedDomain++
			lg.Debugf("cache refresh groups: skip domain, group exceeds 8 hosts, host=%s, group_id=%s", d.Name, d.GroupID)
			continue
		}
		c.hostIndex[d.Name] = d.GroupID
		domainCount[d.GroupID]++
	}

	skippedGroup := 0
	for _, g := range groups {
		if g.Status != 1 {
			skippedGroup++
			lg.Debugf("cache refresh groups: skip group, status != 1, group_id=%s, name=%s, status=%d", g.ID, g.Name, g.Status)
			continue
		}
		hosts := make(map[string]bool)
		for _, d := range domains {
			if d.Status == 1 && d.GroupID == g.ID {
				hosts[d.Name] = true
			}
		}
		if len(hosts) == 0 {
			c.defaultGroups = append(c.defaultGroups, g.ID)
		}
		c.groupMap[g.ID] = &CachedGroup{
			ID:         g.ID,
			Name:       g.Name,
			Status:     g.Status,
			ValidHosts: hosts,
		}
	}
	lg.Debugf("cache refresh groups done, in_groups=%d, in_domains=%d, loaded_groups=%d, host_index=%d, default_groups=%d, skipped_groups=%d, skipped_domains=%d",
		len(groups), len(domains), len(c.groupMap), len(c.hostIndex), len(c.defaultGroups), skippedGroup, skippedDomain)
}

func (c *GatewayCache) refreshRoutes(ctx context.Context, routes []*models.OrmApiInterface) {
	lg := zlog.FromCtx(ctx)
	c.groupRoutes = make(map[string]*MethodRoutes)
	skippedNoGroup := 0
	added := 0
	for _, r := range routes {
		if !isValidRoute(r) {
			continue
		}
		if _, ok := c.groupMap[r.GroupID]; !ok {
			skippedNoGroup++
			lg.Debugf("cache refresh routes: skip route, group not loaded, api_id=%s, group_id=%s, req_uri=%s", r.ID, r.GroupID, r.ReqUri)
			continue
		}
		c.addRouteLocked(r)
		added++
	}
	lg.Debugf("cache refresh routes done, in_routes=%d, added=%d, skipped_no_group=%d, route_groups=%d",
		len(routes), added, skippedNoGroup, len(c.groupRoutes))
}

func (c *GatewayCache) refreshChannels(ctx context.Context, channels []*models.OrmLoadChannel) {
	lg := zlog.FromCtx(ctx)
	c.channelMap = make(map[string]*CachedChannel)
	skipped := 0
	for _, ch := range channels {
		if ch.Status != 1 {
			skipped++
			lg.Debugf("cache refresh channels: skip channel, status != 1, lc_id=%s, name=%s, status=%d", ch.ID, ch.Name, ch.Status)
			continue
		}
		cached := toCachedChannel(ch)
		c.channelMap[ch.ID] = cached
		lg.Debugf("cache refresh channels: loaded, lc_id=%s, name=%s, nodes=%d", ch.ID, ch.Name, len(cached.Nodes))
	}
	lg.Debugf("cache refresh channels done, in_channels=%d, loaded_channels=%d, skipped=%d", len(channels), len(c.channelMap), skipped)
}

// ==================== Route Incremental Update ====================

// AddRoute add single route to cache
func (c *GatewayCache) AddRoute(ctx context.Context, r *models.OrmApiInterface) {
	if !isValidRoute(r) {
		return
	}
	lg := zlog.FromCtx(ctx)
	c.Lock()
	if _, ok := c.groupMap[r.GroupID]; !ok {
		c.Unlock()
		lg.Warnf("cache add route: skipped, group not loaded, api_id=%s, group_id=%s", r.ID, r.GroupID)
		return
	}
	c.addRouteLocked(r)
	c.Unlock()
	lg.Infof("cache add route, api_id=%s, group_id=%s, method=%s, req_uri=%s, mode=%s, lc_id=%s",
		r.ID, r.GroupID, r.Method, r.ReqUri, r.Mode, r.LcID)
	c.dumpStatsDebug(ctx, "AddRoute")
}

// UpdateRoute update existing single route
func (c *GatewayCache) UpdateRoute(ctx context.Context, r *models.OrmApiInterface) {
	lg := zlog.FromCtx(ctx)
	c.Lock()
	c.deleteRoute(r.ID)
	added := false
	if isValidRoute(r) {
		if _, ok := c.groupMap[r.GroupID]; ok {
			c.addRouteLocked(r)
			added = true
		}
	}
	c.Unlock()
	if added {
		lg.Infof("cache update route, api_id=%s, group_id=%s, method=%s, req_uri=%s, mode=%s, lc_id=%s",
			r.ID, r.GroupID, r.Method, r.ReqUri, r.Mode, r.LcID)
	} else if isValidRoute(r) {
		lg.Warnf("cache update route: removed old route but not re-added, group not loaded, api_id=%s, group_id=%s", r.ID, r.GroupID)
	} else {
		lg.Infof("cache update route: route became invalid, removed only, api_id=%s", r.ID)
	}

	c.dumpStatsDebug(ctx, "UpdateRoute")
}

// DeleteRoute remove route by id
func (c *GatewayCache) DeleteRoute(ctx context.Context, routeID string) {
	lg := zlog.FromCtx(ctx)
	c.Lock()
	c.deleteRoute(routeID)
	c.Unlock()
	lg.Infof("cache delete route, api_id=%s", routeID)

	c.dumpStatsDebug(ctx, "DeleteRoute")
}

// addRouteLocked add route, must hold write lock before calling
func (c *GatewayCache) addRouteLocked(r *models.OrmApiInterface) {
	route := &CachedRoute{
		ID:         r.ID,
		GroupId:    r.GroupID,
		Protocol:   r.Protocol,
		Method:     r.Method,
		ReqUri:     normalizePath(r.ReqUri),
		BackendUri: r.BackendUri,
		Mode:       r.Mode,
		Auth:       r.Auth,
		LcID:       r.LcID,
		RateLimit:  r.RateLimit,
	}
	mr := c.groupRoutes[r.GroupID]
	if mr == nil {
		mr = &MethodRoutes{}
		c.groupRoutes[r.GroupID] = mr
	}
	if isParamTemplate(route.ReqUri) {
		if mr.paramTree == nil {
			mr.paramTree = &paramTrieNode{}
		}
		mr.paramTree.insert(splitPath(route.ReqUri), route)
		return
	}
	if r.Method == RouteMethodAny {
		if r.Mode == RouteModeExact {
			mr.anyExactRoutes = append(mr.anyExactRoutes, route)
		} else {
			mr.anyPrefixRoutes = append(mr.anyPrefixRoutes, route)
		}
	} else {
		if r.Mode == RouteModeExact {
			mr.exactRoutes = append(mr.exactRoutes, route)
		} else {
			mr.prefixRoutes = append(mr.prefixRoutes, route)
		}
	}
}

// deleteRoute remove route by id, must hold write lock before calling
func (c *GatewayCache) deleteRoute(routeID string) {
	for gid, mr := range c.groupRoutes {
		mr.exactRoutes = filterRoute(mr.exactRoutes, routeID)
		mr.prefixRoutes = filterRoute(mr.prefixRoutes, routeID)
		mr.anyExactRoutes = filterRoute(mr.anyExactRoutes, routeID)
		mr.anyPrefixRoutes = filterRoute(mr.anyPrefixRoutes, routeID)
		deleteParamRoute(mr.paramTree, routeID)
		if len(mr.exactRoutes)+len(mr.prefixRoutes)+
			len(mr.anyExactRoutes)+len(mr.anyPrefixRoutes) == 0 && isEmptyTree(mr.paramTree) {
			delete(c.groupRoutes, gid)
		}
	}
}

// ==================== Channel Incremental Update ====================

// AddChannel add single load-balance channel
func (c *GatewayCache) AddChannel(ctx context.Context, ch *models.OrmLoadChannel) {
	lg := zlog.FromCtx(ctx)
	if ch.Status != 1 {
		lg.Debugf("cache add channel: skipped, status != 1, lc_id=%s, status=%d", ch.ID, ch.Status)
		return
	}
	cached := toCachedChannel(ch)
	c.Lock()
	c.channelMap[ch.ID] = cached
	c.Unlock()
	lg.Infof("cache add channel, lc_id=%s, name=%s, nodes=%d", ch.ID, ch.Name, len(cached.Nodes))
}

// UpdateChannel update single load-balance channel
func (c *GatewayCache) UpdateChannel(ctx context.Context, ch *models.OrmLoadChannel) {
	lg := zlog.FromCtx(ctx)
	c.Lock()
	if ch.Status != 1 {
		c.cleanChannelSchedule(ch.ID)
		c.Unlock()
		lg.Infof("cache update channel: status != 1, removed, lc_id=%s, status=%d", ch.ID, ch.Status)
		return
	}
	cached := toCachedChannel(ch)
	c.channelMap[ch.ID] = cached
	c.Unlock()
	lg.Infof("cache update channel, lc_id=%s, name=%s, nodes=%d", ch.ID, ch.Name, len(cached.Nodes))
}

// DeleteSingleChannel public entry to delete channel and its scheduler state
func (c *GatewayCache) DeleteSingleChannel(ctx context.Context, lcID string) {
	lg := zlog.FromCtx(ctx)
	c.Lock()
	c.cleanChannelSchedule(lcID)
	c.Unlock()
	lg.Infof("cache delete channel, lc_id=%s", lcID)
}

// RefreshSingleRoute reload one route
func (c *GatewayCache) RefreshSingleRoute(ctx context.Context, apiID string, newRoute *models.OrmApiInterface) {
	lg := zlog.FromCtx(ctx)
	c.Lock()
	c.deleteRoute(apiID)
	if !isValidRoute(newRoute) {
		c.Unlock()
		lg.Infof("cache refresh single route: route invalid, removed, api_id=%s", apiID)
		c.dumpStatsDebug(ctx, "RefreshSingleRoute")
		return
	}
	if _, ok := c.groupMap[newRoute.GroupID]; !ok {
		c.Unlock()
		lg.Warnf("cache refresh single route: group not loaded, route not added, api_id=%s, group_id=%s", apiID, newRoute.GroupID)
		c.dumpStatsDebug(ctx, "RefreshSingleRoute")
		return
	}
	c.addRouteLocked(newRoute)
	c.Unlock()
	lg.Infof("cache refresh single route, api_id=%s, group_id=%s, method=%s, req_uri=%s, mode=%s, lc_id=%s",
		apiID, newRoute.GroupID, newRoute.Method, newRoute.ReqUri, newRoute.Mode, newRoute.LcID)
	c.dumpStatsDebug(ctx, "RefreshSingleRoute")
}

// RefreshSingleChannel reload one load-balance channel
func (c *GatewayCache) RefreshSingleChannel(ctx context.Context, lcID string, newChannel *models.OrmLoadChannel) {
	lg := zlog.FromCtx(ctx)
	c.Lock()
	if newChannel == nil || newChannel.Status != 1 {
		c.cleanChannelSchedule(lcID)
		c.Unlock()
		var status int8
		if newChannel != nil {
			status = newChannel.Status
		}
		lg.Infof("cache refresh single channel: removed, lc_id=%s, status=%d", lcID, status)
		return
	}
	cached := toCachedChannel(newChannel)
	c.channelMap[newChannel.ID] = cached
	c.Unlock()
	lg.Infof("cache refresh single channel, lc_id=%s, name=%s, nodes=%d", newChannel.ID, newChannel.Name, len(cached.Nodes))
}

// ==================== Round-Robin Load Balancer ====================

// SelectNode pick backend node index using round-robin
func (c *GatewayCache) SelectNode(ctx context.Context, lcID string) int {
	lg := zlog.FromCtx(ctx)
	ch := c.GetChannel(ctx, lcID)
	if ch == nil || len(ch.Nodes) == 0 {
		lg.Warnf("cache select node: channel empty, lc_id=%s", lcID)
		return -1
	}
	val, _ := c.roundRobinIdx.LoadOrStore(lcID, new(int64))
	cnt := val.(*int64)
	old := atomic.AddInt64(cnt, 1)
	idx := int(old-1) % len(ch.Nodes)
	lg.Debugf("cache select node, lc_id=%s, node_idx=%d, node=%s, node_count=%d, counter=%d",
		lcID, idx, ch.Nodes[idx], len(ch.Nodes), old-1)
	return idx
}

// ClearChannelCache delete round-robin counter for channel
func (c *GatewayCache) ClearChannelCache(ctx context.Context, lcID string) {
	lg := zlog.FromCtx(ctx)
	c.Lock()
	c.roundRobinIdx.Delete(lcID)
	c.Unlock()
	lg.Debugf("cache clear channel round-robin counter, lc_id=%s", lcID)
}

// ==================== Domain Incremental Update ====================

// AddDomain incrementally bind host to group; return false if target group not exists
func (c *GatewayCache) AddDomain(ctx context.Context, groupID, host string) bool {
	if host == "" || groupID == "" {
		zlog.FromCtx(ctx).Warnf("cache add domain: skipped, empty args, group_id=%s, host=%s", groupID, host)
		return false
	}
	lg := zlog.FromCtx(ctx)
	c.Lock()

	g, ok := c.groupMap[groupID]
	if !ok {
		c.Unlock()
		lg.Warnf("cache add domain: skipped, group not loaded, group_id=%s, host=%s", groupID, host)
		return false
	}

	if oldGID, exists := c.hostIndex[host]; exists && oldGID != groupID {
		if oldG, ok := c.groupMap[oldGID]; ok && oldG.ValidHosts != nil {
			delete(oldG.ValidHosts, host)
			if len(oldG.ValidHosts) == 0 {
				c.addDefaultGroup(oldGID)
			}
		}
		lg.Infof("cache add domain: host migrated, host=%s, from_group=%s, to_group=%s", host, oldGID, groupID)
	}

	if g.ValidHosts == nil {
		g.ValidHosts = make(map[string]bool)
	}
	g.ValidHosts[host] = true
	c.hostIndex[host] = groupID
	c.removeDefaultGroup(groupID)
	c.Unlock()
	lg.Infof("cache add domain, group_id=%s, host=%s, group_host_count=%d", groupID, host, len(g.ValidHosts))
	return true
}

// DeleteDomain unbind host from group
func (c *GatewayCache) DeleteDomain(ctx context.Context, groupID, host string) {
	if host == "" || groupID == "" {
		zlog.FromCtx(ctx).Warnf("cache delete domain: skipped, empty args, group_id=%s, host=%s", groupID, host)
		return
	}
	lg := zlog.FromCtx(ctx)
	c.Lock()

	g, ok := c.groupMap[groupID]
	if !ok {
		c.Unlock()
		lg.Warnf("cache delete domain: skipped, group not loaded, group_id=%s, host=%s", groupID, host)
		return
	}

	delete(c.hostIndex, host)
	if g.ValidHosts != nil {
		delete(g.ValidHosts, host)
	}
	if len(g.ValidHosts) == 0 {
		c.addDefaultGroup(groupID)
	}
	hostCount := len(g.ValidHosts)
	c.Unlock()
	lg.Infof("cache delete domain, group_id=%s, host=%s, group_host_count=%d", groupID, host, hostCount)
}

func (c *GatewayCache) removeDefaultGroup(groupID string) {
	for i, id := range c.defaultGroups {
		if id == groupID {
			c.defaultGroups = append(c.defaultGroups[:i], c.defaultGroups[i+1:]...)
			return
		}
	}
}

func (c *GatewayCache) addDefaultGroup(groupID string) {
	for _, id := range c.defaultGroups {
		if id == groupID {
			return
		}
	}
	c.defaultGroups = append(c.defaultGroups, groupID)
}

// HasGroup check whether target group is loaded in-memory cache
func (c *GatewayCache) HasGroup(ctx context.Context, groupID string) bool {
	lg := zlog.FromCtx(ctx)
	c.RLock()
	_, ok := c.groupMap[groupID]
	c.RUnlock()
	lg.Debugf("cache has group, group_id=%s, exists=%t", groupID, ok)
	return ok
}
