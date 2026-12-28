package errs

import (
	"errors"

	"github.com/krau/ManyACG/internal/infra/search"
	"github.com/krau/ManyACG/internal/infra/tagging"
	"gorm.io/gorm"
)

var (
	ErrRecordNotFound          = gorm.ErrRecordNotFound
	ErrTagNotFound             = errors.New("tag not found")
	ErrArtworkAlreadyExist     = errors.New("artwork already exists")
	ErrArtworkDeleted          = errors.New("artwork has been deleted")
	ErrArtworkPosting          = errors.New("artwork is currently being published")
	ErrArtworkDuplicate        = errors.New("duplicate picture detected")
	ErrChannelUnavailable      = errors.New("telegram channel publisher is not available")
	ErrArtworkNotInChannel     = errors.New("artwork has not been posted to channel")
	ErrInvalidPictureSelection = errors.New("invalid picture selection")
	ErrAliasAlreadyUsed        = errors.New("alias already used")
	ErrSearchEngineNotEnabled  = search.ErrNotEnabled
	ErrTaggingNotEnabled       = tagging.ErrNotEnabled
	ErrUnsupportedSource       = errors.New("no supported source found")
	ErrUploadTooLarge          = errors.New("uploaded file exceeds maximum allowed size")
	ErrUnsupportedMediaType    = errors.New("unsupported media file type")
	ErrUploadInUse             = errors.New("staged upload is currently in use by an active import")
	ErrInvalidImportRequest    = errors.New("invalid artwork import request")
)
