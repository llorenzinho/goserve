// Package config loads and validates the application configuration.
//
// Configuration is layered (precedence, highest first):
//
//  1. Environment variables (prefix GOSERVE, nested keys joined with "_",
//     e.g. GOSERVE_EMAIL_SMTP_HOST overrides email.smtp.host)
//  2. The YAML config file (path via GOSERVE_CONFIG or default ./config/config.yaml)
//  3. Built-in defaults
//
// The config file is optional; the app runs on defaults + env vars alone.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/spf13/viper"

	"goserve/internal/validate"
)

const (
	// EnvPrefix is the prefix for every overridable environment variable.
	EnvPrefix = "GOSERVE"
	// ConfigEnvVar points the loader at a specific config file.
	ConfigEnvVar = EnvPrefix + "_CONFIG"

	// SPAModeLocal serves static files from a local directory.
	SPAModeLocal = "local"
	// SPAModeS3 serves from an S3-compatible bucket.
	SPAModeS3 = "s3"
	// SPAModeGCS serves from a GCS bucket.
	SPAModeGCS = "gcs"
	// SPAModeProxy reverse-proxies to another FQDN.
	SPAModeProxy = "proxy"

	// EmailAdapterLog logs messages instead of delivering (dev default).
	EmailAdapterLog = "log"
	// EmailAdapterSMTP delivers through a net/smtp server.
	EmailAdapterSMTP = "smtp"
	// EmailAdapterResend delivers through the Resend HTTP API.
	EmailAdapterResend = "resend"

	// NotifyChannelLog logs notifications instead of delivering (default).
	NotifyChannelLog = "log"
	// NotifyChannelEmail delivers notifications as email.
	NotifyChannelEmail = "email"
	// NotifyChannelTelegram delivers notifications through the Telegram Bot API.
	NotifyChannelTelegram = "telegram"
	// NotifyChannelWhatsApp delivers notifications through the WhatsApp Cloud API.
	NotifyChannelWhatsApp = "whatsapp"

	// UsageStrategyIP rate-limits per client IP address (the strongest anchor).
	UsageStrategyIP = "ip"
	// UsageStrategyCookie rate-limits per signed cookie token only.
	UsageStrategyCookie = "cookie"
	// UsageStrategyIPAndCookie enforces BOTH a per-IP cap and a per-cookie cap.
	UsageStrategyIPAndCookie = "ip-and-cookie"

	// ClientIPSourceRemote trusts only the TCP peer address (secure default).
	ClientIPSourceRemote = "remote"
	// ClientIPSourceXFF uses the right-most X-Forwarded-For hop, for callers
	// directly behind a trusted HTTPS frontend such as Cloud Run, which always
	// appends the real client IP last.
	ClientIPSourceXFF = "x_forwarded_for"

	defaultConfigDir = "config/config.yaml"
)

// Config is the fully resolved application configuration.
type Config struct {
	Server ServerConfig `mapstructure:"server"`
	Logger LoggerConfig `mapstructure:"logger"`
	SPA    SPAConfig    `mapstructure:"spa"`
	Notify NotifyConfig `mapstructure:"notify"`
	Usage  UsageConfig  `mapstructure:"usage"`

	// Sites lists the per-host site configurations. When set, requests are
	// routed by the Host header and unknown hosts are rejected; each site
	// serves its own SPA backend, notification channel and usage budget. When
	// empty, the top-level spa/notify/usage keys serve as a single site
	// matching any host (legacy behavior).
	//
	// A list (not a map) because viper flattens dotted keys on unmarshal.
	Sites []SiteConfig `mapstructure:"sites" validate:"omitempty,dive"`
}

// SiteConfig is the per-host configuration of one tenant site.
type SiteConfig struct {
	Host   string          `mapstructure:"host" validate:"required,hostname"`
	SPA    SPAConfig       `mapstructure:"spa"`
	Notify NotifyConfig    `mapstructure:"notify"`
	Usage  SiteUsageConfig `mapstructure:"usage"`
}

