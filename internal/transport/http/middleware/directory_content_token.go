package middleware

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// DirectoryContentPath 仅使用短期文件凭证鉴权的路由。
const DirectoryContentPath = "/api/v1/directory/content"

const directoryContentTokenKey = "directory_content_token"

// ExtractDirectoryContentToken 在访问日志和异常恢复之前移除 URL 中的敏感凭证。
func ExtractDirectoryContentToken() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		request := ctx.Request
		if request.URL.Path == DirectoryContentPath {
			if token, ok := strings.CutPrefix(request.URL.RawQuery, "token="); ok && len(token) <= 4096 {
				ctx.Set(directoryContentTokenKey, token)
			}
			request.URL.RawQuery = ""
			request.URL.ForceQuery = false
			request.RequestURI = request.URL.EscapedPath()
		}
		ctx.Next()
	}
}

// DirectoryContentToken 读取从访问日志和异常恢复层隐藏的文件凭证。
func DirectoryContentToken(ctx *gin.Context) string {
	return ctx.GetString(directoryContentTokenKey)
}
