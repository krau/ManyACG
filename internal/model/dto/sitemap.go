package dto

import (
	"time"

	"github.com/unvgo/ouid"
)

type PopularTag struct {
	ID    ouid.OUID `json:"id"`
	Name  string    `json:"name"`
	Count int64     `json:"count"`
}

type SitemapArtist struct {
	ID        ouid.OUID `json:"id"`
	UpdatedAt time.Time `json:"updated_at"`
	Count     int64     `json:"count"`
}
