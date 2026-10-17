package api4scrumus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/stretchr/testify/assert"
)

func TestBeforeSafeScrum(t *testing.T) {
	orig := updateLastScrumIDIfNeeded
	t.Cleanup(func() { updateLastScrumIDIfNeeded = orig })

	t.Run("success", func(t *testing.T) {
		updateLastScrumIDIfNeeded = func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) error {
			return nil
		}
		err := beforeSafeScrum(context.Background(), nil, facade4meetingus.WorkerParams{})
		assert.NoError(t, err)
	})

	t.Run("error", func(t *testing.T) {
		updateLastScrumIDIfNeeded = func(ctx context.Context, tx dal.ReadwriteTransaction, params facade4meetingus.WorkerParams) error {
			return errors.New("update error")
		}
		err := beforeSafeScrum(context.Background(), nil, facade4meetingus.WorkerParams{})
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to update space with last scrum ID")
	})
}
