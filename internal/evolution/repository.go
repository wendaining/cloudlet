package evolution

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

type repositoryPolicy struct {
	allowLocal bool
	hosts      map[string]bool
}

func newRepositoryPolicy(development bool, extra []string) (repositoryPolicy, error) {
	p := repositoryPolicy{allowLocal: development, hosts: map[string]bool{
		"github.com": true, "gitlab.com": true, "bitbucket.org": true, "codeberg.org": true,
	}}
	for _, host := range extra {
		canonical, err := gitHostname(host)
		if err != nil {
			return repositoryPolicy{}, fmt.Errorf("evolution_git_hosts %q: %w", host, err)
		}
		p.hosts[canonical] = true
	}
	return p, nil
}

// DNS names are exact operator-approved origins. Never accept wildcard, IP,
// port or suffix matches that allow repository authors to pick a destination.
func gitHostname(host string) (string, error) {
	host = strings.ToLower(host)
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil || host != ascii || len(host) > 253 || !strings.Contains(host, ".") ||
		strings.HasSuffix(host, ".") || strings.Contains(host, "..") || net.ParseIP(host) != nil ||
		strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return "", fmt.Errorf("%w: Git 服务器须为完整的 ASCII 域名", ErrInvalidInput)
	}
	tld := host[strings.LastIndexByte(host, '.')+1:]
	if _, err := strconv.ParseUint(tld, 0, 64); err == nil {
		return "", fmt.Errorf("%w: 不接受数字主机名", ErrInvalidInput)
	}
	return host, nil
}

func (p repositoryPolicy) repositoryURL(raw string) (string, error) {
	value, err := ValidateRepoURL(raw)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(value)
	if err != nil {
		return "", err
	}
	if u.Scheme == "http" {
		if !p.allowLocal {
			return "", fmt.Errorf("%w: 回环 HTTP 仓库仅用于开发环境", ErrInvalidInput)
		}
		return value, nil
	}
	if !p.hosts[u.Hostname()] {
		return "", fmt.Errorf("%w: 未授权的 Git 服务器 %s", ErrInvalidInput, u.Hostname())
	}
	return value, nil
}

// ValidateRepoURL validates syntax. The service separately authorizes the
// origin for this deployment before ever issuing a Git request.
func ValidateRepoURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 || !utf8.ValidString(raw) || strings.IndexFunc(raw, unicode.IsControl) >= 0 || strings.ContainsAny(raw, "?#\\") {
		return "", fmt.Errorf("%w: 仓库地址不能包含控制字符、查询参数或片段", ErrInvalidInput)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.HasSuffix(u.Host, ":") {
		return "", fmt.Errorf("%w: 请输入不包含凭据的完整仓库地址", ErrInvalidInput)
	}
	if strings.IndexFunc(u.Path, unicode.IsControl) >= 0 || strings.Contains(u.Path, "\\") ||
		(u.Path != "" && strings.TrimSuffix(u.Path, "/") != strings.TrimSuffix(path.Clean(u.Path), "/")) {
		return "", fmt.Errorf("%w: 仓库路径无效", ErrInvalidInput)
	}
	u.Host = strings.ToLower(u.Host)
	switch u.Scheme {
	case "https":
		if _, err := gitHostname(u.Hostname()); err != nil {
			return "", err
		}
		if u.Port() != "" && u.Port() != "443" {
			return "", fmt.Errorf("%w: HTTPS 仓库只能使用 443 端口", ErrInvalidInput)
		}
		if u.Path == "" || u.Path == "/" {
			return "", fmt.Errorf("%w: 缺少仓库路径", ErrInvalidInput)
		}
	case "http":
		ip := net.ParseIP(u.Hostname())
		if u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return "", fmt.Errorf("%w: 仅开发环境允许回环 HTTP 地址", ErrInvalidInput)
		}
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return "", fmt.Errorf("%w: 回环测试仓库必须指定有效端口", ErrInvalidInput)
		}
	default:
		return "", fmt.Errorf("%w: 仅支持 HTTPS 或开发环境中的回环 HTTP 仓库", ErrInvalidInput)
	}
	return u.String(), nil
}
