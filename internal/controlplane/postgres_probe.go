package controlplane

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/postgresbinding"
)

var postgresProbeTable = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}[.][a-z_][a-z0-9_]{0,62}$`)

var postgresBindingName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var postgresDatabaseName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,62}$`)
var postgresDNSName = regexp.MustCompile(`(?i)^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func validPostgresBindingInput(input apigen.PostgresBindingInput) bool {
	return len(input.Name) <= 63 && postgresBindingName.MatchString(input.Name) &&
		validPostgresHost(input.Host) && input.Port >= 1 && input.Port <= 65535 &&
		postgresDatabaseName.MatchString(input.Database) && input.SecretVersionId != uuid.Nil
}

func validPostgresHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == ""
	}
	if len(host) > 253 {
		return false
	}
	for _, part := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if !postgresDNSName.MatchString(part) {
			return false
		}
	}
	return true
}

func verifyPostgresBinding(ctx context.Context, input apigen.PostgresBindingInput, value string, development bool) (string, error) {
	return probePostgresBinding(ctx, input, value, development, nil)
}

func probePostgresBinding(ctx context.Context, input apigen.PostgresBindingInput, value string, development bool, table pgx.Identifier) (string, error) {
	endpoint, err := postgresbinding.ConnectionURL(input.Host, input.Port, input.Database, value)
	if errors.Is(err, postgresbinding.ErrIncompleteCredentials) {
		return "PostgreSQL 凭据缺少有效的用户名或密码", err
	}
	if err != nil {
		return "PostgreSQL 凭据格式无效", err
	}
	endpoint.RawQuery = "sslmode=disable&sslnegotiation=postgres&sslcertmode=disable&target_session_attrs=any"
	cfg, err := pgx.ParseConfig(endpoint.String())
	if err != nil {
		return "PostgreSQL 连接配置无效", fmt.Errorf("build database connection: %w", err)
	}
	cfg.RuntimeParams = nil
	cfg.Fallbacks = nil
	ip, _ := netip.ParseAddr(input.Host)
	local := ip.Unmap().IsLoopback() || strings.EqualFold(strings.TrimSuffix(input.Host, "."), "localhost")
	if !(development && local) {
		cfg.TLSConfig = &tls.Config{ServerName: input.Host, MinVersion: tls.VersionTLS12}
	}
	dialer := &net.Dialer{}
	cfg.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("parse resolved database address: %w", err)
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return nil, fmt.Errorf("read resolved database address: %w", err)
		}
		ip = ip.Unmap()
		// Restrict plaintext probes to loopback after resolution.
		switch {
		case ip.IsLoopback() && development && local, ip.IsGlobalUnicast() && cfg.TLSConfig != nil:
			return dialer.DialContext(ctx, network, address)
		default:
			return nil, fmt.Errorf("database address %s is prohibited", ip)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			switch pgErr.Code {
			case "28P01", "28000":
				return "PostgreSQL 身份验证失败", fmt.Errorf("authenticate database connection: %w", err)
			case "3D000":
				return "PostgreSQL 数据库不存在", fmt.Errorf("select database: %w", err)
			}
		}
		return "无法连接 PostgreSQL，请检查主机、端口和 TLS 配置", fmt.Errorf("connect to database: %w", err)
	}
	diagnostic := "PostgreSQL 连接检查失败"
	checkErr := conn.Ping(ctx)
	if checkErr == nil && len(table) != 0 {
		diagnostic = "PostgreSQL 验证表读写失败，请检查验证表和凭据权限"
		checkErr = verifyPostgresTable(ctx, conn, table)
	}
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer stop()
	if err := errors.Join(checkErr, conn.Close(cleanup)); err != nil {
		return diagnostic, fmt.Errorf("check and close database connection: %w", err)
	}
	return "", nil
}

func verifyPostgresTable(ctx context.Context, conn *pgx.Conn, table pgx.Identifier) (err error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin read/write probe: %w", err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if rollbackErr := tx.Rollback(cleanup); rollbackErr != nil {
			err = errors.Join(err, fmt.Errorf("roll back read/write probe: %w", rollbackErr))
		}
	}()
	relation := table.Sanitize()
	id := uuid.New()
	if _, err := tx.Exec(ctx, "INSERT INTO "+relation+" (id) VALUES ($1)", id); err != nil {
		return fmt.Errorf("insert probe row: %w", err)
	}
	var found uuid.UUID
	if err := tx.QueryRow(ctx, "SELECT id FROM "+relation+" WHERE id = $1", id).Scan(&found); err != nil {
		return fmt.Errorf("read probe row: %w", err)
	}
	if found != id {
		return errors.New("unexpected PostgreSQL probe row")
	}
	return nil
}
