package main

import (
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"

	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp"
	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp/cloudrunv2"
	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp/projects"
	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp/secretmanager"
	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp/serviceaccount"
	"github.com/pulumi/pulumi-gcp/sdk/v8/go/gcp/storage"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"goserve-deploy/config"
)

const (
	//nolint:gosec // Secret Manager resource ids (not credentials).
	cookieSecretID = "goserve-cookie-secret"
	//nolint:gosec // Secret Manager resource ids (not credentials).
	resendSecretID = "goserve-resend-api-key"
)

// deploy is the provisioning pass: assets → secrets → identity → Cloud Run
// service. The container image is built and pushed by the CI pipeline and
// referenced by digest via cfg.Image.Ref — Pulumi never builds images.
func deploy(ctx *pulumi.Context, cfg config.Config) error {
	gcpProvider, err := gcp.NewProvider(ctx, "gcp", &gcp.ProviderArgs{
		Project: pulumi.String(cfg.Project),
		Region:  pulumi.String(cfg.Region),
	})
	if err != nil {
		return err
	}
	opts := []pulumi.ResourceOption{pulumi.Provider(gcpProvider)}

	// 1. SPA bucket: create + seed when gcs mode and no bucket is given.
	var spaBucket pulumi.StringInput
	if cfg.SPA.Mode == config.SPAModeGCS {
		switch {
		case cfg.SPA.Bucket != "":
			spaBucket = pulumi.String(cfg.SPA.Bucket)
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
			spaBucket = b.Name
		}
	}

	// 2. Secrets (cookie signing + email adapter credentials).
	cookieSecret, _, err := makeSecret(ctx, gcpProvider, cfg.Project, "cookie-secret", cookieSecretID, cfg.Secrets.CookieSecret)
	if err != nil {
		return err
	}
	var resendSecret *secretmanager.Secret
	if cfg.Email.Adapter == config.EmailAdapterResend {
		resendSecret, _, err = makeSecret(ctx, gcpProvider, cfg.Project, "resend-secret", resendSecretID, cfg.Secrets.ResendAPIKey)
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
	if spaBucket != nil {
		if _, err := storage.NewBucketIAMMember(ctx, "sa-bucket-reader", &storage.BucketIAMMemberArgs{
			Bucket: spaBucket,
			Role:   pulumi.String("roles/storage.objectViewer"),
			Member: saMember,
		}, opts...); err != nil {
			return fmt.Errorf("bucket grant: %w", err)
		}
	}

	// 4. Cloud Run service.
	env, err := containerEnv(cfg, spaBucket)
	if err != nil {
		return err
	}
	service, err := cloudrunv2.NewService(ctx, cfg.Service.Name, &cloudrunv2.ServiceArgs{
		Project:  pulumi.String(cfg.Project),
		Location: pulumi.String(cfg.Region),
		Name:     pulumi.String(cfg.Service.Name),
		Ingress:  pulumi.String("INGRESS_TRAFFIC_ALL"),
		Template: &cloudrunv2.ServiceTemplateArgs{
			ServiceAccount: sa.Email,
			Scaling: &cloudrunv2.ServiceTemplateScalingArgs{
				MinInstanceCount: pulumi.Int(cfg.Service.MinInstances),
				MaxInstanceCount: pulumi.Int(cfg.Service.MaxInstances),
			},
			Containers: cloudrunv2.ServiceTemplateContainerArray{
				&cloudrunv2.ServiceTemplateContainerArgs{
					Name:  pulumi.String("goserve"),
					Image: pulumi.String(cfg.Image.Ref),
					Ports: &cloudrunv2.ServiceTemplateContainerPortsArgs{
						ContainerPort: pulumi.Int(8080),
					},
					Resources: &cloudrunv2.ServiceTemplateContainerResourcesArgs{
						Limits: pulumi.StringMap{
							"cpu":    pulumi.String(cfg.Service.CPU),
							"memory": pulumi.String(cfg.Service.Memory),
						},
					},
					Envs: env,
				},
			},
		},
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

	ctx.Export("url", service.Uri)
	ctx.Export("image", pulumi.String(cfg.Image.Ref))
	return nil
}

// containerEnv assembles the GOSERVE_* environment variables for the Cloud Run
// container. Secrets are referenced through Secret Manager by short name with
// version "latest" so value rotation does not require a redeploy.
func containerEnv(cfg config.Config, spaBucket pulumi.StringInput) (cloudrunv2.ServiceTemplateContainerEnvArray, error) {
	env := cloudrunv2.ServiceTemplateContainerEnvArray{
		&cloudrunv2.ServiceTemplateContainerEnvArgs{Name: pulumi.String("GOSERVE_SPA_MODE"), Value: pulumi.String(cfg.SPA.Mode)},
	}
	switch cfg.SPA.Mode {
	case config.SPAModeGCS:
		if spaBucket == nil {
			return nil, errors.New("spa mode gcs requires a bucket")
		}
		env = append(env, &cloudrunv2.ServiceTemplateContainerEnvArgs{
			Name: pulumi.String("GOSERVE_SPA_GCS_BUCKET"), Value: spaBucket,
		})
	case config.SPAModeProxy:
		env = append(env, &cloudrunv2.ServiceTemplateContainerEnvArgs{
			Name: pulumi.String("GOSERVE_SPA_PROXY_URL"), Value: pulumi.String(cfg.SPA.ProxyURL),
		})
	}

	env = append(env,
		&cloudrunv2.ServiceTemplateContainerEnvArgs{Name: pulumi.String("GOSERVE_EMAIL_ADAPTER"), Value: pulumi.String(cfg.Email.Adapter)},
		&cloudrunv2.ServiceTemplateContainerEnvArgs{Name: pulumi.String("GOSERVE_EMAIL_FROM"), Value: pulumi.String(cfg.Email.From)},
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
	switch cfg.Email.Adapter {
	case config.EmailAdapterResend:
		env = append(env, &cloudrunv2.ServiceTemplateContainerEnvArgs{
			Name: pulumi.String("GOSERVE_EMAIL_RESEND_API_KEY"),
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
