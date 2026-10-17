// Package config loads and validates the deployment configuration with viper
// and go-playground/validator, mirroring the way the goserve app configures
// itself.
//
// Each deployment has one YAML file under ../configs (e.g. configs/acme.yaml).
// Values are overridable with GOSERVE_DEPLOY_* environment variables; secrets
// are supplied through the environment and never committed.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/go-playground/validator/v10"
	"github.com/spf13/viper"
)

const (
	// EnvPrefix is the prefix for deployment-config environment overrides.
	EnvPrefix = "GOSERVE_DEPLOY"
	// ConfigEnvVar points at the deployment YAML file.
	ConfigEnvVar = EnvPrefix + "_CONFIG"

	// SPAModeGCS serves the SPA from a Google Cloud Storage bucket.
	SPAModeGCS = "gcs"
	// SPAModeProxy reverse-proxies to another FQDN.
	SPAModeProxy = "proxy"
	// SPAModeLocal expects static files baked into the image.
	SPAModeLocal = "local"

	// EmailAdapterResend delivers via the Resend HTTP API.
	EmailAdapterResend = "resend"
	// EmailAdapterSMTP delivers via net/smtp.
	EmailAdapterSMTP = "smtp"
	// EmailAdapterLog logs messages (development only).
	EmailAdapterLog = "log"

	// NotifyChannelLog logs notifications (default).
	NotifyChannelLog = "log"
	// NotifyChannelEmail delivers notifications as email.
	NotifyChannelEmail = "email"
	// NotifyChannelTelegram delivers notifications via Telegram.
	NotifyChannelTelegram = "telegram"
	// NotifyChannelWhatsApp delivers notifications via WhatsApp.
	NotifyChannelWhatsApp = "whatsapp"

	// ClientIPSourceRemote trusts only the TCP peer (secure default).
	ClientIPSourceRemote = "remote"
	// ClientIPSourceXFF trusts the right-most X-Forwarded-For hop (Cloud Run).
	ClientIPSourceXFF = "x_forwarded_for"
)

// Config fully describes one deployment.
type Config struct {
	// Stack optionally names the pulumi stack this config belongs to, as a
	// guard against applying a config to the wrong stack.
	Stack   string        `mapstructure:"stack" validate:"omitempty"`
	Project string        `mapstructure:"project" validate:"required"`
	Region  string        `mapstructure:"region" validate:"required"`
	Image   ImageConfig   `mapstructure:"image"`
	Service ServiceConfig `mapstructure:"service"`
	Domains DomainsConfig `mapstructure:"domains"`
	SPA     SPAConfig     `mapstructure:"spa"`
	Notify  NotifyConfig  `mapstructure:"notify"`
	Usage   UsageConfig   `mapstructure:"usage"`
	Secrets SecretsConfig `mapstructure:"secrets"`

	// Sites lists the per-host site configurations (raw, rendered verbatim
	// into the app config). When set, the rendered app config is mounted into
	// the container and requests are routed by hostname; the top-level
	// spa/email keys are ignored. A list (not a map) because viper flattens
	// dotted keys on unmarshal.
	Sites []map[string]any `mapstructure:"sites"`
}

// ImageConfig identifies the container image deployed to Cloud Run.
type ImageConfig struct {
	// Ref is the full Artifact Registry image reference, e.g.
	// "europe-west1-docker.pkg.dev/<project>/<repo>/goserve@sha256:...".
	// The CI pipeline builds and pushes this image; Pulumi only references it
	// (no build in Pulumi).
	Ref string `mapstructure:"ref" validate:"required"`
}

// ServiceConfig tunes the Cloud Run service.
type ServiceConfig struct {
	Name         string `mapstructure:"name" validate:"required,service_name"`
	MinInstances int    `mapstructure:"min_instances" validate:"gte=0"`
	MaxInstances int    `mapstructure:"max_instances" validate:"gte=0,gtefield=MinInstances"`
	CPU          string `mapstructure:"cpu" validate:"required"`
	Memory       string `mapstructure:"memory" validate:"required"`
	// CPUIdle allocates CPU only during requests (throttled). It must stay
	// true while `limits` are set to keep the default behavior; when false,
	// CPU is always allocated and memory must be at least 512Mi.
	CPUIdle bool              `mapstructure:"cpu_idle"`
	Public  bool              `mapstructure:"public"`
	Env     map[string]string `mapstructure:"env"`
}

// DomainsConfig controls the Cloud Run domain mappings created for the site
// hostnames (multi-site mode only).
type DomainsConfig struct {
	// Enabled creates one Cloud Run domain mapping per site host, so the
	// service answers on each hostname over HTTPS with a Google-managed
	// certificate. Cloud DNS is not managed by this stack: the required
	// records are exported as the `dns_records` output and applied by hand.
	Enabled bool `mapstructure:"enabled"`
}

