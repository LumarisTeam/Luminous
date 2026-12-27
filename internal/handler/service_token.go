package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"luminous/internal/model"
	"luminous/internal/repository"
	"luminous/internal/response"

	"github.com/gin-gonic/gin"
)

// The service token endpoints are write-only: no response or log contains a token.

func (h *AdminHandler) GetServiceToken(c *gin.Context) {
	code, ok := schoolCodeParam(c)
	if !ok {
		return
	}
	token, err := h.tokens.FindServiceToken(c.Request.Context(), code)
	if err != nil {
		serviceTokenError(c, code, err)
		return
	}
	response.Success(c, http.StatusOK, "success", token)
}

func (h *AdminHandler) SetServiceToken(c *gin.Context) {
	code, ok := schoolCodeParam(c)
	if !ok {
		return
	}
	if ct := c.ContentType(); !strings.HasPrefix(ct, "application/json") {
		response.Error(c, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return
	}
	var req model.SetServiceTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, http.StatusBadRequest, "invalid request body")
		return
	}
	if !model.IsValidServiceToken(req.Token) {
		response.Error(c, http.StatusBadRequest, "invalid token: must be 32-256 visible ASCII characters without spaces")
		return
	}
	token, err := h.tokens.SetServiceToken(c.Request.Context(), code, req.Token)
	if err != nil {
		serviceTokenError(c, code, err)
		return
	}
	slog.Info("service token updated", "request_id", c.GetString("request_id"), "code", code)
	response.Success(c, http.StatusOK, "service token updated", token)
}

func (h *AdminHandler) DeleteServiceToken(c *gin.Context) {
	code, ok := schoolCodeParam(c)
	if !ok {
		return
	}
	if err := h.tokens.DeleteServiceToken(c.Request.Context(), code); err != nil {
		serviceTokenError(c, code, err)
		return
	}
	slog.Info("service token deleted", "request_id", c.GetString("request_id"), "code", code)
	response.Success(c, http.StatusOK, "service token deleted", nil)
}

func schoolCodeParam(c *gin.Context) (string, bool) {
	code := c.Param("code")
	if !model.IsValidSchoolCode(code) {
		response.Error(c, http.StatusBadRequest, "invalid school code")
		return "", false
	}
	return code, true
}

func serviceTokenError(c *gin.Context, code string, err error) {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		response.Error(c, http.StatusNotFound, "school not found")
	case errors.Is(err, repository.ErrTokenNotFound):
		response.Error(c, http.StatusNotFound, "service token not configured")
	case errors.Is(err, repository.ErrTokenInUse):
		response.Error(c, http.StatusConflict, "token is used by another school")
	default:
		slog.Error("service token operation failed", "request_id", c.GetString("request_id"), "code", code, "error", err)
		response.Error(c, http.StatusInternalServerError, "service token operation failed")
	}
}
