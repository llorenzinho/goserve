package main

import (
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp"
	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp/cloudrun"
	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp/cloudrunv2"
	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp/projects"
	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp/secretmanager"
	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp/serviceaccount"
	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp/storage"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"gopkg.in/yaml.v3"

	"goserve-deploy/config"
)

const (
	//nolint:gosec // Secret Manager resource ids (not credentials).
	cookieSecretID = "goserve-cookie-secret"
	//nolint:gosec // Secret Manager resource ids (not credentials).
	resendSecretID = "goserve-resend-api-key"
	//nolint:gosec // Secret Manager resource ids (not credentials).
	appConfigSecretID = "goserve-app-config"
)

// deploy is the provisioning pass: assets → secrets → identity → Cloud Run
// service. The container image is built and pushed by the CI pipeline and
// referenced by digest via cfg.Image.Ref — Pulumi never builds images.
//
// In multi-site mode the rendered app config (sites + usage) is stored in
// Secret Manager and mounted into the container at /app/config/config.yaml.
func deploy(ctx *pulumi.Context, cfg config.Config) error {
	gcpProvider, err := gcp.NewProvider(ctx, "gcp", &gcp.ProviderArgs{
		Project: pulumi.String(cfg.Project),
		Region:  pulumi.String(cfg.Region),
	})
	if err != nil {
		return err
	}
	opts := []pulumi.ResourceOption{pulumi.Provider(gcpProvider)}

	sitesMode := len(cfg.Sites) > 0

	// 1. SPA buckets: in multi-site mode each site references its own bucket
	// (pre-existing, no creation/seed); in single-site mode create + seed when
	// gcs mode and no bucket is given.
	var bucketGrants []pulumi.StringInput
	if sitesMode {
		for _, bucket := range siteBuckets(cfg) {
			bucketGrants = append(bucketGrants, pulumi.String(bucket))
		}
	} else if cfg.SPA.Mode == config.SPAModeGCS {
		switch {
		case cfg.SPA.Bucket != "":
			bucketGrants = append(bucketGrants, pulumi.String(cfg.SPA.Bucket))
		default:
			b, err := storage.NewBucket(ctx, "spa-bucket", &storage.BucketArgs{
				Project:                  pulumi.String(cfg.Project),
				Location:                 pulumi.String(cfg.Region),
				UniformBucketLevelAccess: pulumi.Bool(true),
			}, opts...)
			if err != nil {
				return fmt.Errorf("spa bucket: %w", err)
			}
			if _, err := seedSPABucket(ctx, b.Name, cfg.SPA.SeedDir, opts...); err != nil {
				return fmt.Errorf("seed spa bucket: %w", err)
			}
			bucketGrants = append(bucketGrants, b.Name)
		}
	}

	// 2. Secrets: cookie signing secret, optional resend API key, and the
	// rendered app config in multi-site mode.
	cookieSecret, _, err := makeSecret(ctx, gcpProvider, cfg.Project, "cookie-secret", cookieSecretID, cfg.Secrets.CookieSecret)
	if err != nil {
		return err
	}
	var resendSecret *secretmanager.Secret
	if cfg.Secrets.ResendAPIKey != "" {
		resendSecret, _, err = makeSecret(ctx, gcpProvider, cfg.Project, "resend-secret", resendSecretID, cfg.Secrets.ResendAPIKey)
		if err != nil {
			return err
		}
	}
	var appConfigSecret *secretmanager.Secret
	if sitesMode {
		rendered, err := renderAppConfig(cfg)
		if err != nil {
			return err
		}
		appConfigSecret, _, err = makeSecret(ctx, gcpProvider, cfg.Project, "app-config", appConfigSecretID, rendered)
		if err != nil {
			return err
		}
	}

	// 3. Cloud Run service identity.
	sa, err := serviceaccount.NewAccount(ctx, "run-sa", &serviceaccount.AccountArgs{
		Project:     pulumi.String(cfg.Project),
		AccountId:   pulumi.String(cloudrunAccountID(cfg.Service.Name)),
		DisplayName: pulumi.String(fmt.Sprintf("%s Cloud Run service identity", cfg.Service.Name)),
	}, opts...)
	if err != nil {
		return fmt.Errorf("service account: %w", err)
	}
	saMember := pulumi.Sprintf("serviceAccount:%s", sa.Email)

	if _, err := projects.NewIAMMember(ctx, "sa-logwriter", &projects.IAMMemberArgs{
		Project: pulumi.String(cfg.Project),
		Role:    pulumi.String("roles/logging.logWriter"),
		Member:  saMember,
	}, opts...); err != nil {
		return fmt.Errorf("logwriter grant: %w", err)
	}
	// Cloud Run pulls the container image with this runtime identity, so it
	// needs read access to the Artifact Registry repository. The repository is
	// created and pushed to by CI (external to this stack), hence the
	// project-level grant rather than a repository-scoped one.
	if _, err := projects.NewIAMMember(ctx, "sa-artifact-reader", &projects.IAMMemberArgs{
		Project: pulumi.String(cfg.Project),
		Role:    pulumi.String("roles/artifactregistry.reader"),
		Member:  saMember,
	}, opts...); err != nil {
		return fmt.Errorf("artifact registry reader grant: %w", err)
	}
	if _, err := secretmanager.NewSecretIamMember(ctx, "sa-cookie-reader", &secretmanager.SecretIamMemberArgs{
		SecretId: cookieSecret.ID(),
		Role:     pulumi.String("roles/secretmanager.secretAccessor"),
		Member:   saMember,
	}, opts...); err != nil {
		return fmt.Errorf("cookie secret grant: %w", err)
	}
	if resendSecret != nil {
		if _, err := secretmanager.NewSecretIamMember(ctx, "sa-resend-reader", &secretmanager.SecretIamMemberArgs{
			SecretId: resendSecret.ID(),
			Role:     pulumi.String("roles/secretmanager.secretAccessor"),
			Member:   saMember,
		}, opts...); err != nil {
			return fmt.Errorf("resend secret grant: %w", err)
		}
	}
	if appConfigSecret != nil {
		if _, err := secretmanager.NewSecretIamMember(ctx, "sa-config-reader", &secretmanager.SecretIamMemberArgs{
			SecretId: appConfigSecret.ID(),
			Role:     pulumi.String("roles/secretmanager.secretAccessor"),
			Member:   saMember,
		}, opts...); err != nil {
			return fmt.Errorf("app config grant: %w", err)
		}
	}
	for i, bucket := range bucketGrants {
		if _, err := storage.NewBucketIAMMember(ctx, fmt.Sprintf("sa-bucket-reader-%d", i), &storage.BucketIAMMemberArgs{
			Bucket: bucket,
			Role:   pulumi.String("roles/storage.objectViewer"),
			Member: saMember,
		}, opts...); err != nil {
			return fmt.Errorf("bucket grant: %w", err)
		}
	}

	// 4. Cloud Run service.
	env, err := containerEnv(cfg, sitesMode)
	if err != nil {
		return err
	}
	container := &cloudrunv2.ServiceTemplateContainerArgs{
		Name:  pulumi.String("goserve"),
		Image: pulumi.String(cfg.Image.Ref),
		Ports: &cloudrunv2.ServiceTemplateContainerPortsArgs{
			ContainerPort: pulumi.Int(8080),
		},
		Resources: &cloudrunv2.ServiceTemplateContainerResourcesArgs{
			// Because `limits` is set, cpuIdle must be explicit. true keeps
			// CPU allocated only during requests (throttled); false means
			// always allocated, which requires >= 512Mi of memory.
			CpuIdle: pulumi.Bool(cfg.Service.CPUIdle),
			Limits: pulumi.StringMap{
				"cpu":    pulumi.String(cfg.Service.CPU),
				"memory": pulumi.String(cfg.Service.Memory),
			},
		},
		Envs: env,
	}
	template := &cloudrunv2.ServiceTemplateArgs{
		ServiceAccount: sa.Email,
		Scaling: &cloudrunv2.ServiceTemplateScalingArgs{
			MinInstanceCount: pulumi.Int(cfg.Service.MinInstances),
			MaxInstanceCount: pulumi.Int(cfg.Service.MaxInstances),
		},
		Containers: cloudrunv2.ServiceTemplateContainerArray{container},
	}
	if appConfigSecret != nil {
		template.Volumes = cloudrunv2.ServiceTemplateVolumeArray{
			&cloudrunv2.ServiceTemplateVolumeArgs{
				Name: pulumi.String("config"),
				Secret: &cloudrunv2.ServiceTemplateVolumeSecretArgs{
					Secret: appConfigSecret.ID(),
					Items: cloudrunv2.ServiceTemplateVolumeSecretItemArray{
						&cloudrunv2.ServiceTemplateVolumeSecretItemArgs{
							Path:    pulumi.String("config.yaml"),
							Version: pulumi.String("latest"),
						},
					},
				},
			},
		}
		container.VolumeMounts = cloudrunv2.ServiceTemplateContainerVolumeMountArray{
			&cloudrunv2.ServiceTemplateContainerVolumeMountArgs{
				Name:      pulumi.String("config"),
				MountPath: pulumi.String("/app/config"),
			},
		}
	}

	service, err := cloudrunv2.NewService(ctx, cfg.Service.Name, &cloudrunv2.ServiceArgs{
		Project:  pulumi.String(cfg.Project),
		Location: pulumi.String(cfg.Region),
		Name:     pulumi.String(cfg.Service.Name),
		Ingress:  pulumi.String("INGRESS_TRAFFIC_ALL"),
		Template: template,
	}, opts...)
	if err != nil {
		return fmt.Errorf("cloud run service: %w", err)
	}

	// 5. Public access (the server enforces its own per-client rate limits).
	if cfg.Service.Public {
		if _, err := cloudrunv2.NewServiceIamMember(ctx, "public-invoker", &cloudrunv2.ServiceIamMemberArgs{
			Project:  pulumi.String(cfg.Project),
			Location: pulumi.String(cfg.Region),
			Name:     service.Name,
			Role:     pulumi.String("roles/run.invoker"),
			Member:   pulumi.String("allUsers"),
		}, opts...); err != nil {
			return fmt.Errorf("public invoker grant: %w", err)
		}
	}

	// 6. Domain mappings: one per site host, so the service answers on the
	// tenant hostnames over HTTPS with a Google-managed certificate. Cloud DNS
	// is not managed here; the required records are exported as `dns_records`.
	if cfg.Domains.Enabled {
		if err := createDomainMappings(ctx, cfg, service, opts); err != nil {
			return err
		}
	}

	ctx.Export("url", service.Uri)
	ctx.Export("image", pulumi.String(cfg.Image.Ref))
	return nil
}

