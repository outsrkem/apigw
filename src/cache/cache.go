// src/cache/cache.go
package cache

import (
	"apigw/src/models"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	RouteModeExact  = "EXACT"  // Exact path matching mode
	RouteModePrefix = "PREFIX" // Prefix the longest matching mode
	RouteMethodAny  = "Any"    // Represent matching all HTTP request methods
)

// ==================== Data Structures ====================
// CachedRoute cached api route rule
type CachedRoute struct {
	ID, GroupId, Protocol, Method, ReqUri, BackendUri, Mode, Auth, LcID string
	RateLimit                                                           int
}

// CachedChannel cached load‑balance backend channel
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
	paramTree       *paramTrieNode // 参数路由前缀树
}

// paramTrieNode 按 "/" 分段的参数路由前缀树节点
type paramTrieNode struct {
	staticChildren map[string]*paramTrieNode
	paramChild     *paramTrieNode
	paramName      string
	routeByMethod  map[string]*CachedRoute
	anyRoute       *CachedRoute
}

// GatewayCache in‑memory cache for gateway config
type GatewayCache struct {
	sync.RWMutex
	hostIndex     map[string]string // host → groupID
	defaultGroups []string          // groups without bound domain
	groupRoutes   map[string]*MethodRoutes
	groupMap      map[string]*CachedGroup
	channelMap    map[string]*CachedChannel
	roundRobinIdx sync.Map // channelID → round‑robin counter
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

// ==================== Private Helper Functions ====================

// isValidRoute check whether route can be loaded into cache
func isValidRoute(r *models.OrmApiInterface) bool {
	return r != nil && r.Status == 1 && r.Publish == 2
}

// cleanChannelSchedule remove channel and its round‑robin state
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

// normalizePath 确保以 / 开头、合并连续 /、去尾部 /（根 "/" 除外）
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

// splitPath 按 "/" 分段；根 "/" 返回空切片
func splitPath(p string) []string {
	if p == "" || p == "/" {
		return nil
	}
	return strings.Split(strings.TrimPrefix(p, "/"), "/")
}

// isParamSeg 判断一个段是否为合法 {name}
func isParamSeg(seg string) bool {
	if len(seg) < 3 || seg[0] != '{' || seg[len(seg)-1] != '}' {
		return false
	}
	name := seg[1 : len(seg)-1]
	return name != "" && !strings.ContainsAny(name, "{}")
}

// isParamTemplate 判断 ReqUri 是否含至少一个合法参数段
func isParamTemplate(reqUri string) bool {
	for _, seg := range splitPath(reqUri) {
		if isParamSeg(seg) {
			return true
		}
	}
	return false
}

// insert 将路由插入参数树；同层参数名不一致时不插入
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

// matchPath 路径匹配：静态优先，走不通回溯到参数分支；命中返回终点节点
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

// deleteParamRoute 递归删除树中 ID 为 routeID 的终点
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

// isEmptyTree 判断参数树是否已无任何有效路由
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

// ReplacePathParams 用 params 同名替换 template 中的 {name}；未提供的占位符原样保留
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

// matchSingleGroupRoute 路径三层锁定：EXACT > PARAM > PREFIX；层内具体方法 > Any；方法不匹配不降级
func matchSingleGroupRoute(mr *MethodRoutes, path, method string) (*CachedRoute, map[string]string) {
	if mr == nil {
		return nil, nil
	}

	// 层1：EXACT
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

	// 层2：PARAM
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

	// 层3：PREFIX（最长前缀路径锁定，层内具体方法 > Any）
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

// MatchRoute 兼容原接口，丢弃参数
func (c *GatewayCache) MatchRoute(host, path, method string) *CachedRoute {
	r, _ := c.MatchRouteWithParams(host, path, method)
	return r
}

// MatchRouteWithParams 返回命中路由与提取的路径参数
func (c *GatewayCache) MatchRouteWithParams(host, path, method string) (*CachedRoute, map[string]string) {
	c.RLock()
	defer c.RUnlock()

	path = normalizePath(path)
	if gid, ok := c.hostIndex[host]; ok {
		return matchSingleGroupRoute(c.groupRoutes[gid], path, method)
	}
	for _, defGid := range c.defaultGroups {
		if r, p := matchSingleGroupRoute(c.groupRoutes[defGid], path, method); r != nil {
			return r, p
		}
	}
	return nil, nil
}

// ==================== Core Query ====================

// GetChannel get load‑balance channel by id
func (c *GatewayCache) GetChannel(lcID string) *CachedChannel {
	c.RLock()
	defer c.RUnlock()
	return c.channelMap[lcID]
}

// ==================== Full Refresh Methods ====================

// Refresh full reload: groups + domains + routes + channels
func (c *GatewayCache) Refresh(
	groups []*models.OrmApiGroup,
	domains []*models.OrmApiDomain,
	routes []*models.OrmApiInterface,
	channels []*models.OrmLoadChannel,
) {
	c.Lock()
	defer c.Unlock()
	c.refreshGroups(groups, domains)
	c.refreshRoutes(routes)
	c.refreshChannels(channels)
}

// RefreshRoute reload groups, domains and routes, keep channels unchanged
func (c *GatewayCache) RefreshRoute(
	groups []*models.OrmApiGroup,
	domains []*models.OrmApiDomain,
	routes []*models.OrmApiInterface,
) {
	c.Lock()
	defer c.Unlock()
	c.refreshGroups(groups, domains)
	c.refreshRoutes(routes)
}

// RefreshChannel reload load‑balance channels only
func (c *GatewayCache) RefreshChannel(channels []*models.OrmLoadChannel) {
	c.Lock()
	defer c.Unlock()
	c.refreshChannels(channels)
}

// ==================== Internal Full‑Refresh Private Methods ====================

func (c *GatewayCache) refreshGroups(groups []*models.OrmApiGroup, domains []*models.OrmApiDomain) {
	c.hostIndex = make(map[string]string)
	c.defaultGroups = make([]string, 0)
	c.groupMap = make(map[string]*CachedGroup)

	domainCount := make(map[string]int)
	for _, d := range domains {
		if d.Status != 1 || domainCount[d.GroupID] >= 8 {
			continue
		}
		c.hostIndex[d.Name] = d.GroupID
		domainCount[d.GroupID]++
	}

	for _, g := range groups {
		if g.Status != 1 {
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
}

func (c *GatewayCache) refreshRoutes(routes []*models.OrmApiInterface) {
	c.groupRoutes = make(map[string]*MethodRoutes)

	for _, r := range routes {
		if !isValidRoute(r) {
			continue
		}
		if _, ok := c.groupMap[r.GroupID]; !ok {
			continue
		}
		c.addRouteLocked(r)
	}
}

func (c *GatewayCache) refreshChannels(channels []*models.OrmLoadChannel) {
	c.channelMap = make(map[string]*CachedChannel)
	for _, ch := range channels {
		if ch.Status != 1 {
			continue
		}
		c.channelMap[ch.ID] = toCachedChannel(ch)
	}
}

// ==================== Route Incremental Update ====================

// AddRoute add single route to cache
func (c *GatewayCache) AddRoute(r *models.OrmApiInterface) {
	c.Lock()
	defer c.Unlock()
	if !isValidRoute(r) {
		return
	}
	if _, ok := c.groupMap[r.GroupID]; !ok {
		return
	}
	c.addRouteLocked(r)
}

// UpdateRoute update existing single route
func (c *GatewayCache) UpdateRoute(r *models.OrmApiInterface) {
	c.Lock()
	defer c.Unlock()
	c.deleteRoute(r.ID)
	if isValidRoute(r) {
		if _, ok := c.groupMap[r.GroupID]; ok {
			c.addRouteLocked(r)
		}
	}
}

// DeleteRoute remove route by id
func (c *GatewayCache) DeleteRoute(routeID string) {
	c.Lock()
	defer c.Unlock()
	c.deleteRoute(routeID)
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
	// 含 {name} 自动识别为参数路由，进前缀树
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

// AddChannel add single load‑balance channel
func (c *GatewayCache) AddChannel(ch *models.OrmLoadChannel) {
	c.Lock()
	defer c.Unlock()
	if ch.Status != 1 {
		return
	}
	c.channelMap[ch.ID] = toCachedChannel(ch)
}

// UpdateChannel update single load‑balance channel
func (c *GatewayCache) UpdateChannel(ch *models.OrmLoadChannel) {
	c.Lock()
	defer c.Unlock()
	if ch.Status != 1 {
		c.cleanChannelSchedule(ch.ID)
		return
	}
	c.channelMap[ch.ID] = toCachedChannel(ch)
}

// DeleteSingleChannel public entry to delete channel and its scheduler state
func (c *GatewayCache) DeleteSingleChannel(lcID string) {
	c.Lock()
	defer c.Unlock()
	c.cleanChannelSchedule(lcID)
}

// RefreshSingleRoute reload one route
func (c *GatewayCache) RefreshSingleRoute(apiID string, newRoute *models.OrmApiInterface) {
	c.Lock()
	defer c.Unlock()
	c.deleteRoute(apiID)
	if isValidRoute(newRoute) {
		if _, ok := c.groupMap[newRoute.GroupID]; ok {
			c.addRouteLocked(newRoute)
		}
	}
}

// RefreshSingleChannel reload one load‑balance channel
func (c *GatewayCache) RefreshSingleChannel(lcID string, newChannel *models.OrmLoadChannel) {
	c.Lock()
	defer c.Unlock()
	if newChannel == nil || newChannel.Status != 1 {
		c.cleanChannelSchedule(lcID)
		return
	}
	c.channelMap[newChannel.ID] = toCachedChannel(newChannel)
}

// ==================== Round‑Robin Load Balancer ====================

// SelectNode pick backend node index using round‑robin
func (c *GatewayCache) SelectNode(lcID string) int {
	ch := c.GetChannel(lcID)
	if ch == nil || len(ch.Nodes) == 0 {
		return -1
	}
	val, _ := c.roundRobinIdx.LoadOrStore(lcID, new(int64))
	cnt := val.(*int64)
	old := atomic.AddInt64(cnt, 1)
	return int(old-1) % len(ch.Nodes)
}

// ClearChannelCache delete round‑robin counter for channel
func (c *GatewayCache) ClearChannelCache(lcID string) {
	c.Lock()
	defer c.Unlock()
	c.roundRobinIdx.Delete(lcID)
}

// ==================== Domain Incremental Update ====================

// AddDomain 增量添加域名；返回 false 表示分组不存在，调用方可回退全量刷新
func (c *GatewayCache) AddDomain(groupID, host string) bool {
	if host == "" || groupID == "" {
		return false
	}
	c.Lock()
	defer c.Unlock()

	g, ok := c.groupMap[groupID]
	if !ok {
		return false
	}

	// host 已绑到其它分组：从原分组摘除，保证 hostIndex 与 ValidHosts 一致
	if oldGID, exists := c.hostIndex[host]; exists && oldGID != groupID {
		if oldG, ok := c.groupMap[oldGID]; ok && oldG.ValidHosts != nil {
			delete(oldG.ValidHosts, host)
			if len(oldG.ValidHosts) == 0 {
				c.addDefaultGroup(oldGID)
			}
		}
	}

	if g.ValidHosts == nil {
		g.ValidHosts = make(map[string]bool)
	}
	g.ValidHosts[host] = true
	c.hostIndex[host] = groupID
	c.removeDefaultGroup(groupID)
	return true
}

// DeleteDomain 增量删除域名
func (c *GatewayCache) DeleteDomain(groupID, host string) {
	if host == "" || groupID == "" {
		return
	}
	c.Lock()
	defer c.Unlock()

	g, ok := c.groupMap[groupID]
	if !ok {
		return
	}

	delete(c.hostIndex, host)
	if g.ValidHosts != nil {
		delete(g.ValidHosts, host)
	}
	if len(g.ValidHosts) == 0 {
		c.addDefaultGroup(groupID)
	}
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

// HasGroup 判断分组是否已加载进缓存
func (c *GatewayCache) HasGroup(groupID string) bool {
	c.RLock()
	defer c.RUnlock()
	_, ok := c.groupMap[groupID]
	return ok
}
