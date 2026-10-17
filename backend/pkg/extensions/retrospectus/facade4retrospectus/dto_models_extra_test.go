package facade4retrospectus

import (
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/stretchr/testify/assert"
)

func TestFixCountsRequest_Validate(t *testing.T) {
	req := FixCountsRequest{
		RetroRequest: RetroRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{
				SpaceID: "space1",
			},
			MeetingID: "retro1",
		},
	}
	assert.NoError(t, req.Validate())

	req.SpaceID = ""
	assert.Error(t, req.Validate())
}

func TestSpaceAndUserRetroDocKeys(t *testing.T) {
	spaceKey := getSpaceRetroDocKey("space1", "retro1")
	assert.NotNil(t, spaceKey)
	assert.Equal(t, "retro1", spaceKey.ID)

	rec := getUserRetroRecord("u1", "space1", nil)
	assert.NotNil(t, rec)
	assert.Equal(t, "space1", rec.Key().ID)
}
