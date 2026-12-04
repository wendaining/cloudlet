package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/staticdeploy"
)

func staticSiteCleanupCommand() *cobra.Command {
	var configPath, cutoff string
	cmd := &cobra.Command{
		Use:   "clean-static-versions",
		Short: "清理超过保留期限且没有发布引用的静态站点版本",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) (err error) {
			before, err := time.Parse(time.RFC3339, cutoff)
			if err != nil {
				return fmt.Errorf("无效的清理截止时间 %q，要求 RFC 3339 时间: %w", cutoff, err)
			}
			if before.After(time.Now()) {
				return fmt.Errorf("无效的清理截止时间 %q，要求不晚于当前时间", cutoff)
			}
			cfg, err := config.Load(configPath)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			store, err := database.Open(ctx, cfg.DatabaseURL)
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, store.SQL.Close()) }()
			if err := store.CheckVersion(ctx); err != nil {
				return err
			}
			removed, err := staticdeploy.CleanExpiredVersions(ctx, store, cfg.SiteStorageDirectory, before)
			if err != nil {
				return fmt.Errorf("已确认清理 %d 个静态版本: %w", removed, err)
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
				Removed int `json:"removed"`
			}{Removed: removed})
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "configs/cloudlet.json", "服务 JSON 配置文件")
	cmd.Flags().StringVar(&cutoff, "before", "", "保留期限截止时间（RFC 3339）")
	return cmd
}
