// Package config loads and validates Folio configuration.
package config

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/petal-labs/cortex/v2/pkg/cortex"
	"github.com/petal-labs/cortex/v2/pkg/mcpauth"
)

const (
	DefaultTokenEnvVar = "FOLIO_AUTH_TOKEN"
	DefaultRealm       = "folio"
	DefaultHost        = "127.0.0.1"
	DefaultPort        = 9820
	DefaultEndpoint    = "/mcp"
)

// Config holds all Folio configuration.
type Config struct {
	Cortex CortexConfig   `yaml:"cortex"`
	Server ServerConfig   `yaml:"server"`
	Auth   mcpauth.Config `yaml:"auth"`
}

// CortexConfig configures the embedded Cortex client.
type CortexConfig struct {
	ConfigFile       string                 `yaml:"config_file,omitempty"`
	DataDir          string                 `yaml:"data_dir,omitempty"`
	DatabaseURL      string                 `yaml:"database_url,omitempty"`
	Embedding        EmbeddingConfig        `yaml:"embedding,omitempty"`
	Summarization    SummarizationConfig    `yaml:"summarization,omitempty"`
	EntityExtraction EntityExtractionConfig `yaml:"entity_extraction,omitempty"`
}

// EmbeddingConfig configures optional vector embeddings via Iris.
// Leave Provider empty for zero-API-key full-text (FTS5 / tsvector) search.
type EmbeddingConfig struct {
	Provider   string `yaml:"provider,omitempty"`
	Model      string `yaml:"model,omitempty"`
	Dimensions int    `yaml:"dimensions,omitempty"`
	CacheSize  int    `yaml:"cache_size,omitempty"`
}

// SummarizationConfig configures optional activity-log summarization via Iris.
type SummarizationConfig struct {
	Provider               string `yaml:"provider,omitempty"`
	Model                  string `yaml:"model,omitempty"`
	AutoSummarizeThreshold int    `yaml:"auto_summarize_threshold,omitempty"`
}

// EntityExtractionConfig configures optional background entity extraction.
type EntityExtractionConfig struct {
	Enabled  bool   `yaml:"enabled,omitempty"`
	Provider string `yaml:"provider,omitempty"`
	Model    string `yaml:"model,omitempty"`
	Mode     string `yaml:"mode,omitempty"`
}

// ServerConfig configures the Folio MCP server transport.
type ServerConfig struct {
	Transport       string        `yaml:"transport,omitempty"`
	Host            string        `yaml:"host,omitempty"`
	Port            int           `yaml:"port,omitempty"`
	Endpoint        string        `yaml:"endpoint,omitempty"`
	Stateless       bool          `yaml:"stateless,omitempty"`
	TLSCert         string        `yaml:"tls_cert,omitempty"`
	TLSKey          string        `yaml:"tls_key,omitempty"`
	AllowedOrigins  []string      `yaml:"allowed_origins,omitempty"`
	RequestIDHeader string        `yaml:"request_id_header,omitempty"`
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout,omitempty"`
}

// DefaultConfig returns safe defaults for local single-user operation.
func DefaultConfig() *Config {
	authCfg := mcpauth.DefaultConfig()
	authCfg.Realm = DefaultRealm
	authCfg.Tokens.EnvVar = DefaultTokenEnvVar

	return &Config{
		Cortex: CortexConfig{
			DataDir: filepath.Join(defaultHomeDir(), ".folio", "data"),
		},
		Server: ServerConfig{
			Transport:       "http",
			Host:            DefaultHost,
			Port:            DefaultPort,
			Endpoint:        DefaultEndpoint,
			ShutdownTimeout: 30 * time.Second,
		},
		Auth: authCfg,
	}
}

// DefaultConfigPath returns ~/.folio/config.yaml.
func DefaultConfigPath() string {
	return filepath.Join(defaultHomeDir(), ".folio", "config.yaml")
}

func defaultHomeDir() string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	return "."
}

