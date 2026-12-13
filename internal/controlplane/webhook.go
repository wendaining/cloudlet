package controlplane

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/webhook"
	"gorm.io/gorm"
)

func (h *handler) webhookOwner(c *gin.Context, projectID string) (string, bool) {
	_, id, member, ok := h.projectAccess(c, projectID)
	if !ok {
		return "", false
	}
	if member.Role != "owner" {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者可以管理 Webhook"})
		return "", false
	}
	return id, true
}

func (h *handler) SetProjectWebhook(c *gin.Context, projectID string) {
	id, ok := h.webhookOwner(c, projectID)
	if !ok {
		return
	}
	var body apigen.SetProjectWebhookJSONBody
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&body) != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) || !webhook.Allowed(body.Endpoint, h.config.WebhookEndpoints) {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "请提供允许访问的 HTTPS Webhook 地址"})
		return
	}
	if len(h.config.SecretKey) != 32 {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "平台签名密钥未配置"})
		return
	}
	var subscription string
	err := h.store.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DELETE FROM webhook_subscriptions WHERE project_id=? AND endpoint<>?", id, body.Endpoint).Error; err != nil {
			return err
		}
		return tx.Raw(`INSERT INTO webhook_subscriptions(project_id,endpoint) VALUES(?,?)
 ON CONFLICT(project_id) DO UPDATE SET endpoint=excluded.endpoint WHERE webhook_subscriptions.endpoint=excluded.endpoint RETURNING id`, id, body.Endpoint).Row().Scan(&subscription)
	})
	if err != nil {
		h.failure(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"key": webhook.Key(h.config.SecretKey, subscription)})
}

func (h *handler) DeleteProjectWebhook(c *gin.Context, projectID string) {
	id, ok := h.webhookOwner(c, projectID)
	if !ok {
		return
	}
	if err := h.store.DB.WithContext(c.Request.Context()).Exec("DELETE FROM webhook_subscriptions WHERE project_id=?", id).Error; err != nil {
		h.failure(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handler) ListWebhookEvents(c *gin.Context, projectID string) {
	_, id, _, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	var events []byte
	err := h.store.SQL.QueryRowContext(c.Request.Context(), `SELECT COALESCE(json_agg(history),'[]') FROM (
 SELECT e.id,s.project_id,e.kind,e.resource,e.summary,e.created_at,e.attempts,e.next_attempt
 FROM webhook_events e JOIN webhook_subscriptions s ON e.subscription_id=s.id
 WHERE s.project_id=$1 ORDER BY e.created_at DESC LIMIT 100) history`, id).Scan(&events)
	if err != nil {
		h.failure(c, err)
		return
	}
	c.Data(http.StatusOK, "application/json", events)
}
