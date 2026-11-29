package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// MaxStaticSiteDomains includes the primary domain.
const MaxStaticSiteDomains = 16

var ErrStaticSiteDomainLimit = errors.New("static site domain limit reached")
var ErrStaticSiteLastDomain = errors.New("a published site must retain one domain")

type StaticSiteDomain struct {
	Host              string
	StaticSitePrimary bool
}

func (s *Store) StaticSiteDomains(ctx context.Context, projectID, name string) ([]StaticSiteDomain, error) {
	var site StaticSite
	if err := s.DB.WithContext(ctx).Select("id").Where("project_id = ? AND name = ?", projectID, name).Take(&site).Error; err != nil {
		return nil, fmt.Errorf("find site %q in project %s: %w", name, projectID, err)
	}
	items := make([]StaticSiteDomain, 0)
	err := s.DB.WithContext(ctx).Model(&ProjectRoute{}).
		Select("host, static_site_primary").
		Where("project_id = ? AND resource = ? AND static_site_version_id IS NOT NULL", projectID, site.ID.String()).
		Order("static_site_primary DESC, host").Find(&items).Error
	if err != nil {
		return nil, fmt.Errorf("list domains of site %q in project %s: %w", name, projectID, err)
	}
	return items, nil
}

// UpdateStaticSiteDomain changes one host in the same snapshot as the active
// publication. The primary domain defines the publication's displayed hostname.
func (s *Store) UpdateStaticSiteDomain(ctx context.Context, projectID, name, hostname string, attach bool) (StaticSiteDomain, int64, error) {
	var snapshot int64
	domain := StaticSiteDomain{Host: hostname}
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw("SELECT version FROM route_snapshot WHERE id = 1 FOR UPDATE").Row().Scan(&snapshot); err != nil {
			return fmt.Errorf("lock static site route snapshot: %w", err)
		}
		var site StaticSite
		if err := tx.Select("id").Where("project_id = ? AND name = ?", projectID, name).Take(&site).Error; err != nil {
			return fmt.Errorf("find site: %w", err)
		}
		var active ProjectRoute
		if err := tx.Where("project_id = ? AND resource = ? AND static_site_primary", projectID, site.ID.String()).Take(&active).Error; err != nil {
			if !attach && errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return fmt.Errorf("find primary site domain: %w", err)
		}
		var target ProjectRoute
		err := tx.Where("project_id = ? AND resource = ? AND host = ? AND static_site_version_id IS NOT NULL",
			projectID, site.ID.String(), hostname).Take(&target).Error
		switch {
		case err != nil && !errors.Is(err, gorm.ErrRecordNotFound):
			return fmt.Errorf("find domain %q: %w", hostname, err)
		case attach && err == nil:
			domain.StaticSitePrimary = target.StaticSitePrimary
			return nil
		case !attach && errors.Is(err, gorm.ErrRecordNotFound):
			return nil
		}
		if attach {
			var count int64
			if err := tx.Model(&ProjectRoute{}).Where("project_id = ? AND resource = ? AND static_site_version_id IS NOT NULL", projectID, site.ID.String()).Count(&count).Error; err != nil {
				return fmt.Errorf("count static site domains: %w", err)
			}
			if count >= MaxStaticSiteDomains {
				return ErrStaticSiteDomainLimit
			}
			if err := createStaticSiteRoute(tx, projectID, site.ID.String(), *active.StaticSiteVersionID, hostname, false); err != nil {
				return err
			}
		} else if err := removeStaticSiteDomain(tx, active, target); err != nil {
			return err
		}
		if err := tx.Raw("UPDATE route_snapshot SET version = version + 1 WHERE id = 1 RETURNING version").Row().Scan(&snapshot); err != nil {
			return fmt.Errorf("advance static site route snapshot: %w", err)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return StaticSiteDomain{}, 0, fmt.Errorf("update domain %q of site %q in project %s: %w", hostname, name, projectID, err)
	}
	return domain, snapshot, nil
}

func removeStaticSiteDomain(tx *gorm.DB, active, target ProjectRoute) error {
	var replacement ProjectRoute
	if target.StaticSitePrimary {
		err := tx.Where("project_id = ? AND resource = ? AND static_site_version_id IS NOT NULL AND id <> ?",
			active.ProjectID, active.Resource, target.ID).Order("host ASC").Take(&replacement).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrStaticSiteLastDomain
		}
		if err != nil {
			return fmt.Errorf("find replacement primary domain: %w", err)
		}
	}
	if err := tx.Delete(&target).Error; err != nil {
		return fmt.Errorf("remove static site route: %w", err)
	}
	if target.StaticSitePrimary {
		if err := tx.Exec(`UPDATE project_routes SET static_site_primary = TRUE,
			updated_at = GREATEST(clock_timestamp(), CAST(? AS timestamptz) + INTERVAL '1 microsecond')
			WHERE id = ?`, active.UpdatedAt, replacement.ID).Error; err != nil {
			return fmt.Errorf("promote replacement primary domain: %w", err)
		}
	}
	return nil
}