// Load reads configuration from path (or FOLIO_CONFIG / FOLIO_CONFIG_YAML / ~/.folio/config.yaml).
// If neither an explicit config file nor FOLIO_CONFIG_YAML is set and the default
// config file does not exist, DefaultConfig is returned without error.
func Load(path string) (*Config, error) {
	cfg := DefaultConfig()

	explicit := strings.TrimSpace(path)
	if explicit == "" {
		explicit = strings.TrimSpace(os.Getenv("FOLIO_CONFIG"))
	}

	var (
		data       []byte
		sourceName string
	)

	if explicit == "" {
		if inlineYAML := os.Getenv("FOLIO_CONFIG_YAML"); strings.TrimSpace(inlineYAML) != "" {
			data = []byte(inlineYAML)
			sourceName = "FOLIO_CONFIG_YAML"
		}
	}

	if sourceName == "" {
		configPath := explicit
		if configPath == "" {
			configPath = DefaultConfigPath()
		}
		var err error
		data, err = os.ReadFile(expandHome(configPath))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && explicit == "" {
				applyEnvOverrides(cfg)
				return cfg, cfg.Validate()
			}
			return nil, fmt.Errorf("read config %q: %w", configPath, err)
		}
		sourceName = configPath
	}

	if len(bytes.TrimSpace(data)) > 0 {
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("parse config %q: %w", sourceName, err)
		}
	}

	// Restore Folio defaults if omitted in YAML.
	if strings.TrimSpace(cfg.Auth.Realm) == "" {
		cfg.Auth.Realm = DefaultRealm
	}
	if strings.TrimSpace(cfg.Auth.Tokens.EnvVar) == "" {
		cfg.Auth.Tokens.EnvVar = DefaultTokenEnvVar
	}
	if strings.TrimSpace(cfg.Server.Transport) == "" {
		cfg.Server.Transport = "http"
	}
	if strings.TrimSpace(cfg.Server.Host) == "" {
		cfg.Server.Host = DefaultHost
	}
	if cfg.Server.Port == 0 {
		cfg.Server.Port = DefaultPort
	}
	if strings.TrimSpace(cfg.Server.Endpoint) == "" {
		cfg.Server.Endpoint = DefaultEndpoint
	}
	if cfg.Server.ShutdownTimeout == 0 {
		cfg.Server.ShutdownTimeout = 30 * time.Second
	}
	if cfg.Cortex.ConfigFile == "" && cfg.Cortex.DatabaseURL == "" && strings.TrimSpace(cfg.Cortex.DataDir) == "" {
		cfg.Cortex.DataDir = filepath.Join(defaultHomeDir(), ".folio", "data")
	}

	applyEnvOverrides(cfg)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func applyEnvOverrides(cfg *Config) {
	if v := strings.TrimSpace(os.Getenv("FOLIO_DATA_DIR")); v != "" {
		cfg.Cortex.DataDir = v
	}
	if v := strings.TrimSpace(os.Getenv("FOLIO_DATABASE_URL")); v != "" {
		cfg.Cortex.DatabaseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("FOLIO_CORTEX_CONFIG")); v != "" {
		cfg.Cortex.ConfigFile = v
	}
}

// Validate checks configuration values and aggregates all errors.
func (c *Config) Validate() error {
	var problems []string

	t := strings.ToLower(strings.TrimSpace(c.Server.Transport))
	switch t {
	case "", "http", "streamable-http", "stdio", "sse":
	default:
		problems = append(problems, fmt.Sprintf("server.transport %q is not supported (supported: http, stdio, sse)", c.Server.Transport))
	}

	if c.Server.Port < 1 || c.Server.Port > 65535 {
		problems = append(problems, fmt.Sprintf("server.port must be between 1 and 65535 (got %d)", c.Server.Port))
	}

	if (c.Server.TLSCert != "") != (c.Server.TLSKey != "") {
		problems = append(problems, "server.tls_cert and server.tls_key must both be set when enabling TLS")
	}

	if c.Cortex.Embedding.Provider != "" && c.Cortex.Embedding.Dimensions <= 0 {
		problems = append(problems, "cortex.embedding.dimensions must be > 0 when cortex.embedding.provider is set")
	}

	problems = append(problems, c.Auth.ValidateProblems("auth")...)

	if len(problems) > 0 {
		return fmt.Errorf("invalid folio config:\n  - %s", strings.Join(problems, "\n  - "))
	}
	return nil
}

