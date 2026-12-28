package app

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/gin-gonic/gin"
	swaggerfiles "github.com/swaggo/files/v2"

	"github.com/IndraNurfa/lobby-padel-api/internal/api"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// Replaces the initializer Swagger UI ships with, which loads a demo contract.
// validatorUrl null keeps the page from sending the contract to swagger.io.
const docsInitializer = `window.onload = () => {
  window.ui = SwaggerUIBundle({
    url: "openapi.json",
    dom_id: "#swagger-ui",
    presets: [SwaggerUIBundle.presets.apis, SwaggerUIStandalonePreset],
    layout: "StandaloneLayout",
    validatorUrl: null,
  });
};
`

// The files the page needs, and nothing else from the distribution.
var docsAssets = map[string]string{
	"index.html":                      "text/html; charset=utf-8",
	"index.css":                       "text/css; charset=utf-8",
	"swagger-ui.css":                  "text/css; charset=utf-8",
	"swagger-ui-bundle.js":            "text/javascript; charset=utf-8",
	"swagger-ui-standalone-preset.js": "text/javascript; charset=utf-8",
	"favicon-16x16.png":               "image/png",
	"favicon-32x32.png":               "image/png",
}

// mountDocs serves Swagger UI and the contract at /docs. The caller mounts it
// only when SWAGGER_ENABLED is true, which configuration forbids in production.
func mountDocs(router gin.IRouter) error {
	spec, err := api.GetSpec()
	if err != nil {
		return fmt.Errorf("docs: %w", err)
	}
	// Relative, so "Try it out" calls whichever host served the page.
	spec.Servers = openapi3.Servers{{URL: "/"}}
	contract, err := json.Marshal(spec)
	if err != nil {
		return fmt.Errorf("docs: %w", err)
	}

	router.GET("/docs", func(c *gin.Context) { c.Redirect(http.StatusMovedPermanently, "/docs/") })
	router.GET("/docs/*file", func(c *gin.Context) {
		name := strings.TrimPrefix(c.Param("file"), "/")
		switch name {
		case "openapi.json":
			c.Data(http.StatusOK, "application/json", contract)
			return
		case "swagger-initializer.js":
			c.Data(http.StatusOK, "text/javascript; charset=utf-8", []byte(docsInitializer))
			return
		case "":
			name = "index.html"
		}
		if kind, ok := docsAssets[name]; ok {
			if body, err := fs.ReadFile(swaggerfiles.FS, name); err == nil {
				c.Data(http.StatusOK, kind, body)
				return
			}
		}
		httpx.Fail(c, problem.New(problem.NotFound, "The requested resource does not exist."))
	})
	return nil
}