// SiteUsageConfig overrides the global usage budget for a single site. Zero
// values inherit the global usage configuration.
type SiteUsageConfig struct {
	MaxSendsPerWindow       int           `mapstructure:"max_sends_per_window" validate:"omitempty,gte=1"`
	MaxRecipientsPerRequest int           `mapstructure:"max_recipients_per_request" validate:"omitempty,gte=1"`
	Window                  time.Duration `mapstructure:"window" validate:"omitempty,gt=0"`
	ClientIPSource          string        `mapstructure:"client_ip_source" validate:"omitempty,oneof=remote x_forwarded_for"`
}

// ServerConfig controls the HTTP listener.
type ServerConfig struct {
	Host              string        `mapstructure:"host"`
	Port              int           `mapstructure:"port" validate:"gte=1,lte=65535"`
	ReadTimeout       time.Duration `mapstructure:"read_timeout"`
	ReadHeaderTimeout time.Duration `mapstructure:"read_header_timeout"`
	WriteTimeout      time.Duration `mapstructure:"write_timeout"`
	IdleTimeout       time.Duration `mapstructure:"idle_timeout"`
	ShutdownTimeout   time.Duration `mapstructure:"shutdown_timeout"`
}

// LoggerConfig controls structured logging output.
type LoggerConfig struct {
	Level  string `mapstructure:"level"`  // debug | info | warn | error
	Format string `mapstructure:"format"` // json | text
}

// SPAConfig selects how the single-page application is served.
type SPAConfig struct {
	Mode          string        `mapstructure:"mode" validate:"oneof=local s3 gcs proxy"`
	IndexDocument string        `mapstructure:"index_document"`
	CacheTTL      time.Duration `mapstructure:"cache_ttl"`

	Local LocalConfig `mapstructure:"local"`
	S3    S3Config    `mapstructure:"s3"`
	GCS   GCSConfig   `mapstructure:"gcs"`
	Proxy ProxyConfig `mapstructure:"proxy"`
}

// LocalConfig serves static files from a directory on disk.
type LocalConfig struct {
	Dir string `mapstructure:"dir"`
}

// S3Config points at an S3-compatible bucket. Endpoint is optional and enables
// S3-compatible backends such as LocalStack or MinIO.
type S3Config struct {
	Bucket       string `mapstructure:"bucket"`
	Region       string `mapstructure:"region"`
	Endpoint     string `mapstructure:"endpoint"`
	UsePathStyle bool   `mapstructure:"use_path_style"`
	AccessKey    string `mapstructure:"access_key"`
	SecretKey    string `mapstructure:"secret_key"`
}

// GCSConfig points at a Google Cloud Storage bucket. Endpoint is optional and
// enables emulators (STORAGE_EMULATOR_HOST style). Prefix optionally scopes
// every object lookup under a bucket path, e.g. "my-site/latest/".
type GCSConfig struct {
	Bucket          string `mapstructure:"bucket"`
	Prefix          string `mapstructure:"prefix"`
	Endpoint        string `mapstructure:"endpoint"`
	CredentialsFile string `mapstructure:"credentials_file"`
}

// ProxyConfig reverse-proxies every request to another FQDN.
type ProxyConfig struct {
	URL           string        `mapstructure:"url" validate:"omitempty,url"`
	FlushInterval time.Duration `mapstructure:"flush_interval"`
}

// EmailConfig selects the email adapter when notify.channel = email.
type EmailConfig struct {
	Adapter string       `mapstructure:"adapter" validate:"omitempty,oneof=log smtp resend"`
	From    string       `mapstructure:"from" validate:"omitempty,address"`
	SMTP    SMTPConfig   `mapstructure:"smtp"`
	Resend  ResendConfig `mapstructure:"resend"`
}

// TelegramConfig configures the Telegram Bot API channel.
type TelegramConfig struct {
	BotToken string   `mapstructure:"bot_token"`
	ChatIDs  []string `mapstructure:"chat_ids"`
}

// WhatsAppConfig configures the WhatsApp Business Cloud API channel.
type WhatsAppConfig struct {
	PhoneNumberID string   `mapstructure:"phone_number_id"`
	Token         string   `mapstructure:"token"`
	To            []string `mapstructure:"to"`
}

