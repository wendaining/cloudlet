package staticdeploy

import (
	"context"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/sitehttp"
)

// Publish activates a ready version at the site's first public hostname.
func (s *Service) Publish(ctx context.Context, publisher *routes.Publisher, projectID, name string, versionID uuid.UUID, hostname string) (database.StaticSiteVersion, string, error) {
	host, err := sitehttp.PublicationHostname(hostname)
	if err != nil {
		return database.StaticSiteVersion{}, "", err
	}
	version, err := s.Version(ctx, projectID, name, versionID)
	if err != nil {
		return database.StaticSiteVersion{}, "", err
	}
	if err := publisher.ActivateStaticSite(ctx, projectID, version, host); err != nil {
		return database.StaticSiteVersion{}, "", err
	}
	return version, host, nil
}

// SwitchVersion activates a ready version on the site's existing public route.
func (s *Service) SwitchVersion(ctx context.Context, publisher *routes.Publisher, projectID, name string, versionID uuid.UUID, request database.StaticSiteSwitch) (database.StaticSitePublication, error) {
	version, err := s.Version(ctx, projectID, name, versionID)
	if err != nil {
		return database.StaticSitePublication{}, err
	}
	return publisher.SwitchStaticSite(ctx, projectID, version, request)
}

// UpdateDomain adds or removes one canonical hostname from an existing site.
func (s *Service) UpdateDomain(ctx context.Context, publisher *routes.Publisher, projectID, name, hostname string, attach bool) (database.StaticSiteDomain, error) {
	if !validName(name) {
		return database.StaticSiteDomain{}, ErrInvalidSiteName
	}
	host, err := sitehttp.PublicationHostname(hostname)
	if err != nil {
		return database.StaticSiteDomain{}, err
	}
	return publisher.UpdateStaticSiteDomain(ctx, projectID, name, host, attach)
}

// Unpublish removes the public routes of a site while retaining its versions.
func (s *Service) Unpublish(ctx context.Context, publisher *routes.Publisher, projectID, name string) error {
	if !validName(name) {
		return ErrInvalidSiteName
	}
	return publisher.UnpublishStaticSite(ctx, projectID, name)
}
