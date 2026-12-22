package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sunshow/agentgear/proxy/internal/config"
	"github.com/sunshow/agentgear/proxy/internal/storage"
)

type s3SettingsRequest struct {
	Enabled            bool   `json:"enabled"`
	Endpoint           string `json:"endpoint"`
	Region             string `json:"region"`
	Bucket             string `json:"bucket"`
	AccessKeyID        string `json:"access_key_id"`
	SecretAccessKey    string `json:"secret_access_key"`
	ClearSecret        bool   `json:"clear_secret"`
	Prefix             string `json:"prefix"`
	ForcePathStyle     bool   `json:"force_path_style"`
	PublicBaseURL      string `json:"public_base_url"`
	PresignExpiryHours int    `json:"presign_expiry_hours"`
	MaxImageBytes      int64  `json:"max_image_bytes"`
}

func toS3SettingsResponse(cfg config.S3Config) gin.H {
	norm := cfg.Normalized()
	return gin.H{
		"enabled":               norm.Enabled,
		"active":                norm.Active(),
		"endpoint":              norm.Endpoint,
		"region":                norm.Region,
		"bucket":                norm.Bucket,
		"access_key_id":         norm.AccessKeyID,
		"has_secret_access_key": strings.TrimSpace(norm.SecretAccessKey) != "",
		"prefix":                norm.Prefix,
		"force_path_style":      norm.ForcePathStyle,
		"public_base_url":       norm.PublicBaseURL,
		"presign_expiry_hours":  norm.PresignExpiryHours,
		"max_image_bytes":       norm.MaxImageBytes,
	}
}

func (s *Server) resolveS3ConfigFromRequest(req s3SettingsRequest) config.S3Config {
	var existing config.S3Config
	if s.configWriter != nil {
		existing = s.configWriter.GetS3Config()
	}
	secret := strings.TrimSpace(req.SecretAccessKey)
	if req.ClearSecret {
		secret = ""
	} else if secret == "" {
		secret = existing.SecretAccessKey
	}

	return config.S3Config{
		Enabled:            req.Enabled,
		Endpoint:           req.Endpoint,
		Region:             req.Region,
		Bucket:             req.Bucket,
		AccessKeyID:        req.AccessKeyID,
		SecretAccessKey:    secret,
		Prefix:             req.Prefix,
		ForcePathStyle:     req.ForcePathStyle,
		PublicBaseURL:      req.PublicBaseURL,
		PresignExpiryHours: req.PresignExpiryHours,
		MaxImageBytes:      req.MaxImageBytes,
	}.Normalized()
}

func (s *Server) getS3Settings(c *gin.Context) {
	if s.configWriter == nil {
		c.JSON(http.StatusOK, toS3SettingsResponse(config.S3Config{}))
		return
	}
	c.JSON(http.StatusOK, toS3SettingsResponse(s.configWriter.GetS3Config()))
}

func (s *Server) updateS3Settings(c *gin.Context) {
	if s.configWriter == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "config writer is not initialized"})
		return
	}
	var req s3SettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	next := s.resolveS3ConfigFromRequest(req)
	if next.Enabled && !next.IsConfigured() {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": fmt.Sprintf("S3 storage is enabled but missing required fields: %s",
				strings.Join(next.MissingCredentialKeys(), ", ")),
		})
		return
	}
	if err := s.configWriter.UpdateS3Config(next); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if s.onGatewaysChanged != nil {
		if err := s.onGatewaysChanged(); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("saved S3 config, but hot-reload failed: %v", err)})
			return
		}
	}
	c.JSON(http.StatusOK, toS3SettingsResponse(next))
}

func (s *Server) testS3Connection(c *gin.Context) {
	var req s3SettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	resolved := s.resolveS3ConfigFromRequest(req)
	if !resolved.IsConfigured() {
		c.JSON(http.StatusBadRequest, gin.H{
			"ok": false,
			"error": fmt.Sprintf("incomplete S3 credentials (missing: %s)",
				strings.Join(resolved.MissingCredentialKeys(), ", ")),
		})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	s3Store, err := storage.NewS3Storage(ctx, storage.S3Params{
		Endpoint:           resolved.Endpoint,
		Region:             resolved.Region,
		Bucket:             resolved.Bucket,
		AccessKeyID:        resolved.AccessKeyID,
		SecretAccessKey:    resolved.SecretAccessKey,
		ForcePathStyle:     resolved.ForcePathStyle,
		PublicBaseURL:      resolved.PublicBaseURL,
		PresignExpiryHours: resolved.PresignExpiryHours,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": err.Error()})
		return
	}
	if err := s3Store.HeadBucket(ctx); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"ok": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "message": "S3 bucket connection succeeded"})
}
