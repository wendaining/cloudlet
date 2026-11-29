package controlplane

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"gorm.io/gorm"
)

func decodeBindingRotation(reader io.Reader) (apigen.BindingCredentialRotation, error) {
	var input apigen.BindingCredentialRotation
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return input, err
	}
	var trailing json.RawMessage
	if !errors.Is(decoder.Decode(&trailing), io.EOF) {
		return input, errors.New("unexpected trailing credential rotation data")
	}
	if input.ExpectedSecretVersionId == uuid.Nil || input.SecretVersionId == uuid.Nil {
		return input, errors.New("expected and replacement credential version IDs are required")
	}
	return input, nil
}

func (h *handler) bindingRotationRequest(c *gin.Context, projectID string) (string, apigen.BindingCredentialRotation, bool) {
	_, projectID, member, ok := h.projectAccess(c, projectID)
	if !ok {
		return "", apigen.BindingCredentialRotation{}, false
	}
	if member.Role != "owner" {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者可以切换绑定凭据版本"})
		return "", apigen.BindingCredentialRotation{}, false
	}
	input, err := decodeBindingRotation(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	if err != nil {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "凭据版本切换请求格式无效"})
		return "", input, false
	}
	if len(h.config.SecretKey) == 0 {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "项目凭据存储未配置"})
		return "", input, false
	}
	return projectID, input, true
}

func (h *handler) bindingRotationSecret(c *gin.Context, projectID string, version uuid.UUID) (string, bool) {
	secret, err := h.store.ProjectSecretValue(c.Request.Context(), projectID, version.String(), h.config.SecretKey)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, apigen.Error{Message: "项目凭据版本不存在"})
	case err != nil:
		h.failure(c, err)
	default:
		return secret.Value, true
	}
	return "", false
}

func bindingRotationConflict(c *gin.Context) {
	c.JSON(http.StatusConflict, apigen.Error{Message: "绑定凭据版本已变化，请查询当前版本"})
}
