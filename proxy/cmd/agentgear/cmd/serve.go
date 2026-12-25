package cmd

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cobra"
	"github.com/sunshow/agentgear/proxy/internal/api"
	"github.com/sunshow/agentgear/proxy/internal/audio"
	"github.com/sunshow/agentgear/proxy/internal/config"
	"github.com/sunshow/agentgear/proxy/internal/logger"
	"github.com/sunshow/agentgear/proxy/internal/memory"
	"github.com/sunshow/agentgear/proxy/internal/proxy"
	"github.com/sunshow/agentgear/proxy/internal/routing"
	"github.com/sunshow/agentgear/proxy/internal/storage"
	"github.com/sunshow/agentgear/proxy/internal/tagging"
	"github.com/sunshow/agentgear/proxy/internal/transformer"
	"github.com/sunshow/agentgear/proxy/internal/video"
)

var configPath string

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the proxy server",
	Long:  "Start the AgentGear proxy server with gateway routing, transformers, and API management.",
	RunE:  runServeE,
}

func init() {
	serveCmd.Flags().StringVarP(&configPath, "config", "c", "", "path to config file")

	// Make serve the default command when no subcommand is specified
	rootCmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runServeE(cmd, args)
	}
	// Copy the config flag to root as well for backward compatibility
	rootCmd.Flags().StringVarP(&configPath, "config", "c", "", "path to config file")
}

func runServeE(cmd *cobra.Command, args []string) error {
	runServe(cmd, args)
	return nil
}

