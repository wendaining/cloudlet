package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PrepareStaticSiteCleanup keeps the version's unique directory reservation
// until its files are gone. A committed pending version cannot be published.
func (s *Store) PrepareStaticSiteCleanup(ctx context.Context, before time.Time, check func(StaticSiteVersion) error) (StaticSiteVersion, error) {
	var version StaticSiteVersion
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var snapshot int64
		if err := tx.Raw("SELECT version FROM route_snapshot WHERE id = 1 FOR UPDATE").Row().Scan(&snapshot); err != nil {
			return fmt.Errorf("lock static site route snapshot: %w", err)
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("NOT EXISTS (SELECT 1 FROM work_resources r WHERE r.kind = 'file' AND r.reference = static_site_versions.id::text AND r.state = 'attached')").
			Where("(cleanup_pending OR created_at < ?) AND NOT EXISTS (SELECT 1 FROM project_routes WHERE static_site_version_id = static_site_versions.id)", before).
			Order("cleanup_pending DESC, created_at, id").Take(&version).Error; err != nil {
			return err
		}
		if version.CleanupPending {
			return nil
		}
		if err := check(version); err != nil {
			return err
		}
		return tx.Model(&version).Update("cleanup_pending", true).Error
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return StaticSiteVersion{}, fmt.Errorf("prepare static site cleanup for version %s: %w", version.ID, err)
	}
	return version, err
}

// FinishStaticSiteCleanup serializes concurrent cleaners on the version row.
// A filesystem failure or interrupted commit leaves the pending version for retry.
func (s *Store) FinishStaticSiteCleanup(ctx context.Context, id uuid.UUID, remove func(StaticSiteVersion) error) (bool, error) {
	removed := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var version StaticSiteVersion
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&version, "id = ? AND cleanup_pending", id).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var referenced bool
		if err := tx.Raw("SELECT EXISTS (SELECT 1 FROM project_routes WHERE static_site_version_id = ?)", id).Row().Scan(&referenced); err != nil {
			return err
		}
		if referenced {
			return errors.New("pending static site version is referenced by a route")
		}
		if err := remove(version); err != nil {
			return err
		}
		if err := tx.Delete(&version).Error; err != nil {
			return err
		}
		removed = true
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, fmt.Errorf("finish static site cleanup for version %s: %w", id, err)
	}
	return removed, nil
}
