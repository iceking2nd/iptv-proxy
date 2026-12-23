package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/spf13/cobra"

	"github.com/iceking2nd/iptv-proxy/internal/app"
	"github.com/iceking2nd/iptv-proxy/internal/config"
	"github.com/iceking2nd/iptv-proxy/internal/logging"
)

var version = "dev"

func main() {
	var configPath string
	var logLevel string

	root := &cobra.Command{
		Use:           "iptv-proxy",
		Short:         "Multicast-to-HTTP IPTV proxy with separate auth and multicast interfaces",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(configPath, logLevel)
			if err != nil {
				return err
			}
			if err := logging.Setup(cfg.Log.Level); err != nil {
				return err
			}
			logging.WithFunc(0).WithFields(map[string]any{
				"version": version,
				"config":  configPath,
			}).Info("starting iptv-proxy")
			ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals()...)
			defer stop()
			return app.Run(ctx, cfg, version)
		},
	}
	root.PersistentFlags().StringVarP(&configPath, "config", "c", "", "path to YAML configuration file")
	root.PersistentFlags().StringVar(&logLevel, "log-level", "", "override log.level (trace/debug/info/warn/error)")

	versionCmd := &cobra.Command{
		Use:   "version",
		Short: "Print version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Println(version)
		},
	}
	root.AddCommand(versionCmd)

	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
