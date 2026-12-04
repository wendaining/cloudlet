package staticdeploy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/wendaining/cloudlet/internal/database"
	"gorm.io/gorm"
)

// CleanExpiredVersions removes published-site version directories older than
// before once their database routes no longer reference them. Successful
// removals are finalized individually and interrupted work can be retried.
func CleanExpiredVersions(ctx context.Context, store *database.Store, directory string, before time.Time) (count int, err error) {
	if store == nil || !filepath.IsAbs(directory) || before.IsZero() || before.After(time.Now()) {
		return 0, fmt.Errorf("static site cleanup requires an absolute storage path and a cutoff at or before now: %w", fs.ErrInvalid)
	}
	storage, err := os.OpenRoot(directory)
	if err != nil {
		return 0, fmt.Errorf("open static site storage %q: %w", directory, err)
	}
	defer func() { err = errors.Join(err, storage.Close()) }()
	if err := checkVersionDirectory(storage, "versions"); err != nil {
		return 0, fmt.Errorf("verify static site versions under %q: %w", directory, err)
	}
	versions, err := storage.OpenRoot("versions")
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, versions.Close()) }()
	parent, err := versions.Open(".")
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, parent.Close()) }()
	check := func(version database.StaticSiteVersion) error {
		if err := checkVersionPath(versions, version.Directory); err != nil {
			return err
		}
		index, err := versions.Lstat(filepath.Join(version.Directory, "index.html"))
		if err != nil {
			return err
		}
		if !index.Mode().IsRegular() {
			return fmt.Errorf("invalid index.html in %q: %w", version.Directory, fs.ErrInvalid)
		}
		return nil
	}
	remove := func(version database.StaticSiteVersion) error {
		if err := checkVersionPath(versions, version.Directory); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := versions.RemoveAll(version.Directory); err != nil {
			return fmt.Errorf("remove static site directory %q: %w", version.Directory, err)
		}
		return parent.Sync()
	}
	for {
		version, err := store.PrepareStaticSiteCleanup(ctx, before, check)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return count, nil
		}
		if err != nil {
			return count, err
		}
		removed, err := store.FinishStaticSiteCleanup(ctx, version.ID, remove)
		if err != nil {
			return count, err
		}
		if removed {
			count++
		}
	}
}

func checkVersionPath(root *os.Root, name string) error {
	if !versionDirectory.MatchString(name) {
		return fmt.Errorf("invalid static site directory %q: %w", name, fs.ErrInvalid)
	}
	return checkVersionDirectory(root, name)
}

func checkVersionDirectory(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("static site path %q is not a directory: %w", name, fs.ErrInvalid)
	}
	return nil
}
