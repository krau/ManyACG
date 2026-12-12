package handlers

import (
	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/interface/rest/common"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/unvgo/ouid"
)

func HandleGetPictureObjects(ctx fiber.Ctx) error {
	pictureID := ctx.Params("id")
	if pictureID == "" {
		return common.NewError(fiber.StatusBadRequest, "picture id is required")
	}
	id, err := ouid.FromObjectIDHex(pictureID)
	if err != nil {
		return common.NewError(fiber.StatusBadRequest, "invalid picture id")
	}
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	picture, err := serv.GetPictureByID(ctx.RequestCtx(), id)
	if err != nil {
		if err == errs.ErrRecordNotFound {
			return common.NewError(fiber.StatusNotFound, "picture not found")
		}
		return err
	}
	sets, err := serv.GetPictureObjectSets(ctx.RequestCtx(), []ouid.OUID{id}, true)
	if err != nil {
		return err
	}
	return ctx.JSON(common.NewSuccess(
		pictureAnnotationsResponse(picture, sets[id], true, true),
	))
}
