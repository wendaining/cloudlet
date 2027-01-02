package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pelletier/go-toml/v2"
)

var modelName = regexp.MustCompile("^[a-zA-Z0-9_./:-]{1,180}$")

func localModel() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if err != nil {
		return "", fmt.Errorf("读取本机模型配置: %w", err)
	}
	var provider struct {
		Model string `toml:"model"`
		ID    string `toml:"model_provider"`
	}
	if err := toml.Unmarshal(data, &provider); err != nil {
		return "", fmt.Errorf("解析本机模型配置: %w", err)
	}
	if provider.ID != "magpie" || !modelName.MatchString(provider.Model) {
		return "", errors.New("请先在本机为 Codex 配置 Magpie 模型")
	}
	return provider.Model, nil
}

func (p programs) sandboxCommand(ctx context.Context, args []string) (*exec.Cmd, error) {
	if len(args) == 0 || runtime.GOOS != "linux" || !strings.HasPrefix(p.container, "sha256:") || len(p.container) != 71 || strings.Contains(p.directory, ",") {
		return nil, errors.New("隔离执行需要 Linux、镜像 ID 和有效工作目录")
	}
	network := "none"
	var hosts []string
	writable := ",readonly"
	if args[0] == "codex" {
		model, err := localModel()
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(p.network, "cloudlet-agent-") {
			return nil, errors.New("未配置工作空间模型网络")
		}
		info, err := command(ctx, p.directory, []string{"docker", "network", "inspect", p.network, "--format", "{{.Internal}} {{index .Labels \"io.cloudlet.scope\"}}"}).Output()
		if err != nil {
			return nil, fmt.Errorf("核对模型网络 %s: %w", p.network, err)
		}
		if strings.TrimSpace(string(info)) != "true "+p.network {
			return nil, fmt.Errorf("拒绝使用未经授权的模型网络 %s", p.network)
		}
		peers, err := command(ctx, p.directory, []string{"docker", "network", "inspect", p.network, "--format", "{{json .Containers}}"}).Output()
		if err != nil {
			return nil, fmt.Errorf("读取模型代理地址: %w", err)
		}
		var containers map[string]struct{ Name, IPv4Address string }
		if err := json.Unmarshal(peers, &containers); err != nil {
			return nil, err
		}
		for _, peer := range containers {
			if peer.Name != "cloudlet-"+strings.TrimPrefix(p.network, "cloudlet-agent-")+"-model" {
				continue
			}
			addr, err := netip.ParsePrefix(peer.IPv4Address)
			if err != nil || !addr.Addr().IsPrivate() {
				return nil, errors.New("模型代理需要有效内网地址")
			}
			hosts = []string{"--add-host", "model:" + addr.Addr().String(), "--env", "CLOUDLET_MODEL=" + model}
		}
		if len(hosts) == 0 {
			return nil, errors.New("没有找到工作空间的专用模型代理")
		}
		network = p.network
		if p.sandbox == "workspace-write" {
			writable = ""
		}
	}
	name := "cloudlet-task-" + uuid.NewString()
	run := []string{"docker", "run", "--rm", "--interactive", "--name", name, "--runtime=runsc", "--network", network,
		"--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user", strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid()),
		"--cpus=2", "--memory=1536m", "--pids-limit=256", "--tmpfs", "/tmp:rw,nosuid,size=256m,mode=1777",
		"--env", "HOME=/tmp", "--env", "CODEX_HOME=/tmp/codex", "--env", "CLOUDLET_TASK_KEY=" + p.taskKey,
		"--workdir", "/workspace", "--mount", "type=bind,src=" + p.directory + ",dst=/workspace" + writable}
	run = append(run, hosts...)
	run = append(run, p.container)
	cmd := command(ctx, p.directory, append(run, args...))
	cancel := cmd.Cancel
	cmd.Cancel = func() error {
		stop, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		cleanup := command(stop, p.directory, []string{"docker", "rm", "-f", name})
		return errors.Join(cleanup.Run(), cancel())
	}
	return cmd, nil
}
