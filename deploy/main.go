// Command goserve-deploy provisions the goserve application on Google Cloud
// Run: it builds and pushes the container image, then deploys the service and
// its dependencies (Artifact Registry, GCS bucket, Secret Manager, service
// account, IAM).
//
// It reads a viper-managed, validator-checked deployment config — one YAML
// file per deployment under configs/ — so the same program is reused for any
// number of projects:
//
//	pulumi up -s <stack>        # with GOSERVE_DEPLOY_CONFIG=configs/<name>.yaml
//
// or, equivalently, `task deploy:up STACK=<name>`.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"goserve-deploy/config"
)

func main() {
	cfgPath := flag.String("config", "", "deployment config YAML (default: $GOSERVE_DEPLOY_CONFIG)")
	flag.Parse()

	path := *cfgPath
	if path == "" {
		path = os.Getenv(config.ConfigEnvVar)
	}

	pulumi.Run(func(ctx *pulumi.Context) error {
		// Load inside the Pulumi callback so a bad config is reported as a
		// proper diagnostic instead of a bare "program exited with non-zero
		// exit code: 1".
		cfg, err := config.Load(path)
		if err != nil {
			return err
		}
		if cfg.Stack != "" && cfg.Stack != ctx.Stack() {
			if err := ctx.Log.Warn(fmt.Sprintf("config declares stack %q but running under stack %q; deploy anyway?", cfg.Stack, ctx.Stack()), nil); err != nil {
				return err
			}
		}
		return deploy(ctx, cfg)
	})
}
