package api

import (
	"fmt"
	"net/http"
	"sync/atomic"

	"github.com/gin-gonic/gin"
	"github.com/sunshow/agentgear/proxy/internal/config"
	"github.com/sunshow/agentgear/proxy/internal/memory"
	"github.com/sunshow/agentgear/proxy/internal/routing"
	"github.com/sunshow/agentgear/proxy/internal/tagging"
	"github.com/sunshow/agentgear/proxy/internal/transformer"
	"github.com/sunshow/agentgear/proxy/internal/webui"
	"go.uber.org/zap"
)

type Server struct {
	router            *gin.Engine
	store             *memory.ConnectionStore
	tagging           *tagging.Engine
	routing           *routing.Engine
	transformer       *transformer.Registry
	configWriter      *config.ConfigWriter
	auth              *AuthManager
	logger            *zap.Logger
	sessionLogEnabled *atomic.Bool
	onGatewaysChanged func() error
	webUIDir          string
	addr              string
}

type Config struct {
	Host              string
	Port              int
	Store             *memory.ConnectionStore
	Tagging           *tagging.Engine
	Routing           *routing.Engine
	Transformer       *transformer.Registry
	ConfigWriter      *config.ConfigWriter
	Auth              config.AuthConfig
	Logger            *zap.Logger
	SessionLogEnabled *atomic.Bool
	OnGatewaysChanged func() error
	WebUIDir          string
}

func NewServer(cfg Config) *Server {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(corsMiddleware())

	routingEngine := cfg.Routing
	if routingEngine == nil {
		routingEngine = routing.NewEngine(routing.Config{})
	}

	s := &Server{
		router:            router,
		store:             cfg.Store,
		tagging:           cfg.Tagging,
		routing:           routingEngine,
		transformer:       cfg.Transformer,
		configWriter:      cfg.ConfigWriter,
		auth:              NewAuthManager(cfg.Auth),
		logger:            cfg.Logger,
		sessionLogEnabled: cfg.SessionLogEnabled,
		onGatewaysChanged: cfg.OnGatewaysChanged,
		webUIDir:          cfg.WebUIDir,
		addr:              fmt.Sprintf("%s:%d", cfg.Host, cfg.Port),
	}

	s.setupRoutes()
	return s
}

func corsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Vary", "Origin")
			c.Header("Access-Control-Allow-Credentials", "true")
		} else {
			c.Header("Access-Control-Allow-Origin", "*")
		}
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization")

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}

func (s *Server) setupRoutes() {
	// Public API endpoints
	publicAPI := s.router.Group("/api")
	{
		publicAPI.GET("/health", s.healthCheck)
		publicAPI.GET("/auth/status", s.getAuthStatus)
		publicAPI.POST("/auth/login", s.loginAuth)
		publicAPI.POST("/auth/logout", s.logoutAuth)
	}

	// Protected management API endpoints
	api := s.router.Group("/api")
	api.Use(s.authMiddleware(false))
	{
		api.GET("/auth/settings", s.getAuthSettings)
		api.PUT("/auth/settings", s.updateAuthSettings)

		api.GET("/stats", s.getStats)

		api.GET("/connections", s.listConnections)
		api.GET("/connections/:id", s.getConnection)
		api.DELETE("/connections", s.clearConnections)

		api.GET("/tags", s.listTags)

		api.GET("/tagging/rules", s.listTaggingRules)
		api.PUT("/tagging/rules/:name", s.updateTaggingRule)
		api.DELETE("/tagging/rules/:name", s.deleteTaggingRule)
		api.POST("/tagging/test", s.testTagging)

		// Transformer definitions API
		api.GET("/transformers/defs", s.listDefinitions)
		api.POST("/transformers/defs", s.createDefinition)
		api.PUT("/transformers/defs/:name", s.updateDefinition)
		api.DELETE("/transformers/defs/:name", s.deleteDefinition)

		// Mapping rules API
		api.GET("/mappings", s.listMappings)
		api.POST("/mappings", s.createMapping)
		api.PUT("/mappings/:name", s.updateMappingRule)
		api.DELETE("/mappings/:name", s.deleteMappingRule)

		// Routing rules API
		api.GET("/routing/rules", s.listRoutingRules)
		api.POST("/routing/rules", s.createRoutingRule)
		api.PUT("/routing/rules/:name", s.updateRoutingRule)
		api.DELETE("/routing/rules/:name", s.deleteRoutingRule)
		api.POST("/routing/test", s.testRouting)

		api.GET("/gateways", s.listGateways)
		api.POST("/gateways", s.createGateway)
		api.PUT("/gateways/:name", s.updateGateway)
		api.DELETE("/gateways/:name", s.deleteGateway)

		api.POST("/config/save", s.saveConfig)
		api.POST("/restart", s.restartProxy)

		// Session log toggle
		api.GET("/session-log", s.getSessionLogStatus)
		api.POST("/session-log", s.setSessionLogStatus)

		// S3 object storage settings
		api.GET("/s3/settings", s.getS3Settings)
		api.PUT("/s3/settings", s.updateS3Settings)
		api.POST("/s3/test", s.testS3Connection)
	}

	// Serve embedded or custom WebUI SPA for all non-/api routes
	webui.RegisterRoutes(s.router, s.webUIDir)
}

func (s *Server) Run() error {
	s.logger.Info("API server starting", zap.String("addr", s.addr))
	return s.router.Run(s.addr)
}

func (s *Server) Router() *gin.Engine {
	return s.router
}
