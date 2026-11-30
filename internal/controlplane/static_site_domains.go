package controlplane

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/staticdeploy"
	"gorm.io/gorm"
)

func (h *handler) ListStaticSiteDomains(c *gin.Context, projectID, siteName string) {
	_, projectID, _, ok := h.projectAccess(c, projectID)
	if !ok || !h.staticSiteActivationAvailable(c) {
		return
	}
	port, ok := h.staticSiteGatewayPort(c)
	if !ok {
		return
	}
	domains, err := h.store.StaticSiteDomains(c.Request.Context(), projectID, siteName)
	if !h.siteDomainResult(c, err) {
		return
	}
	items := make([]apigen.StaticSiteDomain, 0, len(domains))
	for _, domain := range domains {
		items = append(items, staticSiteDomainResponse(domain, port))
	}
	c.JSON(http.StatusOK, apigen.StaticSiteDomainList{Items: items})
}

func (h *handler) AddStaticSiteDomain(c *gin.Context, projectID, siteName string) {
	projectID, ok := h.siteDomainOwner(c, projectID)
	if !ok {
		return
	}
	hostname, err := decodeStaticSiteHostname(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	if err != nil {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "站点域名请求格式无效"})
		return
	}
	port, ok := h.staticSiteGatewayPort(c)
	if !ok {
		return
	}
	domain, err := h.sites.UpdateDomain(c.Request.Context(), h.siteRoutes, projectID, siteName, hostname, true)
	if h.siteDomainResult(c, err) {
		c.JSON(http.StatusOK, staticSiteDomainResponse(domain, port))
	}
}

func (h *handler) RemoveStaticSiteDomain(c *gin.Context, projectID, siteName, hostname string) {
	projectID, ok := h.siteDomainOwner(c, projectID)
	if !ok {
		return
	}
	_, err := h.sites.UpdateDomain(c.Request.Context(), h.siteRoutes, projectID, siteName, hostname, false)
	if h.siteDomainResult(c, err) {
		c.Status(http.StatusNoContent)
	}
}

func (h *handler) siteDomainOwner(c *gin.Context, projectID string) (string, bool) {
	_, projectID, member, ok := h.projectAccess(c, projectID)
	if !ok {
		return "", false
	}
	if member.Role != "owner" {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者可以修改站点域名"})
		return "", false
	}
	return projectID, h.staticSiteActivationAvailable(c)
}

func (h *handler) siteDomainResult(c *gin.Context, err error) bool {
	var syncErr *routes.SyncError
	switch {
	case err == nil:
		return true
	case errors.As(err, &syncErr):
		h.logger.ErrorContext(c.Request.Context(), "apply static site domain changes", "error", err)
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "站点路由尚未同步，请重试同一请求"})
	case errors.Is(err, database.ErrStaticSiteDomainLimit):
		c.JSON(http.StatusConflict, apigen.Error{Message: fmt.Sprintf("每个站点最多可绑定 %d 个域名", database.MaxStaticSiteDomains)})
	case errors.Is(err, database.ErrStaticSiteLastDomain):
		c.JSON(http.StatusConflict, apigen.Error{Message: "已发布站点必须保留至少一个域名"})
	case errors.Is(err, database.ErrRouteConflict):
		c.JSON(http.StatusConflict, apigen.Error{Message: "域名已被路由占用"})
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, staticdeploy.ErrInvalidSiteName):
		c.JSON(http.StatusNotFound, apigen.Error{Message: "站点不存在或尚未发布"})
	case errors.Is(err, fs.ErrInvalid):
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "域名格式无效"})
	default:
		h.failure(c, err)
	}
	return false
}

func staticSiteDomainResponse(domain database.StaticSiteDomain, port string) apigen.StaticSiteDomain {
	return apigen.StaticSiteDomain{Hostname: domain.Host, Url: staticSiteGatewayURL(domain.Host, port), Primary: domain.StaticSitePrimary}
}