// NotifyConfig selects the notification channel of a site and its
// channel-specific settings.
type NotifyConfig struct {
	Channel  string         `mapstructure:"channel" validate:"oneof=log email telegram whatsapp"`
	Email    EmailConfig    `mapstructure:"email"`
	Telegram TelegramConfig `mapstructure:"telegram"`
	WhatsApp WhatsAppConfig `mapstructure:"whatsapp"`
}

// SMTPConfig is a net/smtp server configuration.
type SMTPConfig struct {
	Host               string `mapstructure:"host"`
	Port               int    `mapstructure:"port"`
	Username           string `mapstructure:"username"`
	Password           string `mapstructure:"password"`
	InsecureSkipVerify bool   `mapstructure:"insecure_skip_verify"`
}

// ResendConfig points at the Resend HTTP API.
type ResendConfig struct {
	APIKey  string `mapstructure:"api_key"`
	BaseURL string `mapstructure:"base_url"`
}

// UsageConfig drives per-client rate limiting and usage tracking.
//
// Strategy selects the client identity used to enforce limits:
//
//	ip            - the client's real IP address (a per-IP cap)
//	cookie        - a signed cookie token (per-browser cap)
//	ip-and-cookie - BOTH limits, the stricter one governs
//
// CookieSigned tokens require CookieSecret; rotation or forgery of the cookie
// cannot bypass an ip or ip-and-cookie strategy because the IP is always
// charged.
type UsageConfig struct {
	Strategy                string        `mapstructure:"strategy" validate:"oneof=ip cookie ip-and-cookie"`
	MaxSendsPerWindow       int           `mapstructure:"max_sends_per_window" validate:"gte=1"`
	MaxRecipientsPerRequest int           `mapstructure:"max_recipients_per_request" validate:"gte=1"`
	Window                  time.Duration `mapstructure:"window" validate:"gt=0"`
	CookieName              string        `mapstructure:"cookie_name" validate:"required"`
	CookieSecret            string        `mapstructure:"cookie_secret"`
	CookieTTL               time.Duration `mapstructure:"cookie_ttl"`
	CookieSecure            bool          `mapstructure:"cookie_secure"`
	TrustedProxies          []string      `mapstructure:"trusted_proxies" validate:"omitempty,dive,ip_prefix"`
	ClientIPSource          string        `mapstructure:"client_ip_source" validate:"oneof=remote x_forwarded_for"`
}

