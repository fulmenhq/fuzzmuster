// Command fuzzmuster plans, runs and verifies fuzz campaigns over native
// fuzzing engines. This build implements the version, envinfo, doctor, init,
// plan, replay and verify commands.
package main

import (
	"context"
	"fmt"
	"os"

	appidentityembed "github.com/fulmenhq/fuzzmuster/internal/assets/appidentity"
	"github.com/fulmenhq/gofulmen/appidentity"
	"github.com/fulmenhq/gofulmen/foundry"
	"github.com/fulmenhq/gofulmen/signals"
	"go.uber.org/zap"

	"github.com/fulmenhq/fuzzmuster/internal/cmd"
	"github.com/fulmenhq/fuzzmuster/internal/config"
	"github.com/fulmenhq/fuzzmuster/internal/runtime"
)

// Set at link time by the Makefile (-X main.version=... and so on). Empty
// values are resolved from the build information Go records in the binary.
var (
	version   = ""
	commit    = ""
	buildDate = ""
	modified  = "" // "true" or "false"
)

func main() {
	ctx := context.Background()

	// Register the embedded app identity so the binary works outside the
	// repository.
	if err := appidentityembed.Register(); err != nil {
		fmt.Fprintf(os.Stderr, "fuzzmuster: failed to register embedded app identity: %v\n", err)
		os.Exit(foundry.ExitConfigInvalid)
	}

	identity, err := appidentity.Get(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fuzzmuster: failed to load app identity: %v\n", err)
		os.Exit(foundry.ExitConfigInvalid)
	}

	logger := runtime.SetupLogging(identity)

	signals.OnShutdown(func(ctx context.Context) error {
		logger.Debug("shutting down")
		return nil
	})
	_ = signals.EnableDoubleTap(signals.DoubleTapConfig{})
	go func() {
		if err := signals.Listen(ctx); err != nil {
			logger.Error("signal listener failed", zap.Error(err))
		}
	}()

	// A configuration that fails to load does not stop version, help,
	// envinfo or doctor; every other command refuses with exit 20.
	cfg, cfgErr := config.LoadConfig(ctx, identity, logger)
	if cfg == nil {
		cfg = &config.Config{}
	}

	cmd.SetVersionInfo(version, commit, buildDate, modified)
	cmd.Initialize(ctx, identity, logger, cfg, cfgErr)
	if err := cmd.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", identity.BinaryName, err)
		code := cmd.ExitCode(err)
		if code == foundry.ExitUsage {
			fmt.Fprintf(os.Stderr, "Run '%s --help' for usage.\n", identity.BinaryName)
		}
		os.Exit(code)
	}
	os.Exit(foundry.ExitSuccess)
}
