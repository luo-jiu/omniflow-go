package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestAPIRouteInventory 以 Gin 注册结果核对直传和空文件协议。未注册的路径也可能被鉴权中间件拦截，
// 因此不能用未登录请求得到 401 来证明某个方法和路径存在。
func TestAPIRouteInventory(t *testing.T) {
	engine := newTestEngine().(*gin.Engine)
	var routes []string
	for _, route := range engine.Routes() {
		if !strings.HasPrefix(route.Path, "/api/v1/") {
			continue
		}
		key := route.Method + " " + route.Path
		routes = append(routes, key)
		if route.Path == "/api/v1/directory/upload" || strings.HasPrefix(route.Path, "/api/v1/directory/upload/") ||
			strings.HasPrefix(route.Path, "/api/v1/upload/") && strings.HasSuffix(route.Path, "/progress") {
			t.Errorf("旧代理上传或进度轮询入口重新注册了 %s", key)
		}
	}
	slices.Sort(routes)
	t.Logf("/api/v1 方法与路径共 %d 项\n%s", len(routes), strings.Join(routes, "\n"))

	for _, key := range []string{
		"POST /api/v1/nodes/empty-file",
		"POST /api/v1/nodes/empty-file/status",
		"POST /api/v1/upload/init",
		"POST /api/v1/upload/parts/sign",
		"GET /api/v1/upload/parts",
		"POST /api/v1/upload/:uploadId/renew",
		"POST /api/v1/upload/complete",
		"GET /api/v1/upload/complete/status",
		"DELETE /api/v1/upload/:uploadId",
	} {
		if !slices.Contains(routes, key) {
			t.Errorf("上传或空文件协议缺少 %s", key)
		}
	}
}

// TestAPIAnonymousRequests 从注册表逐个请求需要会话的接口，缺少凭证必须先于业务处理被拒绝。
func TestAPIAnonymousRequests(t *testing.T) {
	engine := newTestEngine().(*gin.Engine)
	exempt := []string{
		"GET /api/v1/health",
		"POST /api/v1/auth/login",
		"POST /api/v1/user",
		"GET /api/v1/user/exists",
		"POST /api/v1/files/upload",
		"GET /api/v1/files/link",
		"GET /api/v1/directory/content",
		"HEAD /api/v1/directory/content",
		"OPTIONS /api/v1/directory/content",
	}
	parameter := regexp.MustCompile(`/[:*][^/]+`)
	checked := 0
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		if !strings.HasPrefix(route.Path, "/api/v1/") || slices.Contains(exempt, key) {
			continue
		}
		req := httptest.NewRequest(route.Method, parameter.ReplaceAllString(route.Path, "/42"), nil)
		req.Header.Set("X-Request-ID", "anonymous-contract")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		checked++
		var body struct {
			Code      string          `json:"code"`
			Message   string          `json:"message"`
			Data      json.RawMessage `json:"data"`
			RequestID string          `json:"request_id"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil ||
			response.Code != http.StatusUnauthorized || body.Code != "A00200" ||
			body.Message != "user token validation failed" || string(body.Data) != "null" ||
			body.RequestID != req.Header.Get("X-Request-ID") || response.Header().Get("X-Request-ID") != body.RequestID {
			t.Errorf("%s 未登录响应不符合 401 契约，收到 %d %s", key, response.Code, response.Body)
		}
	}
	if checked == 0 {
		t.Fatal("未找到需要会话的 API")
	}
	t.Logf("已逐一检查 %d 个会话保护入口", checked)
}

// TestAPIContentCredential 确认正文由短期凭证保护，跨域预检可达，拒绝响应也禁止缓存。
func TestAPIContentCredential(t *testing.T) {
	engine := newTestEngine()
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
		want := http.StatusUnauthorized
		if method == http.MethodOptions {
			want = http.StatusNoContent
		}
		req := httptest.NewRequest(method, "/api/v1/directory/content", nil)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		if response.Code != want || response.Header().Get("Cache-Control") != "private, no-store" {
			t.Errorf("%s 无正文凭证时应返回 %d 且不可缓存，收到 %d %v", method, want, response.Code, response.Header())
		}
	}
}