// Load resolves the configuration from the environment, config file and defaults.
func Load() (Config, error) {
	v := viper.New()
	v.SetConfigType("yaml")
	if p := os.Getenv(ConfigEnvVar); p != "" {
		v.SetConfigFile(p)
	} else {
		v.SetConfigName("config")
		v.AddConfigPath("config")
		v.AddConfigPath(".")
	}

	setDefaults(v)

	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	if err := v.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) {
			return Config{}, fmt.Errorf("read config: %w", err)
		}
		// No config file: defaults + env vars are enough.
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return Config{}, fmt.Errorf("unmarshal config: %w", err)
	}

	// Cloud Run injects PORT and expects the container to listen on it. Honor
	// that convention unless the operator explicitly set GOSERVE_SERVER_PORT.
	if os.Getenv("GOSERVE_SERVER_PORT") == "" {
		if p := os.Getenv("PORT"); p != "" {
			if n, err := strconv.Atoi(p); err == nil && n >= 1 && n <= 65535 {
				cfg.Server.Port = n
			}
		}
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func setDefaults(v *viper.Viper) {
	server := map[string]any{
		"host":                "",
		"port":                8080,
		"read_timeout":        "15s",
		"read_header_timeout": "5s",
		"write_timeout":       "15s",
		"idle_timeout":        "60s",
		"shutdown_timeout":    "10s",
	}
	v.SetDefault("server", server)

	v.SetDefault("logger.level", "info")
	v.SetDefault("logger.format", "json")

	v.SetDefault("spa.mode", SPAModeLocal)
	v.SetDefault("spa.index_document", "index.html")
	v.SetDefault("spa.cache_ttl", "60s")
	v.SetDefault("spa.local.dir", "dev/sample-spa")
	v.SetDefault("spa.s3.bucket", "")
	v.SetDefault("spa.s3.region", "us-east-1")
	v.SetDefault("spa.s3.endpoint", "")
	v.SetDefault("spa.s3.use_path_style", false)
	v.SetDefault("spa.gcs.bucket", "")
	v.SetDefault("spa.gcs.prefix", "")
	v.SetDefault("spa.gcs.endpoint", "")
	v.SetDefault("spa.gcs.credentials_file", "")
	v.SetDefault("spa.proxy.url", "")

	v.SetDefault("notify.channel", NotifyChannelLog)
	v.SetDefault("notify.email.adapter", EmailAdapterLog)
	v.SetDefault("notify.email.from", "goserve <no-reply@example.com>")
	v.SetDefault("notify.email.smtp.host", "localhost")
	v.SetDefault("notify.email.smtp.port", 1025)
	v.SetDefault("notify.email.smtp.username", "")
	v.SetDefault("notify.email.smtp.password", "")
	v.SetDefault("notify.email.smtp.insecure_skip_verify", false)
	v.SetDefault("notify.email.resend.api_key", "")
	v.SetDefault("notify.email.resend.base_url", "https://api.resend.com")
	v.SetDefault("notify.telegram.bot_token", "")
	v.SetDefault("notify.telegram.chat_ids", []string{})
	v.SetDefault("notify.whatsapp.phone_number_id", "")
	v.SetDefault("notify.whatsapp.token", "")
	v.SetDefault("notify.whatsapp.to", []string{})

	v.SetDefault("usage.strategy", UsageStrategyIPAndCookie)
	v.SetDefault("usage.max_sends_per_window", 5)
	v.SetDefault("usage.max_recipients_per_request", 10)
	v.SetDefault("usage.window", "1h")
	v.SetDefault("usage.cookie_name", "gs_id")
	v.SetDefault("usage.cookie_secret", "")
	v.SetDefault("usage.cookie_ttl", "720h")
	v.SetDefault("usage.cookie_secure", true)
	v.SetDefault("usage.trusted_proxies", []string{})
	v.SetDefault("usage.client_ip_source", ClientIPSourceRemote)
}

// Validate returns an error when the resolved configuration cannot run. Rules
// are declared as validator tags on the config structs; cross-field rules
// (which backend fields a given spa.mode / email.adapter requires) live in the
// struct-level validators registered in init.
func (c Config) Validate() error {
	if err := validate.Engine.Struct(c); err != nil {
		return humanizeValidationErrors(err)
	}
	return nil
}

func init() {
	registerStructValidation(validateSPAConfig, SPAConfig{})
	registerStructValidation(validateEmailConfig, EmailConfig{})
	registerStructValidation(validateNotifyConfig, NotifyConfig{})
	registerStructValidation(validateUsageConfig, UsageConfig{})
	registerStructValidation(validateSitesConfig, Config{})
}

// validateSitesConfig enforces unique site hostnames.
func validateSitesConfig(sl validator.StructLevel) {
	c := sl.Current().Interface().(Config)
	seen := make(map[string]struct{}, len(c.Sites))
	for i, s := range c.Sites {
		host := strings.ToLower(strings.TrimSuffix(s.Host, "."))
		if _, dup := seen[host]; dup {
			sl.ReportError(s.Host, "Host", "host", "unique", fmt.Sprintf("site %d duplicates host %q", i, host))
		}
		seen[host] = struct{}{}
	}
}

func registerStructValidation(fn validator.StructLevelFunc, typ any) {
	validate.Engine.RegisterStructValidation(fn, typ)
}

// validateSPAConfig enforces the backend-specific requirements of spa.mode.
func validateSPAConfig(sl validator.StructLevel) {
	spa := sl.Current().Interface().(SPAConfig)
	switch spa.Mode {
	case SPAModeLocal:
		if spa.Local.Dir == "" {
			sl.ReportError(spa.Local.Dir, "Local.Dir", "local.dir", "required", "spa.mode = local")
		}
	case SPAModeS3:
		if spa.S3.Bucket == "" {
			sl.ReportError(spa.S3.Bucket, "S3.Bucket", "s3.bucket", "required", "spa.mode = s3")
		}
	case SPAModeGCS:
		if spa.GCS.Bucket == "" {
			sl.ReportError(spa.GCS.Bucket, "GCS.Bucket", "gcs.bucket", "required", "spa.mode = gcs")
		}
	case SPAModeProxy:
		if spa.Proxy.URL == "" {
			sl.ReportError(spa.Proxy.URL, "Proxy.URL", "proxy.url", "required", "spa.mode = proxy")
		}
	}
}

// validateEmailConfig enforces the adapter-specific requirements of email.adapter.
func validateEmailConfig(sl validator.StructLevel) {
	emailCfg := sl.Current().Interface().(EmailConfig)
	switch emailCfg.Adapter {
	case EmailAdapterSMTP:
		if emailCfg.SMTP.Host == "" {
			sl.ReportError(emailCfg.SMTP.Host, "SMTP.Host", "smtp.host", "required", "email.adapter = smtp")
		}
		if emailCfg.SMTP.Port < 1 || emailCfg.SMTP.Port > 65535 {
			sl.ReportError(emailCfg.SMTP.Port, "SMTP.Port", "smtp.port", "range", "1-65535")
		}
	case EmailAdapterResend:
		if emailCfg.Resend.APIKey == "" {
			sl.ReportError(emailCfg.Resend.APIKey, "Resend.APIKey", "resend.api_key", "required", "email.adapter = resend")
		}
	}
}

// validateNotifyConfig enforces the channel-specific requirements of notify.channel.
func validateNotifyConfig(sl validator.StructLevel) {
	n := sl.Current().Interface().(NotifyConfig)
	switch n.Channel {
	case NotifyChannelEmail:
		if n.Email.Adapter == "" {
			sl.ReportError(n.Email.Adapter, "Email.Adapter", "email.adapter", "required", "notify.channel = email")
		}
		if n.Email.From == "" {
			sl.ReportError(n.Email.From, "Email.From", "email.from", "required", "notify.channel = email")
		}
	case NotifyChannelTelegram:
		if n.Telegram.BotToken == "" {
			sl.ReportError(n.Telegram.BotToken, "Telegram.BotToken", "telegram.bot_token", "required", "notify.channel = telegram")
		}
	case NotifyChannelWhatsApp:
		if n.WhatsApp.PhoneNumberID == "" {
			sl.ReportError(n.WhatsApp.PhoneNumberID, "WhatsApp.PhoneNumberID", "whatsapp.phone_number_id", "required", "notify.channel = whatsapp")
		}
		if n.WhatsApp.Token == "" {
			sl.ReportError(n.WhatsApp.Token, "WhatsApp.Token", "whatsapp.token", "required", "notify.channel = whatsapp")
		}
	}
}

// validateUsageConfig enforces the cross-field rules of usage strategy: any
// strategy that relies on cookies requires a signing secret.
func validateUsageConfig(sl validator.StructLevel) {
	u := sl.Current().Interface().(UsageConfig)
	if u.Strategy != UsageStrategyIP && u.CookieSecret == "" {
		sl.ReportError(u.CookieSecret, "CookieSecret", "cookie_secret", "required", "usage.strategy = cookie/ip-and-cookie")
	}
}

// humanizeValidationErrors turns validator errors into the actionable messages
// the rest of the codebase (and its logs) can make sense of.
func humanizeValidationErrors(err error) error {
	var verr validator.ValidationErrors
	if !errors.As(err, &verr) {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	errs := make([]error, 0, len(verr))
	for _, fe := range verr {
		errs = append(errs, humanizeFieldError(fe))
	}
	return errors.Join(errs...)
}

func humanizeFieldError(fe validator.FieldError) error {
	switch {
	case fe.Field() == "Adapter":
		return fmt.Errorf("unknown email.adapter %q (supported: log, smtp, resend)", fe.Value())
	case fe.Field() == "Mode":
		return fmt.Errorf("unknown spa.mode %q (supported: local, s3, gcs, proxy)", fe.Value())
	case fe.Field() == "From":
		switch fe.Tag() {
		case "required":
			return errors.New("email.from is required")
		default:
			return errors.New("email.from is not a valid address")
		}
	case fe.Field() == "Port":
		return fmt.Errorf("server.port must be in 1..65535, got %v", fe.Value())
	case fe.Field() == "Local.Dir":
		return errors.New("spa.local.dir is required when spa.mode = local")
	case fe.Field() == "S3.Bucket":
		return errors.New("spa.s3.bucket is required when spa.mode = s3")
	case fe.Field() == "GCS.Bucket":
		return errors.New("spa.gcs.bucket is required when spa.mode = gcs")
	case fe.Field() == "Proxy.URL":
		switch fe.Tag() {
		case "required":
			return errors.New("spa.proxy.url is required when spa.mode = proxy")
		default:
			return fmt.Errorf("spa.proxy.url must be a valid absolute URL, got %q", fe.Value())
		}
	case fe.Field() == "URL" && fe.Tag() == "url":
		return fmt.Errorf("spa.proxy.url must be a valid absolute URL, got %q", fe.Value())
	case fe.Field() == "SMTP.Host":
		return errors.New("email.smtp.host is required when email.adapter = smtp")
	case fe.Field() == "SMTP.Port":
		return fmt.Errorf("email.smtp.port must be in 1..65535, got %v", fe.Value())
	case fe.Field() == "Resend.APIKey":
		return errors.New("email.resend.api_key is required when email.adapter = resend")
	case fe.Field() == "MaxSendsPerWindow":
		return fmt.Errorf("usage.max_sends_per_window must be positive, got %v", fe.Value())
	case fe.Field() == "MaxRecipientsPerRequest":
		return fmt.Errorf("usage.max_recipients_per_request must be positive, got %v", fe.Value())
	case fe.Field() == "Window":
		return fmt.Errorf("usage.window must be positive, got %v", fe.Value())
	case fe.Field() == "CookieName":
		return errors.New("usage.cookie_name must not be empty")
	case fe.Field() == "CookieSecret":
		return errors.New("usage.cookie_secret is required when usage.strategy uses cookies (cookie or ip-and-cookie)")
	case fe.Field() == "Strategy":
		return fmt.Errorf("unknown usage.strategy %q (supported: ip, cookie, ip-and-cookie)", fe.Value())
	case fe.Field() == "ClientIPSource":
		return fmt.Errorf("unknown usage.client_ip_source %q (supported: remote, x_forwarded_for)", fe.Value())
	case fe.Field() == "Channel":
		return fmt.Errorf("unknown notify.channel %q (supported: log, email, telegram, whatsapp)", fe.Value())
	case fe.Field() == "Telegram.BotToken":
		return errors.New("notify.telegram.bot_token is required when notify.channel = telegram")
	case fe.Field() == "WhatsApp.PhoneNumberID":
		return errors.New("notify.whatsapp.phone_number_id is required when notify.channel = whatsapp")
	case fe.Field() == "WhatsApp.Token":
		return errors.New("notify.whatsapp.token is required when notify.channel = whatsapp")
	case fe.Tag() == "hostname":
		return fmt.Errorf("invalid site hostname %q (use a lowercase DNS name, e.g. dge.ferroeacciaio.it)", fe.Value())
	case fe.Tag() == "unique":
		return fmt.Errorf("duplicate site hostname %q", fe.Value())
	case fe.Tag() == "ip_prefix":
		return errors.New("usage.trusted_proxies must contain only IP addresses or CIDR prefixes")
	default:
		return errors.New(fe.Error())
	}
}

// DefaultConfigPath returns the conventional config file location.
func DefaultConfigPath() string { return defaultConfigDir }
