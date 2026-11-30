package staticdeploy

import (
	"context"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/routes"
)

var hostnameLabel = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// Publish activates a ready version at the site's first public hostname.
func (s *Service) Publish(ctx context.Context, publisher *routes.Publisher, projectID, name string, versionID uuid.UUID, hostname string) (database.StaticSiteVersion, string, error) {
	host, err := publicationHostname(hostname)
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
func (s *Service) SwitchVersion(ctx context.Context, publisher *routes.Publisher, projectID, name string, versionID uuid.UUID, expectedRevision time.Time) (database.StaticSitePublication, error) {
	version, err := s.Version(ctx, projectID, name, versionID)
	if err != nil {
		return database.StaticSitePublication{}, err
	}
	return publisher.SwitchStaticSite(ctx, projectID, version, expectedRevision)
}

// UpdateDomain adds or removes one canonical hostname from an existing site.
func (s *Service) UpdateDomain(ctx context.Context, publisher *routes.Publisher, projectID, name, hostname string, attach bool) (database.StaticSiteDomain, error) {
	if !validName(name) {
		return database.StaticSiteDomain{}, ErrInvalidSiteName
	}
	host, err := publicationHostname(hostname)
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

func publicationHostname(value string) (string, error) {
	if len(value) > 254 {
		return "", fmt.Errorf("static site hostname exceeds its size limit: %w", fs.ErrInvalid)
	}
	host := strings.TrimSuffix(value, ".")
	if len(host) > 253 {
		return "", fmt.Errorf("static site hostname exceeds its size limit: %w", fs.ErrInvalid)
	}
	for label := range strings.SplitSeq(host, ".") {
		if !hostnameLabel.MatchString(label) {
			return "", fmt.Errorf("invalid static site hostname %q: %w", value, fs.ErrInvalid)
		}
	}
	return strings.ToLower(host), nil
}
