package main

import (
	"context"
	"fmt"

	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/store"
)

func runDBMigrate() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, err := store.Connect(ctx, cfg.ResolveDSN())
	if err != nil {
		return err
	}
	defer st.Close()
	applied, err := st.Migrate(ctx)
	if err != nil {
		return err
	}
	if len(applied) == 0 {
		fmt.Println("数据库结构已是最新（无待应用迁移）")
		return nil
	}
	for _, m := range applied {
		fmt.Printf("已应用: %03d_%s\n", m.Version, m.Name)
	}
	return nil
}