// containerEnv assembles the GOSERVE_* environment variables for the Cloud Run
// container. In multi-site mode the whole app config comes from the mounted
// config file; in single-site mode settings are passed as env vars and
// secrets are referenced through Secret Manager by short name with version
// "latest" (so value rotation does not require a redeploy).
func containerEnv(cfg config.Config, sitesMode bool) (cloudrunv2.ServiceTemplateContainerEnvArray, error) {
	if sitesMode {
		env := cloudrunv2.ServiceTemplateContainerEnvArray{
			&cloudrunv2.ServiceTemplateContainerEnvArgs{
				Name:  pulumi.String("GOSERVE_CONFIG"),
				Value: pulumi.String("/app/config/config.yaml"),
			},
		}
		for k, v := range cfg.Service.Env {
			env = append(env, &cloudrunv2.ServiceTemplateContainerEnvArgs{
				Name:  pulumi.String(k),
				Value: pulumi.String(v),
			})
		}
		return env, nil
	}

	var spaBucket pulumi.StringInput
	env := cloudrunv2.ServiceTemplateContainerEnvArray{
		&cloudrunv2.ServiceTemplateContainerEnvArgs{Name: pulumi.String("GOSERVE_SPA_MODE"), Value: pulumi.String(cfg.SPA.Mode)},
	}
	switch cfg.SPA.Mode {
	case config.SPAModeGCS:
		if cfg.SPA.Bucket == "" {
			return nil, errors.New("spa mode gcs requires a bucket in single-site mode")
		}
		spaBucket = pulumi.String(cfg.SPA.Bucket)
		env = append(env, &cloudrunv2.ServiceTemplateContainerEnvArgs{
			Name: pulumi.String("GOSERVE_SPA_GCS_BUCKET"), Value: spaBucket,
		})
	case config.SPAModeProxy:
		env = append(env, &cloudrunv2.ServiceTemplateContainerEnvArgs{
			Name: pulumi.String("GOSERVE_SPA_PROXY_URL"), Value: pulumi.String(cfg.SPA.ProxyURL),
		})
	}

	env = append(env,
		&cloudrunv2.ServiceTemplateContainerEnvArgs{Name: pulumi.String("GOSERVE_NOTIFY_CHANNEL"), Value: pulumi.String(cfg.Notify.Channel)},
		&cloudrunv2.ServiceTemplateContainerEnvArgs{Name: pulumi.String("GOSERVE_NOTIFY_EMAIL_ADAPTER"), Value: pulumi.String(cfg.Notify.Email.Adapter)},
		&cloudrunv2.ServiceTemplateContainerEnvArgs{Name: pulumi.String("GOSERVE_NOTIFY_EMAIL_FROM"), Value: pulumi.String(cfg.Notify.Email.From)},
		&cloudrunv2.ServiceTemplateContainerEnvArgs{Name: pulumi.String("GOSERVE_USAGE_COOKIE_SECURE"), Value: pulumi.String("true")},
		&cloudrunv2.ServiceTemplateContainerEnvArgs{Name: pulumi.String("GOSERVE_USAGE_CLIENT_IP_SOURCE"), Value: pulumi.String(cfg.Usage.ClientIPSource)},
		&cloudrunv2.ServiceTemplateContainerEnvArgs{
			Name: pulumi.String("GOSERVE_USAGE_COOKIE_SECRET"),
			ValueSource: &cloudrunv2.ServiceTemplateContainerEnvValueSourceArgs{
				SecretKeyRef: &cloudrunv2.ServiceTemplateContainerEnvValueSourceSecretKeyRefArgs{
					Secret:  pulumi.String(cookieSecretID),
					Version: pulumi.String("latest"),
				},
			},
		},
	)
	switch cfg.Notify.Email.Adapter {
	case config.EmailAdapterResend:
		env = append(env, &cloudrunv2.ServiceTemplateContainerEnvArgs{
			Name: pulumi.String("GOSERVE_NOTIFY_EMAIL_RESEND_API_KEY"),
			ValueSource: &cloudrunv2.ServiceTemplateContainerEnvValueSourceArgs{
				SecretKeyRef: &cloudrunv2.ServiceTemplateContainerEnvValueSourceSecretKeyRefArgs{
					Secret:  pulumi.String(resendSecretID),
					Version: pulumi.String("latest"),
				},
			},
		})
	case config.EmailAdapterSMTP:
		// SMTP host/port/credentials are supplied through service.env.
	}

	for k, v := range cfg.Service.Env {
		env = append(env, &cloudrunv2.ServiceTemplateContainerEnvArgs{
			Name:  pulumi.String(k),
			Value: pulumi.String(v),
		})
	}
	return env, nil
}