func runServe(cmd *cobra.Command, args []string) {
	// Determine actual config file path
	actualConfigPath := configPath
	if actualConfigPath == "" {
		actualConfigPath = "./configs/config.yaml"
	}

	cfg, err := config.Load(actualConfigPath)
	if err != nil {
		log.Fatalf("failed to load config: %v", err)
	}

	log.Printf("=== Configuration Loaded ===")
	log.Printf("Server: host=%s, port=%d, api_port=%d", cfg.Server.Host, cfg.Server.Port, cfg.Server.APIPort)
	log.Printf("Gateways: %d configured", len(cfg.Gateways))
	for _, gw := range cfg.Gateways {
		log.Printf("  - %s: path=%s, upstream=%s, enabled=%v", gw.Name, gw.Path, gw.Upstream, gw.Enabled)
	}
	log.Printf("Logging: enabled=%v, dir=%s", cfg.Logging.Enabled, cfg.Logging.Dir)
	log.Printf("Memory: max_connections=%d, retention=%dm", cfg.Memory.MaxConnections, cfg.Memory.RetentionMinutes)
	log.Printf("ThinkingStore: max_entries=%d, ttl=%dm", cfg.ThinkingStore.MaxEntries, cfg.ThinkingStore.EntryTTLMinutes)
	log.Printf("Tagging: %d rules", len(cfg.Tagging.Rules))
	log.Printf("Routing: %d rules", len(cfg.Routing.Rules))
	log.Printf("Transformers: %d definitions, %d mappings", len(cfg.Transformers.Definitions), len(cfg.Transformers.Mappings))
	log.Printf("S3: enabled=%v, active=%v, bucket=%s", cfg.S3.Enabled, cfg.S3.Active(), cfg.S3.Bucket)
	log.Printf("===========================\n")

	// Shared session log toggle across all handlers and API server
	var sessionLogEnabled atomic.Bool
	sessionLogEnabled.Store(cfg.Logging.Enabled)

	// Business logger: always enabled for tagging/transformer/mapping logs
	businessLogger, err := logger.NewBusinessLogger(cfg.Logging.Dir)
	if err != nil {
		log.Fatalf("failed to create business logger: %v", err)
	}
	defer businessLogger.Sync()

	// Initialize config writer for CRUD operations
	configWriter := config.NewConfigWriter(actualConfigPath, cfg)
	defer configWriter.Close()

	// Initialize memory store
	memoryStore := memory.NewConnectionStore(cfg.Memory)
	defer memoryStore.Close()

	// Initialize thinking store
	thinkingStore := memory.NewThinkingStore(cfg.ThinkingStore)
	defer thinkingStore.Close()

	// Initialize tagging engine
	taggingEngine := tagging.NewEngine(cfg.Tagging)

	// Initialize routing engine
	routingEngine := routing.NewEngine(cfg.Routing)

	// Initialize transformer registry (always initialize for API management)
	transformerRegistry := transformer.NewRegistry(cfg.Transformers)

	// Initialize WebSocket hub
	wsHub := api.NewWSHub(businessLogger.Logger)
	go wsHub.Run()

	// Video protocol gateways share one task store. bbolt allows a single
	// process-wide open of the file, so the store is created once and passed
	// to every adapter.
	var (
		routerMu      sync.Mutex
		videoStore    *video.Store
		videoAdapters []video.Adapter
		audioStore    *audio.Store
		audioAdapters []audio.Adapter
		activeRouter  atomic.Pointer[gin.Engine]
	)
	defer func() {
		routerMu.Lock()
		defer routerMu.Unlock()
		for _, adapter := range audioAdapters {
			if err := adapter.Close(); err != nil {
				businessLogger.Sugar().Errorf("audio adapter close error: %v", err)
			}
		}
		if audioStore != nil {
			if err := audioStore.Close(); err != nil {
				businessLogger.Sugar().Errorf("audio store close error: %v", err)
			}
		}
		for _, adapter := range videoAdapters {
			if err := adapter.Close(); err != nil {
				businessLogger.Sugar().Errorf("video adapter close error: %v", err)
			}
		}
		if videoStore != nil {
			if err := videoStore.Close(); err != nil {
				businessLogger.Sugar().Errorf("video store close error: %v", err)
			}
		}
	}()

	buildAndSwapProxyRouter := func() (int, error) {
		routerMu.Lock()
		defer routerMu.Unlock()

		gin.SetMode(gin.ReleaseMode)
		r := gin.New()
		r.Use(gin.Recovery())

		r.GET("/health", func(c *gin.Context) {
			c.JSON(200, gin.H{"status": "ok"})
		})

		var (
			newVideoAdapters []video.Adapter
			newAudioAdapters []audio.Adapter
			s3Uploader       *storage.ImageUploader
			s3ObjectStore    storage.ObjectStorage
		)
		s3Cfg := configWriter.GetS3Config()
		if s3Cfg.Enabled {
			if !s3Cfg.IsConfigured() {
				businessLogger.Sugar().Warnf("S3 storage is enabled but credentials are incomplete (missing: %v); base64 image offload stays disabled",
					s3Cfg.MissingCredentialKeys())
			} else {
				norm := s3Cfg.Normalized()
				s3Store, s3Err := storage.NewS3Storage(context.Background(), storage.S3Params{
					Endpoint:           norm.Endpoint,
					Region:             norm.Region,
					Bucket:             norm.Bucket,
					AccessKeyID:        norm.AccessKeyID,
					SecretAccessKey:    norm.SecretAccessKey,
					ForcePathStyle:     norm.ForcePathStyle,
					PublicBaseURL:      norm.PublicBaseURL,
					PresignExpiryHours: norm.PresignExpiryHours,
				})
				if s3Err != nil {
					businessLogger.Sugar().Errorf("Failed to initialize S3 storage client: %v; base64 image offload stays disabled", s3Err)
				} else {
					s3ObjectStore = s3Store
					s3Uploader = storage.NewImageUploader(s3Store, norm.Prefix, norm.MaxImageBytes)
					businessLogger.Sugar().Infof("S3 image offload active: bucket=%s endpoint=%s prefix=%s public_url=%v",
						norm.Bucket, norm.Endpoint, norm.Prefix, norm.PublicBaseURL != "")
				}
			}
		}

		var asrAudioUploader *audio.ASRAudioUploader
		if s3ObjectStore != nil {
			norm := s3Cfg.Normalized()
			asrAudioUploader = audio.NewASRAudioUploader(s3ObjectStore, norm.Prefix+"asr/", int64(cfg.Audio.MaxRequestMB)<<20)
			businessLogger.Sugar().Infof("S3 audio uploader active for SeedASR AUC: prefix=%s", norm.Prefix+"asr/")
		}

		enabledGateways := 0
		gateways := configWriter.GetGateways()

		for _, gw := range gateways {
			if !gw.Enabled {
				continue
			}
			enabledGateways++

			if gw.Protocol == audio.Protocol {
				if audioStore == nil {
					opened, err := audio.OpenStore(cfg.Audio.StorePath, time.Duration(cfg.Audio.TaskTTLHours)*time.Hour)
					if err != nil {
						return 0, fmt.Errorf("failed to open audio task store: %w", err)
					}
					audioStore = opened
				}
				apiKey := cfg.Audio.APIKey
				requestTimeout := time.Duration(cfg.Audio.RequestTimeoutSeconds) * time.Second
				if gw.Timeout > 0 {
					requestTimeout = time.Duration(gw.Timeout) * time.Second
				}
				var models map[string]string
				var billing *audio.BillingConfig
				if gw.Audio != nil {
					if gw.Audio.APIKey != "" {
						apiKey = gw.Audio.APIKey
					}
					models = gw.Audio.Models
					if b := gw.Audio.Billing; b != nil && b.Enabled {
						billing = &audio.BillingConfig{
							Sub2APIURL:     b.Sub2APIURL,
							APIKey:         b.APIKey,
							StubAPIKey:     b.StubAPIKey,
							RequestTimeout: time.Duration(b.RequestTimeoutSeconds) * time.Second,
							RetryInterval:  time.Duration(b.RetryIntervalSeconds) * time.Second,
							Models: audio.BillingModels{
								Text:           b.Models.Text,
								Reference:      b.Models.Reference,
								VideoReference: b.Models.VideoReference,
								Dubbing:        b.Models.Dubbing,
								Separation:     b.Models.Separation,
							},
						}
					}
				}
				audioAdapter, err := audio.NewAdapter(audio.Config{
					Prefix:          gw.Path,
					Upstream:        gw.Upstream,
					APIKey:          apiKey,
					Models:          models,
					RequestTimeout:  requestTimeout,
					MaxRequestBytes: int64(cfg.Audio.MaxRequestMB) << 20,
					Store:           audioStore,
					StorePath:       cfg.Audio.StorePath,
					TaskTTL:         time.Duration(cfg.Audio.TaskTTLHours) * time.Hour,
					Billing:         billing,
				}, businessLogger.Logger)
				if err != nil {
					return 0, fmt.Errorf("failed to start audio gateway %s: %w", gw.Name, err)
				}
				audioAdapter.Register(r)
				newAudioAdapters = append(newAudioAdapters, audioAdapter)
				businessLogger.Sugar().Infof("Audio gateway '%s' registered: %s/* protocol=%s -> %s (billing=%v)",
					gw.Name, gw.Path, gw.Protocol, gw.Upstream, billing != nil)
				continue
			}

			if gw.Protocol == audio.TTSProtocol {
				if audioStore == nil {
					opened, err := audio.OpenStore(cfg.Audio.StorePath, time.Duration(cfg.Audio.TaskTTLHours)*time.Hour)
					if err != nil {
						return 0, fmt.Errorf("failed to open audio task store: %w", err)
					}
					audioStore = opened
				}
				requestTimeout := time.Duration(cfg.Audio.RequestTimeoutSeconds) * time.Second
				if gw.Timeout > 0 {
					requestTimeout = time.Duration(gw.Timeout) * time.Second
				}
				var (
					apiKey  string
					billing *audio.TTSBillingConfig
				)
				if gw.TTS != nil {
					apiKey = gw.TTS.APIKey
					if b := gw.TTS.Billing; b != nil && b.Enabled {
						billing = &audio.TTSBillingConfig{
							Sub2APIURL:     b.Sub2APIURL,
							APIKey:         b.APIKey,
							StubAPIKey:     b.StubAPIKey,
							Model:          b.Model,
							RequestTimeout: time.Duration(b.RequestTimeoutSeconds) * time.Second,
							RetryInterval:  time.Duration(b.RetryIntervalSeconds) * time.Second,
						}
					}
				}
				ttsAdapter, err := audio.NewTTSAdapter(audio.TTSConfig{
					Prefix:          gw.Path,
					Upstream:        gw.Upstream,
					APIKey:          apiKey,
					RequestTimeout:  requestTimeout,
					MaxRequestBytes: int64(cfg.Audio.MaxRequestMB) << 20,
					Store:           audioStore,
					StorePath:       cfg.Audio.StorePath,
					TaskTTL:         time.Duration(cfg.Audio.TaskTTLHours) * time.Hour,
					Billing:         billing,
				}, businessLogger.Logger)
				if err != nil {
					return 0, fmt.Errorf("failed to start tts gateway %s: %w", gw.Name, err)
				}
				ttsAdapter.Register(r)
				newAudioAdapters = append(newAudioAdapters, ttsAdapter)
				businessLogger.Sugar().Infof("SeedTTS gateway '%s' registered: %s/* protocol=%s -> %s (billing=%v)",
					gw.Name, gw.Path, gw.Protocol, gw.Upstream, billing != nil)
				continue
			}

			if gw.Protocol == audio.ASRProtocol || gw.Protocol == audio.ASRAUCProtocol {
				isAUC := gw.Protocol == audio.ASRAUCProtocol
				if audioStore == nil {
					opened, err := audio.OpenStore(cfg.Audio.StorePath, time.Duration(cfg.Audio.TaskTTLHours)*time.Hour)
					if err != nil {
						return 0, fmt.Errorf("failed to open audio task store: %w", err)
					}
					audioStore = opened
				}
				requestTimeout := time.Duration(cfg.Audio.RequestTimeoutSeconds) * time.Second
				if gw.Timeout > 0 {
					requestTimeout = time.Duration(gw.Timeout) * time.Second
				}
				var (
					apiKey     string
					resourceID string
					billing    *audio.ASRBillingConfig
				)
				if gw.ASR != nil {
					apiKey = gw.ASR.APIKey
					resourceID = gw.ASR.ResourceID
					if b := gw.ASR.Billing; b != nil && b.Enabled {
						billing = &audio.ASRBillingConfig{
							Sub2APIURL:     b.Sub2APIURL,
							APIKey:         b.APIKey,
							StubAPIKey:     b.StubAPIKey,
							Model:          b.Model,
							RequestTimeout: time.Duration(b.RequestTimeoutSeconds) * time.Second,
							RetryInterval:  time.Duration(b.RetryIntervalSeconds) * time.Second,
						}
					}
				}
				asrCfg := audio.ASRConfig{
					Prefix:          gw.Path,
					Upstream:        gw.Upstream,
					APIKey:          apiKey,
					ResourceID:      resourceID,
					RequestTimeout:  requestTimeout,
					MaxRequestBytes: int64(cfg.Audio.MaxRequestMB) << 20,
					Store:           audioStore,
					StorePath:       cfg.Audio.StorePath,
					TaskTTL:         time.Duration(cfg.Audio.TaskTTLHours) * time.Hour,
					Billing:         billing,
				}
				var asrAdapter audio.Adapter
				var err error
				if isAUC {
					asrAdapter, err = audio.NewASRAUCAdapter(asrCfg, asrAudioUploader, businessLogger.Logger)
				} else {
					asrAdapter, err = audio.NewASRAdapter(asrCfg, businessLogger.Logger)
				}
				if err != nil {
					return 0, fmt.Errorf("failed to start asr gateway %s: %w", gw.Name, err)
				}
				asrAdapter.Register(r)
				newAudioAdapters = append(newAudioAdapters, asrAdapter)
				businessLogger.Sugar().Infof("SeedASR gateway '%s' registered: %s/* protocol=%s -> %s (billing=%v, auc=%v)",
					gw.Name, gw.Path, gw.Protocol, gw.Upstream, billing != nil, isAUC)
				continue
			}

			if gw.Protocol != "" {
				if videoStore == nil {
					opened, err := video.OpenStore(cfg.Video.StorePath, time.Duration(cfg.Video.TaskTTLHours)*time.Hour)
					if err != nil {
						return 0, fmt.Errorf("failed to open video task store: %w", err)
					}
					videoStore = opened
				}
				apiKey := cfg.Video.APIKey
				publicBaseURL := cfg.Video.PublicBaseURL
				var (
					models  map[string]string
					billing *video.SeedanceBillingConfig
				)
				if gw.Video != nil {
					if gw.Video.APIKey != "" {
						apiKey = gw.Video.APIKey
					}
					if gw.Video.PublicBaseURL != "" {
						publicBaseURL = gw.Video.PublicBaseURL
					}
					models = gw.Video.Models
					if b := gw.Video.Billing; b != nil && b.Enabled {
						tiers := make([]video.SeedanceBillingTier, 0, len(b.Models))
						for _, tier := range b.Models {
							tiers = append(tiers, video.SeedanceBillingTier{
								Model:        tier.Model,
								Resolution:   tier.Resolution,
								VideoInput:   tier.VideoInput,
								BillingModel: tier.BillingModel,
							})
						}
						billing = &video.SeedanceBillingConfig{
							Sub2APIURL:     b.Sub2APIURL,
							APIKey:         b.APIKey,
							StubAPIKey:     b.StubAPIKey,
							RequestTimeout: time.Duration(b.RequestTimeoutSeconds) * time.Second,
							RetryInterval:  time.Duration(b.RetryIntervalSeconds) * time.Second,
							Models:         tiers,
						}
					}
				}
				createTimeout := time.Duration(cfg.Video.CreateTimeoutSeconds) * time.Second
				if gw.Timeout > 0 {
					createTimeout = time.Duration(gw.Timeout) * time.Second
				}
				gatewayUploader := s3Uploader
				if gw.Video != nil && gw.Video.S3Enabled != nil && !*gw.Video.S3Enabled {
					gatewayUploader = nil
				}
				videoAdapter, err := video.NewAdapter(video.Config{
					Protocol:      gw.Protocol,
					Prefix:        gw.Path,
					Upstream:      gw.Upstream,
					APIKey:        apiKey,
					PublicBaseURL: publicBaseURL,
					Store:         videoStore,
					StorePath:     cfg.Video.StorePath,
					TaskTTL:       time.Duration(cfg.Video.TaskTTLHours) * time.Hour,
					CreateTimeout: createTimeout,
					QueryTimeout:  time.Duration(cfg.Video.QueryTimeoutSeconds) * time.Second,
					CacheTTL:      time.Duration(cfg.Video.CacheTTLMs) * time.Millisecond,
					Models:        models,
					Billing:       billing,
					ImageUploader: gatewayUploader,
				}, businessLogger.Logger)
				if err != nil {
					return 0, fmt.Errorf("failed to start video gateway %s: %w", gw.Name, err)
				}
				videoAdapter.Register(r)
				newVideoAdapters = append(newVideoAdapters, videoAdapter)
				businessLogger.Sugar().Infof("Video gateway '%s' registered: %s/* protocol=%s -> %s (s3_offload=%v)",
					gw.Name, gw.Path, gw.Protocol, gw.Upstream, gatewayUploader != nil)
				continue
			}

			proxyHandler := proxy.NewHandler(proxy.Config{
				GatewayName:         gw.Name,
				GatewayPath:         gw.Path,
				UpstreamURL:         gw.Upstream,
				UpstreamType:        gw.Type,
				Passthrough:         gw.Passthrough,
				DefaultAction:       gw.DefaultAction,
				DefaultAPIKey:       gw.APIKey,
				DefaultAuthHeader:   gw.AuthHeader,
				DefaultBlockStatus:  gw.DefaultBlockStatus,
				DefaultBlockMessage: gw.DefaultBlockMessage,
				Timeout:             time.Duration(gw.Timeout) * time.Second,
				BusinessLogger:      businessLogger.Logger,
				LogDir:              cfg.Logging.Dir,
				LogEnabled:          &sessionLogEnabled,
				MemoryStore:         memoryStore,
				ThinkingStore:       thinkingStore,
				TaggingEngine:       taggingEngine,
				RoutingEngine:       routingEngine,
				TransformerRegistry: transformerRegistry,
				WSHub:               wsHub,
			})

			mountPath := strings.TrimRight(gw.Path, "/")
			pattern := mountPath + "/*path"
			if mountPath == "" {
				pattern = "/*path"
			}
			r.Any(pattern, proxyHandler.ProxyRequest)
			businessLogger.Sugar().Infof("Gateway '%s' registered: %s -> %s (passthrough=%v, default_action=%s)",
				gw.Name, pattern, gw.Upstream, gw.Passthrough, gw.DefaultAction)
		}

		oldAdapters := videoAdapters
		oldAudioAdapters := audioAdapters
		videoAdapters = newVideoAdapters
		audioAdapters = newAudioAdapters
		activeRouter.Store(r)

		for _, adapter := range oldAdapters {
			_ = adapter.Close()
		}
		for _, adapter := range oldAudioAdapters {
			_ = adapter.Close()
		}

		return enabledGateways, nil
	}

	enabledGateways, err := buildAndSwapProxyRouter()
	if err != nil {
		log.Fatalf("%v", err)
	}

	// Start API & WebUI server in goroutine
	if cfg.Server.APIPort > 0 {
		apiServer := api.NewServer(api.Config{
			Host:              cfg.Server.APIHost,
			Port:              cfg.Server.APIPort,
			Store:             memoryStore,
			Tagging:           taggingEngine,
			Routing:           routingEngine,
			Transformer:       transformerRegistry,
			ConfigWriter:      configWriter,
			Auth:              cfg.Server.Auth,
			Logger:            businessLogger.Logger,
			SessionLogEnabled: &sessionLogEnabled,
			WebUIDir:          cfg.Server.WebUIDir,
			OnGatewaysChanged: func() error {
				_, reloadErr := buildAndSwapProxyRouter()
				if reloadErr != nil {
					businessLogger.Sugar().Errorf("failed to hot-reload gateways: %v", reloadErr)
				}
				return reloadErr
			},
		})
		apiServer.SetWSHub(wsHub)

		go func() {
			if err := apiServer.Run(); err != nil {
				businessLogger.Sugar().Errorf("API server error: %v", err)
			}
		}()
		businessLogger.Sugar().Infof("API & WebUI server starting on http://%s:%d", cfg.Server.APIHost, cfg.Server.APIPort)
	}

	if enabledGateways == 0 {
		log.Printf("warning: no enabled gateways configured")
	}

	addr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
	businessLogger.Sugar().Infof("AgentGear proxy starting on %s with %d gateway(s)", addr, enabledGateways)

	proxyHTTPServer := &http.Server{
		Addr: addr,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if r := activeRouter.Load(); r != nil {
				r.ServeHTTP(w, req)
				return
			}
			http.Error(w, "proxy router not ready", http.StatusServiceUnavailable)
		}),
	}

	if err := proxyHTTPServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("failed to start server: %v", err)
	}
}