// ListenAddr returns host:port for HTTP/SSE transports.
func (c *Config) ListenAddr() string {
	return net.JoinHostPort(c.Server.Host, strconv.Itoa(c.Server.Port))
}

// HasEmbeddings reports whether an explicit embedding provider is configured.
func (c *Config) HasEmbeddings() bool {
	return strings.TrimSpace(c.Cortex.Embedding.Provider) != ""
}

// OpenCortex initializes an embedded *cortex.Client from this configuration.
// When disableWorkers is true (e.g., stdio or short-lived CLI commands),
// background entity extraction workers are not started.
func (c *Config) OpenCortex(ctx context.Context, disableWorkers bool) (*cortex.Client, error) {
	var opts []cortex.Option

	if cf := strings.TrimSpace(c.Cortex.ConfigFile); cf != "" {
		opts = append(opts, cortex.WithConfigFile(expandHome(cf)))
	}

	switch {
	case strings.TrimSpace(c.Cortex.DatabaseURL) != "":
		opts = append(opts, cortex.WithPGVector(strings.TrimSpace(c.Cortex.DatabaseURL)))
	case strings.TrimSpace(c.Cortex.ConfigFile) == "":
		dataDir := expandHome(strings.TrimSpace(c.Cortex.DataDir))
		if dataDir == "" {
			dataDir = filepath.Join(defaultHomeDir(), ".folio", "data")
		}
		if err := os.MkdirAll(dataDir, 0o750); err != nil {
			return nil, fmt.Errorf("create data directory %q: %w", dataDir, err)
		}
		opts = append(opts, cortex.WithSQLite(dataDir))
	}

	if p := strings.TrimSpace(c.Cortex.Embedding.Provider); p != "" {
		opts = append(opts, cortex.WithIrisEmbedding(p, strings.TrimSpace(c.Cortex.Embedding.Model), c.Cortex.Embedding.Dimensions))
		if c.Cortex.Embedding.CacheSize > 0 {
			opts = append(opts, cortex.WithEmbeddingCacheSize(c.Cortex.Embedding.CacheSize))
		}
		opts = append(opts, cortex.WithSemanticSearch(true))
	}

	if p := strings.TrimSpace(c.Cortex.Summarization.Provider); p != "" {
		opts = append(opts, cortex.WithIrisSummarizer(p, strings.TrimSpace(c.Cortex.Summarization.Model)))
	}
	if c.Cortex.Summarization.AutoSummarizeThreshold > 0 {
		opts = append(opts, cortex.WithAutoSummarizeThreshold(c.Cortex.Summarization.AutoSummarizeThreshold))
	}

	if !disableWorkers && c.Cortex.EntityExtraction.Enabled {
		provider := strings.TrimSpace(c.Cortex.EntityExtraction.Provider)
		if provider == "" {
			provider = strings.TrimSpace(c.Cortex.Summarization.Provider)
		}
		mode := strings.TrimSpace(c.Cortex.EntityExtraction.Mode)
		if mode == "" {
			mode = "full"
		}
		opts = append(opts, cortex.WithEntityExtraction(provider, strings.TrimSpace(c.Cortex.EntityExtraction.Model), mode))
	}

	if c.Server.ShutdownTimeout > 0 {
		opts = append(opts, cortex.WithShutdownTimeout(c.Server.ShutdownTimeout))
	}

	return cortex.Open(ctx, opts...)
}

func expandHome(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" {
		return defaultHomeDir()
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(defaultHomeDir(), p[2:])
	}
	return p
}