// SPAConfig selects the SPA backend of the deployed service.
type SPAConfig struct {
	Mode   string `mapstructure:"mode" validate:"required,oneof=gcs proxy local"`
	Bucket string `mapstructure:"bucket"`
	// SeedDir uploads a directory of SPA assets when the bucket is created by
	// this stack (empty disables seeding).
	SeedDir  string `mapstructure:"seed_dir"`
	ProxyURL string `mapstructure:"proxy_url" validate:"omitempty,url"`
}

// EmailConfig selects the email adapter when notify.channel = email
// (single-site mode only).
type EmailConfig struct {
	Adapter string `mapstructure:"adapter" validate:"omitempty,oneof=resend smtp log"`
	From    string `mapstructure:"from" validate:"omitempty,address"`
}

// NotifyConfig selects the notification channel of the single-site deployment.
type NotifyConfig struct {
	Channel string      `mapstructure:"channel" validate:"omitempty,oneof=log email"`
	Email   EmailConfig `mapstructure:"email"`
}

// UsageConfig tunes rate limiting inside the deployed service.
type UsageConfig struct {
	ClientIPSource string `mapstructure:"client_ip_source" validate:"oneof=remote x_forwarded_for"`
}

// SecretsConfig holds values pushed into Secret Manager. Leave them empty in
// committed files and supply them via GOSERVE_DEPLOY_SECRETS_* env vars.
type SecretsConfig struct {
	CookieSecret     string `mapstructure:"cookie_secret"`
	ResendAPIKey     string `mapstructure:"resend_api_key"`
	TelegramBotToken string `mapstructure:"telegram_bot_token"`
	WhatsAppToken    string `mapstructure:"whatsapp_token"`
}