// siteBuckets collects the unique GCS buckets referenced by the sites.
func siteBuckets(cfg config.Config) []string {
	seen := map[string]bool{}
	var buckets []string
	for _, site := range cfg.Sites {
		spa, _ := site["spa"].(map[string]any)
		if spa == nil {
			continue
		}
		if mode, _ := spa["mode"].(string); mode != config.SPAModeGCS {
			continue
		}
		gcs, _ := spa["gcs"].(map[string]any)
		if gcs == nil {
			continue
		}
		bucket, _ := gcs["bucket"].(string)
		if bucket == "" || seen[bucket] {
			continue
		}
		seen[bucket] = true
		buckets = append(buckets, bucket)
	}
	sort.Strings(buckets)
	return buckets
}

// createDomainMappings creates one Cloud Run domain mapping per site host and
// exports the DNS records each mapping requires as the `dns_records` stack
// output (host → ["TYPE NAME DATA", ...]). Cloud DNS lives outside this stack,
// so the records are applied by hand.
func createDomainMappings(ctx *pulumi.Context, cfg config.Config, service *cloudrunv2.Service, opts []pulumi.ResourceOption) error {
	records := pulumi.Map{}
	for _, host := range siteHosts(cfg) {
		dm, err := cloudrun.NewDomainMapping(ctx, "dm-"+resourceName(host), &cloudrun.DomainMappingArgs{
			Location: pulumi.String(cfg.Region),
			Name:     pulumi.String(host),
			Project:  pulumi.String(cfg.Project),
			Metadata: &cloudrun.DomainMappingMetadataArgs{
				// In Cloud Run the namespace must be the project id or number.
				Namespace: pulumi.String(cfg.Project),
			},
			Spec: &cloudrun.DomainMappingSpecArgs{
				// Google-managed TLS certificate for the hostname.
				CertificateMode: pulumi.String("AUTOMATIC"),
				// The route must already exist: the Cloud Run service.
				RouteName: service.Name,
			},
		}, append(opts, pulumi.DependsOn([]pulumi.Resource{service}))...)
		if err != nil {
			return fmt.Errorf("domain mapping %s: %w", host, err)
		}
		records[host] = dm.Statuses.ApplyT(func(statuses []cloudrun.DomainMappingStatus) []string {
			var out []string
			for _, st := range statuses {
				for _, rr := range st.ResourceRecords {
					out = append(out, strings.Join([]string{derefString(rr.Type), derefString(rr.Name), derefString(rr.Rrdata)}, " "))
				}
			}
			return out
		})
	}
	ctx.Export("dns_records", records)
	return nil
}

