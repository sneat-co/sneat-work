package facade4scrumus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/dbo4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/facade4meetingus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/const4srumus"
	"github.com/sneat-co/sneat-work/backend/pkg/extensions/scrumus/dbo4scrumus"
	"github.com/sneat-co/sneat-work/backend/pkg/flowcontactus"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestSetMetric(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	origRunMeetingWorker := runMeetingWorker
	t.Cleanup(func() { runMeetingWorker = origRunMeetingWorker })

	const (
		spaceID   = "space1"
		meetingID = "2026-10-17"
		contactID = "c1"
		metricID  = "m1"
	)

	bTrue := true
	bFalse := false
	intVal1 := 10
	intVal2 := 20
	strVal1 := "val1"
	strVal2 := "val2"

	validReq := SetMetricRequest{
		Request: facade4meetingus.Request{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
			MeetingID:    meetingID,
		},
		Metric: metricID,
		Member: contactID,
		MetricValue: dbo4scrumus.MetricValue{
			Bool: &bTrue,
		},
	}

	key := dbo4meetingus.NewMeetingKey(spaceID, const4srumus.ExtensionID, meetingID)

	setupWorkerParams := func(scrum *dbo4scrumus.Scrum, spaceMetrics []*dbo4spaceus.SpaceMetric, contacts map[string]*briefs4contactus.ContactBrief) facade4meetingus.WorkerParams {
		scrumRec := record.NewRecordWithData(key, scrum)
		spaceParams := flowcontactus.NewSpaceWorkerParams(nil, spaceID)
		if contacts != nil {
			spaceParams.SpaceModuleEntry.Data.Contacts = contacts
		}
		spaceParams.Space.Data.Metrics = spaceMetrics
		return facade4meetingus.WorkerParams{
			SpaceWorkerParams: spaceParams,
			Meeting:           facade4meetingus.NewWorkerMeeting(key, scrumRec),
		}
	}

	t.Run("invalid_request", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		_, err := SetMetric(ctx, SetMetricRequest{})
		assert.Error(t, err)
	})

	t.Run("metric_not_found_in_space", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			params := setupWorkerParams(&dbo4scrumus.Scrum{}, nil, nil)
			return worker(ctx, nil, params)
		}
		_, err := SetMetric(ctx, validReq)
		assert.EqualError(t, err, "unknown metric: m1")
	})

	t.Run("unknown_metric_mode", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "unsupported"}}
			params := setupWorkerParams(&dbo4scrumus.Scrum{}, metrics, nil)
			return worker(ctx, nil, params)
		}
		_, err := SetMetric(ctx, validReq)
		assert.EqualError(t, err, "unknown metric mode: unsupported")
	})

	t.Run("personal_metric_unknown_member", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "personal", Type: "bool"}}
			params := setupWorkerParams(&dbo4scrumus.Scrum{}, metrics, nil) // no contacts
			return worker(ctx, nil, params)
		}
		_, err := SetMetric(ctx, validReq)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "unknown member ID: c1")
	})

	t.Run("personal_metric_new_status_and_new_metric_success", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "personal", Type: "bool"}}
			contacts := map[string]*briefs4contactus.ContactBrief{
				contactID: {Title: "Contact One"},
			}
			scrum := &dbo4scrumus.Scrum{}
			params := setupWorkerParams(scrum, metrics, contacts)
			return worker(ctx, mockTx, params)
		}
		_, err := SetMetric(ctx, validReq)
		assert.NoError(t, err)
	})

	t.Run("personal_metric_existing_status_update_tx_error", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("tx update err"))

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "personal", Type: "bool"}}
			contacts := map[string]*briefs4contactus.ContactBrief{
				contactID: {Title: "Contact One"},
			}
			scrum := &dbo4scrumus.Scrum{
				Statuses: dbo4scrumus.ScrumStatusByMember{
					contactID: &dbo4scrumus.MemberStatus{
						Member:  dbo4scrumus.ScrumMember{ID: contactID},
						Metrics: []*dbo4scrumus.MetricRecord{{ID: metricID, MetricValue: dbo4scrumus.MetricValue{Bool: &bFalse}}},
					},
				},
			}
			params := setupWorkerParams(scrum, metrics, contacts)
			return worker(ctx, mockTx, params)
		}
		_, err := SetMetric(ctx, validReq)
		assert.EqualError(t, err, "tx update err")
	})

	t.Run("space_metric_int_new_record_success", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		req := validReq
		req.MetricValue = dbo4scrumus.MetricValue{Int: &intVal1}

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "space", Type: "int"}}
			scrum := &dbo4scrumus.Scrum{}
			params := setupWorkerParams(scrum, metrics, nil)
			return worker(ctx, mockTx, params)
		}
		_, err := SetMetric(ctx, req)
		assert.NoError(t, err)
	})

	t.Run("space_metric_int_missing_int_error", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		req := validReq
		req.MetricValue = dbo4scrumus.MetricValue{Bool: &bTrue, Int: nil}

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "space", Type: "int"}}
			scrum := &dbo4scrumus.Scrum{}
			params := setupWorkerParams(scrum, metrics, nil)
			return worker(ctx, nil, params)
		}
		_, err := SetMetric(ctx, req)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "int")
	})

	t.Run("space_metric_int_unchanged_no_update", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		req := validReq
		req.MetricValue = dbo4scrumus.MetricValue{Int: &intVal1}

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "space", Type: "int"}}
			scrum := &dbo4scrumus.Scrum{
				SpaceMetrics: []*dbo4scrumus.MetricRecord{{ID: metricID, MetricValue: dbo4scrumus.MetricValue{Int: &intVal1}}},
			}
			params := setupWorkerParams(scrum, metrics, nil)
			return worker(ctx, nil, params)
		}
		_, err := SetMetric(ctx, req)
		assert.NoError(t, err)
	})

	t.Run("space_metric_int_changed", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		req := validReq
		req.MetricValue = dbo4scrumus.MetricValue{Int: &intVal2}

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "space", Type: "int"}}
			scrum := &dbo4scrumus.Scrum{
				SpaceMetrics: []*dbo4scrumus.MetricRecord{{ID: metricID, MetricValue: dbo4scrumus.MetricValue{Int: &intVal1}}},
			}
			params := setupWorkerParams(scrum, metrics, nil)
			return worker(ctx, mockTx, params)
		}
		_, err := SetMetric(ctx, req)
		assert.NoError(t, err)
	})

	t.Run("space_metric_bool_missing_bool_error", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		req := validReq
		req.MetricValue = dbo4scrumus.MetricValue{Int: &intVal1, Bool: nil}

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "space", Type: "bool"}}
			scrum := &dbo4scrumus.Scrum{}
			params := setupWorkerParams(scrum, metrics, nil)
			return worker(ctx, nil, params)
		}
		_, err := SetMetric(ctx, req)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "bool")
	})

	t.Run("space_metric_bool_unchanged", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		req := validReq
		req.MetricValue = dbo4scrumus.MetricValue{Bool: &bTrue}

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "space", Type: "bool"}}
			scrum := &dbo4scrumus.Scrum{
				SpaceMetrics: []*dbo4scrumus.MetricRecord{{ID: metricID, MetricValue: dbo4scrumus.MetricValue{Bool: &bTrue}}},
			}
			params := setupWorkerParams(scrum, metrics, nil)
			return worker(ctx, nil, params)
		}
		_, err := SetMetric(ctx, req)
		assert.NoError(t, err)
	})

	t.Run("space_metric_str_missing_str_error", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		req := validReq
		req.MetricValue = dbo4scrumus.MetricValue{Int: &intVal1, Str: nil}

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "space", Type: "str"}}
			scrum := &dbo4scrumus.Scrum{}
			params := setupWorkerParams(scrum, metrics, nil)
			return worker(ctx, nil, params)
		}
		_, err := SetMetric(ctx, req)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "str")
	})

	t.Run("space_metric_str_unchanged", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		req := validReq
		req.MetricValue = dbo4scrumus.MetricValue{Str: &strVal1}

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "space", Type: "str"}}
			scrum := &dbo4scrumus.Scrum{
				SpaceMetrics: []*dbo4scrumus.MetricRecord{{ID: metricID, MetricValue: dbo4scrumus.MetricValue{Str: &strVal1}}},
			}
			params := setupWorkerParams(scrum, metrics, nil)
			return worker(ctx, nil, params)
		}
		_, err := SetMetric(ctx, req)
		assert.NoError(t, err)
	})

	t.Run("space_metric_str_changed_update_success", func(t *testing.T) {
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
		mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

		req := validReq
		req.MetricValue = dbo4scrumus.MetricValue{Str: &strVal2}

		runMeetingWorker = func(ctx context.Context, userCtx facade.UserContext, request facade4meetingus.Request, recordFactory facade4meetingus.RecordFactory, worker facade4meetingus.Worker) error {
			metrics := []*dbo4spaceus.SpaceMetric{{ID: metricID, Mode: "space", Type: "str"}}
			scrum := &dbo4scrumus.Scrum{
				SpaceMetrics: []*dbo4scrumus.MetricRecord{{ID: metricID, MetricValue: dbo4scrumus.MetricValue{Str: &strVal1}}},
			}
			params := setupWorkerParams(scrum, metrics, nil)
			return worker(ctx, mockTx, params)
		}
		_, err := SetMetric(ctx, req)
		assert.NoError(t, err)
	})
}