// Load reads the deployment config from path with viper (GOSERVE_DEPLOY_* env
// overrides layered on top) and validates it with go-playground/validator.
func Load(path string) (Config, error) {
	v := viper.New()
	v.SetConfigType("yaml")
	switch {
	case path != "":
		v.SetConfigFile(path)
	case os.Getenv(ConfigEnvVar) != "":
		v.SetConfigFile(os.Getenv(ConfigEnvVar))
	default:
		return Config{}, errors.New("no deploy config: pass --config or set GOSERVE_DEPLOY_CONFIG")
	}

	setDefaults(v)
	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	if err := v.ReadInConfig(); err != nil {
		return Config{}, fmt.Errorf("read deploy config: %w", err)
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return Config{}, fmt.Errorf("unmarshal deploy config: %w", err)
	}
	if err := validateConfig(&cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func setDefaults(v *viper.Viper) {
	v.SetDefault("image.ref", "")
	v.SetDefault("service.name", "goserve")
	v.SetDefault("service.min_instances", 0)
	v.SetDefault("service.max_instances", 5)
	v.SetDefault("service.cpu", "1")
	v.SetDefault("service.memory", "256Mi")
	v.SetDefault("service.cpu_idle", true)
	v.SetDefault("service.public", true)
	v.SetDefault("service.env", map[string]string{})
	v.SetDefault("domains.enabled", false)
	v.SetDefault("spa.mode", SPAModeGCS)
	v.SetDefault("spa.bucket", "")
	v.SetDefault("spa.seed_dir", "../dev/sample-spa")
	v.SetDefault("spa.proxy_url", "")
	v.SetDefault("notify.channel", NotifyChannelEmail)
	v.SetDefault("notify.email.adapter", EmailAdapterResend)
	v.SetDefault("notify.email.from", "")
	v.SetDefault("usage.client_ip_source", ClientIPSourceXFF)
	v.SetDefault("secrets.cookie_secret", "")
	v.SetDefault("secrets.resend_api_key", "")
	v.SetDefault("secrets.telegram_bot_token", "")
	v.SetDefault("secrets.whatsapp_token", "")
}

func init() {
	engine.RegisterStructValidation(validateConfigStruct, Config{})
}

// validateConfigStruct enforces the cross-field rules mirrored from the app:
// in single-site mode the email sender needs a from address, in multi-site
// mode each site needs a valid, unique hostname and the secret required by
// its notification channel. The cookie secret is always required so the
// deployed service starts under the default ip-and-cookie strategy.
func validateConfigStruct(sl validator.StructLevel) {
	c := sl.Current().Interface().(Config)

	seen := make(map[string]struct{}, len(c.Sites))
	needsResendKey, needsTelegramToken, needsWhatsAppToken := false, false, false
	for i, site := range c.Sites {
		host, _ := site["host"].(string)
		if err := engine.Var(host, "hostname"); err != nil {
			sl.ReportError(host, fmt.Sprintf("Sites[%d].Host", i), "sites.host", "hostname", host)
		}
		if host != "" {
			if _, dup := seen[host]; dup {
				sl.ReportError(host, fmt.Sprintf("Sites[%d].Host", i), "sites.host", "unique", host)
			}
			seen[host] = struct{}{}
		}
		if notify, ok := site["notify"].(map[string]any); ok {
			channel, _ := notify["channel"].(string)
			switch channel {
			case NotifyChannelEmail:
				if email, ok := notify["email"].(map[string]any); ok {
					if adapter, _ := email["adapter"].(string); adapter == EmailAdapterResend {
						needsResendKey = true
					}
				}
			case NotifyChannelTelegram:
				needsTelegramToken = true
			case NotifyChannelWhatsApp:
				needsWhatsAppToken = true
			}
		}
	}
	if needsResendKey && c.Secrets.ResendAPIKey == "" {
		sl.ReportError(c.Secrets.ResendAPIKey, "Secrets.ResendAPIKey", "secrets.resend_api_key", "required", "a site uses the resend adapter")
	}
	if needsTelegramToken && c.Secrets.TelegramBotToken == "" {
		sl.ReportError(c.Secrets.TelegramBotToken, "Secrets.TelegramBotToken", "secrets.telegram_bot_token", "required", "a site uses the telegram channel")
	}
	if needsWhatsAppToken && c.Secrets.WhatsAppToken == "" {
		sl.ReportError(c.Secrets.WhatsAppToken, "Secrets.WhatsAppToken", "secrets.whatsapp_token", "required", "a site uses the whatsapp channel")
	}

	// Domain mappings serve one hostname each, so they need the sites list.
	if c.Domains.Enabled && len(c.Sites) == 0 {
		sl.ReportError(c.Domains.Enabled, "Domains.Enabled", "domains.enabled", "requires_sites", "")
	}

	// Single-site (fallback) mode: the top-level spa/notify keys are deployed
	// as environment variables.
	if len(c.Sites) == 0 {
		if c.SPA.Mode == SPAModeProxy && c.SPA.ProxyURL == "" {
			sl.ReportError(c.SPA.ProxyURL, "SPA.ProxyURL", "spa.proxy_url", "required", "spa.mode = proxy")
		}
		if c.Notify.Channel == NotifyChannelEmail {
			if c.Notify.Email.Adapter == EmailAdapterResend && c.Secrets.ResendAPIKey == "" {
				sl.ReportError(c.Secrets.ResendAPIKey, "Secrets.ResendAPIKey", "secrets.resend_api_key", "required", "email.adapter = resend")
			}
			if c.Notify.Email.From == "" {
				sl.ReportError(c.Notify.Email.From, "Notify.Email.From", "notify.email.from", "required", "single-site email channel")
			}
		}
	}
	if c.Secrets.CookieSecret == "" {
		sl.ReportError(c.Secrets.CookieSecret, "Secrets.CookieSecret", "secrets.cookie_secret", "required", "default ip-and-cookie strategy")
	}

	if mi, ok := memoryMi(c.Service.Memory); ok && mi < minMemoryMi && !c.Service.CPUIdle {
		sl.ReportError(c.Service.Memory, "Service.Memory", "service.memory", "min_memory", fmt.Sprintf("%d", minMemoryMi))
	}
}

// minMemoryMi is the smallest memory Cloud Run accepts for a container whose
// CPU is always allocated. The program does not set cpuIdle, so CPU is always
// allocated and the API rejects anything below this.
const minMemoryMi = 512

// memoryMi converts a Cloud Run memory quantity (e.g. "512Mi", "1Gi") to MiB.
func memoryMi(s string) (int, bool) {
	for _, u := range []struct {
		suffix string
		mul    int
	}{{"Mi", 1}, {"Gi", 1024}, {"M", 1}, {"G", 1000}} {
		if strings.HasSuffix(s, u.suffix) {
			n, err := strconv.Atoi(strings.TrimSuffix(s, u.suffix))
			if err != nil {
				return 0, false
			}
			return n * u.mul, true
		}
	}
	return 0, false
}

func validateConfig(cfg *Config) error {
	if err := engine.Struct(cfg); err != nil {
		return humanize(err)
	}
	return nil
}

func humanize(err error) error {
	var verr validator.ValidationErrors
	if !errors.As(err, &verr) {
		return fmt.Errorf("invalid deploy config: %w", err)
	}
	msgs := make([]string, 0, len(verr))
	for _, fe := range verr {
		msgs = append(msgs, fieldMessage(fe))
	}
	return fmt.Errorf("invalid deploy config: %s", strings.Join(msgs, "; "))
}

func fieldMessage(fe validator.FieldError) string {
	ns := strings.ToLower(fe.StructNamespace())
	if fe.Tag() == "required" {
		return fmt.Sprintf("%s is required (value %q)", ns, fe.Value())
	}
	if fe.Tag() == "min_memory" {
		return fmt.Sprintf("%s must be at least %sMi when CPU is always allocated (set service.cpu_idle: true or raise the limit) (value %q)", ns, fe.Param(), fe.Value())
	}
	if fe.Tag() == "requires_sites" {
		return fmt.Sprintf("%s requires a non-empty sites list (value %q)", ns, fe.Value())
	}
	return fmt.Sprintf("%s failed %s validation (value %q)", ns, fe.Tag(), fe.Value())
}