// siteHosts returns the configured site hostnames, in config order.
func siteHosts(cfg config.Config) []string {
	hosts := make([]string, 0, len(cfg.Sites))
	for _, site := range cfg.Sites {
		if host, _ := site["host"].(string); host != "" {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

// resourceName turns a hostname into a Pulumi logical name (dots and
// underscores to hyphens).
func resourceName(host string) string {
	return strings.NewReplacer(".", "-", "_", "-").Replace(host)
}

// derefString reads an optional string field coming from the provider.
func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// renderAppConfig produces the goserve application config YAML for multi-site
// mode: the sites list (verbatim) plus the global usage block. The channel
// secrets (resend API key, telegram bot token, whatsapp token) are injected
// into each site's notify block from the deployment secrets; the whole
// document lives in Secret Manager, so it is encrypted at rest.
func renderAppConfig(cfg config.Config) (string, error) {
	sites := make([]map[string]any, 0, len(cfg.Sites))
	for _, site := range cfg.Sites {
		s := deepCopyMap(site)
		if notify, ok := s["notify"].(map[string]any); ok {
			channel, _ := notify["channel"].(string)
			switch channel {
			case config.NotifyChannelEmail:
				if email, ok := notify["email"].(map[string]any); ok {
					if adapter, _ := email["adapter"].(string); adapter == config.EmailAdapterResend {
						resend, _ := email["resend"].(map[string]any)
						if resend == nil {
							resend = map[string]any{}
							email["resend"] = resend
						}
						resend["api_key"] = cfg.Secrets.ResendAPIKey
					}
				}
			case config.NotifyChannelTelegram:
				telegram, _ := notify["telegram"].(map[string]any)
				if telegram == nil {
					telegram = map[string]any{}
					notify["telegram"] = telegram
				}
				telegram["bot_token"] = cfg.Secrets.TelegramBotToken
			case config.NotifyChannelWhatsApp:
				wa, _ := notify["whatsapp"].(map[string]any)
				if wa == nil {
					wa = map[string]any{}
					notify["whatsapp"] = wa
				}
				wa["token"] = cfg.Secrets.WhatsAppToken
			}
		}
		sites = append(sites, s)
	}

	doc := map[string]any{
		"sites": sites,
		"usage": map[string]any{
			"strategy":                   "ip-and-cookie",
			"cookie_name":                "gs_id",
			"cookie_secure":              true,
			"cookie_secret":              cfg.Secrets.CookieSecret,
			"client_ip_source":           cfg.Usage.ClientIPSource,
			"max_sends_per_window":       5,
			"max_recipients_per_request": 10,
			"window":                     "1h",
		},
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("render app config: %w", err)
	}
	return string(out), nil
}

// deepCopyMap recursively copies a map so rendering never mutates the loaded
// config.
func deepCopyMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if m, ok := v.(map[string]any); ok {
			out[k] = deepCopyMap(m)
			continue
		}
		out[k] = v
	}
	return out
}

func makeSecret(ctx *pulumi.Context, provider *gcp.Provider, project, name, id, value string) (*secretmanager.Secret, *secretmanager.SecretVersion, error) {
	s, err := secretmanager.NewSecret(ctx, name, &secretmanager.SecretArgs{
		Project:     pulumi.String(project),
		SecretId:    pulumi.String(id),
		Replication: &secretmanager.SecretReplicationArgs{Auto: &secretmanager.SecretReplicationAutoArgs{}},
	}, pulumi.Provider(provider))
	if err != nil {
		return nil, nil, fmt.Errorf("secret %s: %w", id, err)
	}
	ver, err := secretmanager.NewSecretVersion(ctx, name+"-version", &secretmanager.SecretVersionArgs{
		Secret:     s.ID(),
		SecretData: pulumi.String(value),
	}, pulumi.Provider(provider))
	if err != nil {
		return nil, nil, fmt.Errorf("secret version %s: %w", id, err)
	}
	return s, ver, nil
}

// seedSPABucket uploads every file in dir (non-recursive) to the bucket.
func seedSPABucket(ctx *pulumi.Context, bucket pulumi.StringInput, dir string, opts ...pulumi.ResourceOption) ([]pulumi.Resource, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if warnErr := ctx.Log.Warn(fmt.Sprintf("spa seed dir %q not found; skipping upload", dir), nil); warnErr != nil {
				return nil, warnErr
			}
			return nil, nil
		}
		return nil, err
	}
	var resources []pulumi.Resource
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		contentType := mime.TypeByExtension(filepath.Ext(name))
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		obj, err := storage.NewBucketObject(ctx, "spa-"+name, &storage.BucketObjectArgs{
			Bucket:      bucket,
			Name:        pulumi.String(name),
			Source:      pulumi.NewFileAsset(filepath.Join(dir, name)),
			ContentType: pulumi.String(contentType),
		}, opts...)
		if err != nil {
			return nil, err
		}
		resources = append(resources, obj)
	}
	return resources, nil
}

// cloudrunAccountID derives a GCP service-account id (6–30 chars, lowercase
// letters/digits/hyphens) from a Cloud Run service name.
func cloudrunAccountID(serviceName string) string {
	const suffix = "-run"
	if len(serviceName) > 30-len(suffix) {
		serviceName = serviceName[:30-len(suffix)]
	}
	return serviceName + suffix
}
