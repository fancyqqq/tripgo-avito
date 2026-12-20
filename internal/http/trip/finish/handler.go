package finish

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/fancyqqq/tripgo-avito/internal/http/response"
)

type Handler struct {
	uc      useCase
	logger  *slog.Logger
	timeout time.Duration
}

func New(uc useCase, logger *slog.Logger, writeTimeout time.Duration) *Handler {
	responseReserve := min(writeTimeout/10, 100*time.Millisecond)
	return &Handler{uc: uc, logger: logger, timeout: writeTimeout - responseReserve}
}

func (h *Handler) Handle(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()
	t, err := h.uc.Execute(ctx, id)
	if err != nil {
		response.Error(w, r, h.logger, err)
		return
	}

	response.JSON(w, http.StatusOK, toResponse(t))
}
