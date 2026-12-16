package webui

import (
	"embed"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

//go:embed all:dist
var embeddedFS embed.FS

// RegisterRoutes mounts the WebUI SPA handler onto router for all non-/api routes.
// If customDir is non-empty and exists on disk, files are served from customDir;
// otherwise the embedded dist bundle is served.
func RegisterRoutes(router *gin.Engine, customDir string) {
	var rootFS fs.FS
	if trimmed := strings.TrimSpace(customDir); trimmed != "" {
		if info, err := os.Stat(trimmed); err == nil && info.IsDir() {
			rootFS = os.DirFS(trimmed)
		}
	}
	if rootFS == nil {
		sub, err := fs.Sub(embeddedFS, "dist")
		if err != nil {
			return
		}
		rootFS = sub
	}

	fileServer := http.FileServer(http.FS(rootFS))

	router.NoRoute(func(c *gin.Context) {
		reqPath := c.Request.URL.Path
		if reqPath == "/api" || strings.HasPrefix(reqPath, "/api/") {
			c.JSON(http.StatusNotFound, gin.H{"error": "api endpoint not found"})
			return
		}
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.Status(http.StatusMethodNotAllowed)
			return
		}

		cleanPath := strings.TrimPrefix(path.Clean("/"+reqPath), "/")
		if cleanPath == "" {
			serveIndexHTML(c, rootFS)
			return
		}

		if info, err := fs.Stat(rootFS, cleanPath); err == nil && !info.IsDir() {
			if strings.HasPrefix(cleanPath, "assets/") {
				c.Header("Cache-Control", "public, max-age=31536000, immutable")
			}
			fileServer.ServeHTTP(c.Writer, c.Request)
			return
		}

		// SPA fallback to index.html
		serveIndexHTML(c, rootFS)
	})
}

func serveIndexHTML(c *gin.Context, rootFS fs.FS) {
	f, err := rootFS.Open("index.html")
	if err != nil {
		c.String(http.StatusNotFound, "WebUI index.html not found")
		return
	}
	defer f.Close()

	data, err := io.ReadAll(f)
	if err != nil {
		c.String(http.StatusInternalServerError, "Failed to read WebUI index.html")
		return
	}

	contentType := mime.TypeByExtension(filepath.Ext("index.html"))
	if contentType == "" {
		contentType = "text/html; charset=utf-8"
	}
	c.Header("Cache-Control", "no-cache")
	c.Data(http.StatusOK, contentType, data)
}
