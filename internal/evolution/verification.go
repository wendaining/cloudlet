package evolution

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
	"github.com/wendaining/cloudlet/internal/containers"
)

const (
	workspacePath  = "/workspace"
	goVerifier     = "golang@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34"
	nodeVerifier   = "node@sha256:01d566e8d94d8c619591d78652babfccd3c6992a3dffa9ed5ab39e11cf6c70e9"
	rustVerifier   = "rust@sha256:e8e9a26557403bec5a37ba8b0c3f57ec0992f984ade7dee820071ab418a86b85"
	maxSourceBytes = 64 << 20
	maxSourceFiles = 32000
)

var verificationImages = map[string]string{
	"node": nodeVerifier, "npm": nodeVerifier, "npx": nodeVerifier, "yarn": nodeVerifier,
	"go": goVerifier, "git": goVerifier, "make": goVerifier, "python3": goVerifier,
	"cargo": rustVerifier,
}

type VerifyExecutionResult struct {
	Status     string
	ExitCode   int
	DurationMS int64
	Output     string
	Truncated  bool
}

func verificationOptions(argv []string, seconds int) ([]string, time.Duration, error) {
	command, err := validateCommand(argv)
	if err != nil {
		return nil, 0, err
	}
	if seconds == 0 {
		seconds = 60
	}
	if seconds < 5 || seconds > 120 {
		return nil, 0, fmt.Errorf("%w: 超时时间必须在 5 到 120 秒之间", ErrInvalidInput)
	}
	return command, time.Duration(seconds) * time.Second, nil
}

// Container files are sent through the Engine API. They never require a host
// bind mount or a path shared between the management service and the daemon.
func snapshot(ctx context.Context, worktree string, out io.Writer) error {
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return err
	}
	defer root.Close()
	archive := tar.NewWriter(out)
	var total int64
	var count int
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if strings.EqualFold(path.Base(name), ".git") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() && !info.IsDir() {
			return fmt.Errorf("%w: 验证只接受普通文件和目录，无法读取 %q", ErrInvalidInput, name)
		}
		count++
		if count > maxSourceFiles || info.Size() > maxSourceBytes-total {
			return fmt.Errorf("%w: 验证源码上限为 %d 个条目和 64 MiB", ErrInvalidInput, maxSourceFiles)
		}
		header := &tar.Header{Name: name, Mode: 0444, Typeflag: tar.TypeReg, Size: info.Size()}
		if info.IsDir() {
			header.Typeflag = tar.TypeDir
			header.Size = 0
		}
		if info.IsDir() || info.Mode()&0111 != 0 {
			header.Mode = 0555
		}
		if err := archive.WriteHeader(header); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		total += info.Size()
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		actual, err := file.Stat()
		if err != nil {
			return err
		}
		if !os.SameFile(actual, info) || !actual.Mode().IsRegular() {
			return fmt.Errorf("%w: 生成快照期间文件已变更 %q", ErrInvalidInput, name)
		}
		_, err = io.CopyN(archive, file, info.Size())
		return err
	})
	if err != nil {
		return err
	}
	return archive.Close()
}

// A stopped staging container owns the writable volume attachment only during
// upload. The process that executes untrusted code sees the volume read-only.
func stageSnapshot(ctx context.Context, docker *client.Client, image, volume string, src io.Reader) (err error) {
	staged, err := docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:     &container.Config{Image: image, Cmd: []string{"/bin/false"}, Labels: map[string]string{"io.cloudlet.evolution": volume}},
		HostConfig: &container.HostConfig{NetworkMode: "none", Mounts: []mount.Mount{sourceMount(volume, false)}},
	})
	if err != nil {
		return fmt.Errorf("创建上传容器: %w", err)
	}
	defer func() { err = errors.Join(err, removeContainer(ctx, docker, staged.ID)) }()
	// The caller owns the scratch file. The HTTP transport closes the request body.
	if _, err := docker.CopyToContainer(ctx, staged.ID, client.CopyToContainerOptions{DestinationPath: workspacePath, Content: io.NopCloser(src)}); err != nil {
		return fmt.Errorf("写入验证源码: %w", err)
	}
	return nil
}

func sourceMount(volume string, readOnly bool) mount.Mount {
	return mount.Mount{Type: mount.TypeVolume, Source: volume, Target: workspacePath, ReadOnly: readOnly, VolumeOptions: &mount.VolumeOptions{NoCopy: true}}
}

func removeContainer(ctx context.Context, docker *client.Client, id string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	_, err := docker.ContainerRemove(cleanup, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	if err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("移除验证容器 %s: %w", id, err)
	}
	return nil
}

func removeVolume(ctx context.Context, docker *client.Client, name string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	_, err := docker.VolumeRemove(cleanup, name, client.VolumeRemoveOptions{})
	if err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("移除临时源码卷 %s: %w", name, err)
	}
	return nil
}

