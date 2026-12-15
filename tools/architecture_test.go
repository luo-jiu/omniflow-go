package tools

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"
)

const internalPath = "omniflow-go/internal/"

// 用完整路径段比较，避免把同名前缀的包也识别为驱动或内部层。
func under(name string, roots ...string) bool {
	for _, root := range roots {
		if name == root || strings.HasPrefix(name, root+"/") {
			return true
		}
	}
	return false
}

func forbiddenImport(file, pkg string) bool {
	local := strings.TrimPrefix(pkg, internalPath)
	if local == pkg {
		local = ""
	}
	if under(local, "bootstrap", "server") {
		return true
	}
	gin := under(pkg, "github.com/gin-gonic/gin")
	if under(file, "internal/repository") {
		return gin || under(local, "usecase", "transport")
	}
	if under(pkg, "database/sql", "gorm.io", "github.com/jackc/pgx", "github.com/lib/pq",
		"github.com/minio/minio-go", "github.com/redis/go-redis", "github.com/go-redis/redis") {
		return true
	}
	switch {
	case under(file, "internal/domain"):
		return gin || under(local, "usecase", "repository", "transport", "storage")
	case under(file, "internal/usecase"):
		// 当前业务编排仍使用 repository 根包的仓储和事务类型。
		return gin || under(local, "transport") || strings.HasPrefix(local, "repository/")
	case under(file, "cmd/cli", "internal/transport/cli"):
		return gin || under(local, "usecase", "repository", "storage", "transport/http")
	default:
		return under(local, "repository")
	}
}

func TestProductionLayers(t *testing.T) {
	root := os.DirFS("..")
	fset := token.NewFileSet()
	for _, dir := range []string{"internal/domain", "internal/repository", "internal/usecase", "internal/transport", "cmd/cli"} {
		err := fs.WalkDir(root, dir, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() && entry.Name() == "testdata" {
				return fs.SkipDir
			}
			if entry.IsDir() || path.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			source, err := fs.ReadFile(root, name)
			if err != nil {
				return err
			}
			file, err := parser.ParseFile(fset, name, source, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			contextName := ""
			for _, spec := range file.Imports {
				pkg, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return err
				}
				if pkg == "context" {
					contextName = pkg
					if spec.Name != nil {
						contextName = spec.Name.Name
					}
				}
				if forbiddenImport(name, pkg) {
					t.Errorf("%s: forbidden cross-layer import %q", fset.Position(spec.Pos()), pkg)
				}
			}
			if under(name, "internal/repository/postgres/impl", "internal/repository/redis") {
				for _, decl := range file.Decls {
					if fn, ok := decl.(*ast.FuncDecl); ok && missingRepositoryContext(fn, contextName) {
						t.Errorf("%s: %s must receive context.Context first", fset.Position(fn.Pos()), fn.Name.Name)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func missingRepositoryContext(fn *ast.FuncDecl, contextName string) bool {
	if fn.Recv == nil || !fn.Name.IsExported() || fn.Name.Name == "WithTx" {
		return false
	}
	recv := fn.Recv.List[0].Type
	if ptr, ok := recv.(*ast.StarExpr); ok {
		recv = ptr.X
	}
	if id, ok := recv.(*ast.Ident); !ok || !strings.HasSuffix(id.Name, "Repository") {
		return false
	}
	if fn.Type.Params.NumFields() == 0 {
		return true
	}
	first, ok := fn.Type.Params.List[0].Type.(*ast.SelectorExpr)
	if !ok || first.Sel.Name != "Context" {
		return true
	}
	id, ok := first.X.(*ast.Ident)
	return !ok || id.Name != contextName
}

func TestLayerPolicy(t *testing.T) {
	for _, tc := range []struct {
		file, pkg string
		forbidden bool
	}{
		{"internal/domain/user/user.go", "gorm.io/gorm/clause", true},
		{"internal/repository/redis/session.go", internalPath + "transport/http/handler", true},
		{"internal/usecase/migration.go", internalPath + "repository/postgres/impl/migration", true},
		{"internal/usecase/upload_session.go", internalPath + "repository/postgres/impl/uploadsession", true},
		{"internal/usecase/file.go", internalPath + "repository", false},
		{"internal/usecase/file.go", "github.com/minio/minio-go/v7", true},
		{"internal/usecase/file.go", "github.com/redis/go-redis/v9", true},
		{"internal/transport/cli/client.go", internalPath + "repository/postgres/query", true},
		{"cmd/cli/main.go", internalPath + "usecase", true},
		{"internal/transport/http/handler/storage_config.go", internalPath + "repository/object", true},
		{"internal/transport/http/handler/file.go", "database/sql", true},
		{"internal/transport/http/handler/file.go", internalPath + "usecase", false},
		{"internal/usecase/file.go", "github.com/minio/minio-go-other", false},
		{"internal/repository/postgres/impl/node.go", "gorm.io/gorm", false},
	} {
		if forbiddenImport(tc.file, tc.pkg) != tc.forbidden {
			t.Errorf("%s importing %s: want forbidden=%v", tc.file, tc.pkg, tc.forbidden)
		}
	}
}
