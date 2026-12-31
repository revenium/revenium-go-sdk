package fal

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/revenium/revenium-go-sdk/core"
)

const (
	defaultRequestTimeout = 1800 * time.Second
	defaultFalBaseURL     = "https://fal.run"
)

type Config struct {
	FalAPIKey      string
	FalBaseURL     string
	QueueBaseURL   string
	RequestTimeout time.Duration

	Revenium *core.ReveniumConfig

	CapturePrompts    bool
	capturePromptsSet bool
}

type Option func(*Config)

func WithFalAPIKey(key string) Option {
	return func(c *Config) {
		c.FalAPIKey = key
	}
}

func WithRequestTimeout(timeout time.Duration) Option {
	return func(c *Config) {
		c.RequestTimeout = timeout
	}
}

func WithReveniumAPIKey(key string) Option {
	return func(c *Config) {
		if c.Revenium == nil {
			c.Revenium = &core.ReveniumConfig{}
		}
		c.Revenium.APIKey = key
	}
}

func WithReveniumBaseURL(url string) Option {
	return func(c *Config) {
		if c.Revenium == nil {
			c.Revenium = &core.ReveniumConfig{}
		}
		c.Revenium.BaseURL = url
	}
}

func WithReveniumOrgID(id string) Option {
	return func(c *Config) {
		if c.Revenium == nil {
			c.Revenium = &core.ReveniumConfig{}
		}
		c.Revenium.OrgID = id
	}
}

func WithReveniumProductID(id string) Option {
	return func(c *Config) {
		if c.Revenium == nil {
			c.Revenium = &core.ReveniumConfig{}
		}
		c.Revenium.ProductID = id
	}
}

func WithCapturePrompts(capture bool) Option {
	return func(c *Config) {
		c.CapturePrompts = capture
		c.capturePromptsSet = true
	}
}

func (c *Config) loadFromEnv() error {
	core.LoadEnvFiles()

	if c.FalAPIKey == "" {
		c.FalAPIKey = os.Getenv("FAL_API_KEY")
	}
	if c.FalAPIKey == "" {
		c.FalAPIKey = os.Getenv("FAL_KEY")
	}
	if c.FalBaseURL == "" {
		c.FalBaseURL = os.Getenv("FAL_BASE_URL")
	}
	if c.QueueBaseURL == "" {
		c.QueueBaseURL = os.Getenv("FAL_QUEUE_BASE_URL")
	}
	c.applyDefaultAddresses()
	if c.RequestTimeout == 0 {
		c.RequestTimeout = parseDurationFromEnv("FAL_REQUEST_TIMEOUT", defaultRequestTimeout)
	}

	c.Revenium = core.MergeReveniumConfig(c.Revenium, core.LoadReveniumConfig())

	if !c.capturePromptsSet {
		c.CapturePrompts = core.IsEnvFlagSet(core.EnvCapturePrompts)
	}

	core.InitializeLogger()

	return nil
}

func (c *Config) applyDefaultAddresses() {
	if c.FalBaseURL == "" {
		c.FalBaseURL = defaultFalBaseURL
	}
	if c.QueueBaseURL == "" {
		c.QueueBaseURL = defaultQueueBaseURL
	}
}

func (c *Config) Validate() error {
	if c.FalAPIKey == "" {
		return core.NewConfigError("FAL_API_KEY (or FAL_KEY) is required", nil)
	}
	if c.Revenium == nil {
		return core.NewConfigError("Revenium config is required", nil)
	}
	return core.ValidateReveniumConfig(c.Revenium)
}

func parseDurationFromEnv(envKey string, defaultValue time.Duration) time.Duration {
	value := os.Getenv(envKey)
	if value == "" {
		return defaultValue
	}

	if d, err := time.ParseDuration(value); err == nil {
		return d
	}

	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		return time.Duration(seconds) * time.Second
	}

	return defaultValue
}