func verifierConfig(image, volume string, argv []string) client.ContainerCreateOptions {
	return client.ContainerCreateOptions{
		Config: &container.Config{
			Image: image, User: "65534:65534", WorkingDir: workspacePath,
			Entrypoint: []string{argv[0]}, Cmd: argv[1:],
			Env:    []string{"HOME=/tmp", "TMPDIR=/tmp", "GOCACHE=/tmp/go-build", "GOPATH=/tmp/go", "GOPROXY=off", "GOTOOLCHAIN=local", "GOMAXPROCS=2", "NPM_CONFIG_OFFLINE=true", "CARGO_NET_OFFLINE=true"},
			Labels: map[string]string{"io.cloudlet.evolution": volume},
		},
		HostConfig: &container.HostConfig{
			ReadonlyRootfs: true, NetworkMode: "none", CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges"},
			Mounts: []mount.Mount{sourceMount(volume, true)},
			Tmpfs:  map[string]string{"/tmp": "rw,nosuid,nodev,exec,mode=1777,size=256m"},
			Resources: container.Resources{
				NanoCPUs: 1_000_000_000, Memory: 512 << 20, MemorySwap: 512 << 20, PidsLimit: new(int64(128)),
				Ulimits: []*container.Ulimit{{Name: "nofile", Soft: 1024, Hard: 1024}},
			},
			LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "1m", "max-file": "2"}},
		},
	}
}

func RunVerification(ctx context.Context, worktreeDir, tmpRoot string, argv []string, timeoutSeconds int) (res VerifyExecutionResult, err error) {
	command, limit, err := verificationOptions(argv, timeoutSeconds)
	if err != nil {
		return res, err
	}
	if err := os.MkdirAll(tmpRoot, 0700); err != nil {
		return res, fmt.Errorf("准备验证目录: %w", err)
	}
	src, err := os.CreateTemp(tmpRoot, "source-*.tar")
	if err != nil {
		return res, fmt.Errorf("创建源码快照: %w", err)
	}
	defer func() { err = errors.Join(err, src.Close(), os.Remove(src.Name())) }()
	if err := snapshot(ctx, worktreeDir, src); err != nil {
		return res, fmt.Errorf("生成源码快照: %w", err)
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return res, err
	}

	docker, err := client.New(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return res, fmt.Errorf("%w: %w", ErrVerifierUnavailable, err)
	}
	defer func() { err = errors.Join(err, docker.Close()) }()
	prepare, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	engine, err := containers.New(prepare, docker)
	if err != nil {
		return res, fmt.Errorf("%w: %w", ErrVerifierUnavailable, err)
	}
	image, err := engine.PrepareImage(prepare, verificationImages[command[0]])
	if err != nil {
		return res, fmt.Errorf("%w: %w", ErrVerifierUnavailable, err)
	}
	volume := "cloudlet-evolution-" + uuid.NewString()
	if _, err := docker.VolumeCreate(prepare, client.VolumeCreateOptions{Name: volume, Labels: map[string]string{"io.cloudlet.evolution": volume}}); err != nil {
		return res, fmt.Errorf("创建验证目录卷: %w", err)
	}
	defer func() { err = errors.Join(err, removeVolume(ctx, docker, volume)) }()
	if err := stageSnapshot(prepare, docker, image.Reference, volume, src); err != nil {
		return res, err
	}
	created, err := docker.ContainerCreate(prepare, verifierConfig(image.Reference, volume, command))
	if err != nil {
		return res, fmt.Errorf("创建验证容器: %w", err)
	}
	defer func() { err = errors.Join(err, removeContainer(ctx, docker, created.ID)) }()

	runCtx, stop := context.WithTimeout(ctx, limit)
	defer stop()
	started := time.Now()
	if _, err := docker.ContainerStart(runCtx, created.ID, client.ContainerStartOptions{}); err != nil {
		return res, fmt.Errorf("启动验证容器: %w", err)
	}
	wait := docker.ContainerWait(runCtx, created.ID, client.ContainerWaitOptions{})
	select {
	case exit := <-wait.Result:
		if exit.Error != nil {
			return res, fmt.Errorf("容器执行失败: %s", exit.Error.Message)
		}
		res.Status = VerificationPassed
		res.ExitCode = int(exit.StatusCode)
		if res.ExitCode != 0 {
			res.Status = VerificationFailed
		}
	case err := <-wait.Error:
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			return res, fmt.Errorf("等候验证容器: %w", err)
		}
		res.Status = VerificationTimedOut
		res.ExitCode = -1
		if _, err := docker.ContainerKill(ctx, created.ID, client.ContainerKillOptions{}); err != nil && !cerrdefs.IsConflict(err) {
			return res, fmt.Errorf("终止超时验证容器: %w", err)
		}
	}
	res.DurationMS = time.Since(started).Milliseconds()
	logCtx, end := context.WithTimeout(ctx, 10*time.Second)
	defer end()
	logs, err := docker.ContainerLogs(logCtx, created.ID, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return res, fmt.Errorf("读取验证输出: %w", err)
	}
	defer func() { err = errors.Join(err, logs.Close()) }()
	out := cappedOutput{limit: maxVerifyBytes}
	if _, err := stdcopy.StdCopy(&out, &out, logs); err != nil {
		return res, fmt.Errorf("解码验证输出: %w", err)
	}
	res.Output, res.Truncated = out.text()
	return res, nil
}
