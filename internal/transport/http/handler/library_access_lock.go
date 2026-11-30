package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type libraryAccessLockURI struct {
	LibraryID uint64 `uri:"libraryId" binding:"required"`
}

type libraryAccessChallengeRequest struct {
	Action    string `json:"action" binding:"required"`
	PublicKey []byte `json:"publicKey"`
}

type libraryAccessChallengeResponse struct {
	ChallengeID string `json:"challengeId"`
	Challenge   []byte `json:"challenge"`
}

type libraryAccessVerifyRequest struct {
	ChallengeID string `json:"challengeId" binding:"required"`
	Signature   []byte `json:"signature" binding:"required"`
}

func (h *LibraryHandler) bindAccessLockLibrary(ctx *gin.Context) (uint64, bool) {
	ctx.Header("Cache-Control", "private, no-store")
	var uri libraryAccessLockURI
	if !BindURI(ctx, &uri) {
		return 0, false
	}
	if h.libraryUseCase == nil {
		InternalError(ctx, "library service not configured")
		return 0, false
	}
	return uri.LibraryID, true
}

// AccessLockStatus returns the owner's lock setting and current grant status.
func (h *LibraryHandler) AccessLockStatus(ctx *gin.Context) {
	id, ok := h.bindAccessLockLibrary(ctx)
	if !ok {
		return
	}
	result, err := h.libraryUseCase.LibraryAccessStatus(ctx.Request.Context(), actorFromContext(ctx), id)
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, result)
}

// AccessLockChallenge starts a new device authentication challenge.
func (h *LibraryHandler) AccessLockChallenge(ctx *gin.Context) {
	id, ok := h.bindAccessLockLibrary(ctx)
	if !ok {
		return
	}
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 4096)
	var req libraryAccessChallengeRequest
	if !BindJSON(ctx, &req) {
		return
	}
	challengeID, challenge, err := h.libraryUseCase.CreateLibraryAccessChallenge(
		ctx.Request.Context(), actorFromContext(ctx), id, req.Action, req.PublicKey,
	)
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, libraryAccessChallengeResponse{ChallengeID: challengeID, Challenge: challenge})
}

// AccessLockVerify verifies a device signature and performs the challenge's action.
func (h *LibraryHandler) AccessLockVerify(ctx *gin.Context) {
	id, ok := h.bindAccessLockLibrary(ctx)
	if !ok {
		return
	}
	dryRun, ok := QueryBool(ctx, false, "dryRun", "dry_run")
	if !ok {
		return
	}
	MarkDryRunHeader(ctx, dryRun)
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 4096)
	var req libraryAccessVerifyRequest
	if !BindJSON(ctx, &req) {
		return
	}
	result, err := h.libraryUseCase.VerifyLibraryAccessChallenge(
		ctx.Request.Context(), actorFromContext(ctx), id, req.ChallengeID, req.Signature, dryRun,
	)
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	SuccessWithDryRun(ctx, dryRun, result)
}

// AccessLockRenew extends this desktop's grant.
func (h *LibraryHandler) AccessLockRenew(ctx *gin.Context) {
	id, ok := h.bindAccessLockLibrary(ctx)
	if !ok {
		return
	}
	result, err := h.libraryUseCase.RenewLibraryAccess(ctx.Request.Context(), actorFromContext(ctx), id)
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, result)
}

// AccessLockRevoke relocks access for the specified grant.
func (h *LibraryHandler) AccessLockRevoke(ctx *gin.Context) {
	id, ok := h.bindAccessLockLibrary(ctx)
	if !ok {
		return
	}
	if err := h.libraryUseCase.RevokeLibraryAccess(ctx.Request.Context(), actorFromContext(ctx), id); err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	SuccessNoData(ctx)
}
