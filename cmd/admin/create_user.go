package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/wendaining/cloudlet/internal/database"
	"golang.org/x/term"
)

func createUserCommand() *cobra.Command {
	var email string
	cmd := &cobra.Command{
		Use:   "create-user --email EMAIL",
		Short: "为当前实例创建登录账号",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) (err error) {
			address, err := database.NormalizeEmail(email)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			store, err := database.Open(ctx, os.Getenv("CLOUDLET_DATABASE_URL"))
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, store.SQL.Close()) }()
			if err := store.CheckVersion(ctx); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "请输入 %s 的登录密码（16 至 72 字节） ", address); err != nil {
				return err
			}
			password, err := term.ReadPassword(int(os.Stdin.Fd()))
			if err != nil {
				return fmt.Errorf("读取登录密码: %w", err)
			}
			defer clear(password)
			if _, err := fmt.Fprintln(cmd.ErrOrStderr()); err != nil {
				return err
			}
			created, err := store.CreateUser(ctx, address, password)
			if err != nil {
				return err
			}
			if !created {
				return fmt.Errorf("账号 %s 已存在", address)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "已创建登录账号 %s\n", address)
			return err
		},
	}
	cmd.Flags().StringVar(&email, "email", "", "登录邮箱")
	if err := cmd.MarkFlagRequired("email"); err != nil {
		panic(err)
	}
	return cmd
}
