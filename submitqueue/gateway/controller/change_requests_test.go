// Copyright (c) 2026 Uber Technologies, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package controller

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"
	"github.com/uber/submitqueue/submitqueue/entity"
	"github.com/uber/submitqueue/submitqueue/extension/queueconfig"
	qcmock "github.com/uber/submitqueue/submitqueue/extension/queueconfig/mock"
	basestorage "github.com/uber/submitqueue/submitqueue/extension/storage"
	storagemock "github.com/uber/submitqueue/submitqueue/extension/storage/mock"
	storage "github.com/uber/submitqueue/submitqueue/gateway/extension/storage"
	gwmock "github.com/uber/submitqueue/submitqueue/gateway/extension/storage/mock"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
)

const historyLogicalURI = "github://github.example.com/team/repo/pull/1"

type changeRequestsFixture struct {
	reader    *changeRequestsController
	changes   *storagemock.MockChangeRequestStore
	summaries *storagemock.MockRequestSummaryStore
	queues    *qcmock.MockStore
}

func newChangeRequestsFixture(t *testing.T) changeRequestsFixture {
	ctrl := gomock.NewController(t)
	f := changeRequestsFixture{changes: storagemock.NewMockChangeRequestStore(ctrl), summaries: storagemock.NewMockRequestSummaryStore(ctrl), queues: qcmock.NewMockStore(ctrl)}
	agg := gwmock.NewMockStorage(ctrl)
	agg.EXPECT().GetChangeRequestStore().Return(f.changes).AnyTimes()
	agg.EXPECT().GetRequestSummaryStore().Return(f.summaries).AnyTimes()
	factory := gwmock.NewMockFactory(ctrl)
	factory.EXPECT().For(storage.Config{QueueName: "q"}).Return(agg, nil).AnyTimes()
	f.reader = NewChangeRequestsController(zap.NewNop().Sugar(), tally.NoopScope, factory, f.queues).(*changeRequestsController)
	f.reader.now = func() time.Time { return time.UnixMilli(400000000) }
	return f
}

func TestListChangeRequestsBoundedHistory(t *testing.T) {
	f := newChangeRequestsFixture(t)
	req := entity.ListChangeRequestsRequest{Queue: "q", ChangeURI: historyLogicalURI, PageSize: 2}
	mappings := []entity.ChangeRequest{{Queue: "q", ChangeURI: historyLogicalURI, ReceivedAtMs: 300000000, RequestID: "9"}, {Queue: "q", ChangeURI: historyLogicalURI, ReceivedAtMs: 300000000, RequestID: "10"}, {Queue: "q", ChangeURI: historyLogicalURI, ReceivedAtMs: 100, RequestID: "1"}}
	f.queues.EXPECT().Get(gomock.Any(), "q").Return(entity.QueueConfig{}, nil).Times(2)
	f.changes.EXPECT().List(gomock.Any(), basestorage.ChangeRequestRange{ChangeURI: historyLogicalURI, ReceivedBeforeMs: 400000001, Limit: 3}).Return(mappings, nil)
	for i, mapping := range mappings {
		summary := entity.RequestSummary{Queue: "q", RequestID: mapping.RequestID, ReceivedAtMs: mapping.ReceivedAtMs, Status: entity.RequestStatusLanded, ChangeURIs: []string{historyLogicalURI + "/" + strings.Repeat(string(rune('a'+i)), 40)}}
		f.summaries.EXPECT().Get(gomock.Any(), mapping.RequestID).Return(summary, nil)
	}
	first, err := f.reader.ListChangeRequests(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, first.Requests, 2)
	assert.Equal(t, "9", first.Requests[0].RequestID)
	assert.Equal(t, "10", first.Requests[1].RequestID)
	assert.True(t, first.IndexedOnly)
	require.NotEmpty(t, first.NextPageToken)
	f.reader.now = func() time.Time { return time.UnixMilli(900000000) }
	f.changes.EXPECT().List(gomock.Any(), basestorage.ChangeRequestRange{ChangeURI: historyLogicalURI, ReceivedBeforeMs: 400000001, Before: basestorage.RequestReceiptCursor{ReceivedAtMs: 300000000, RequestID: "10"}, Limit: 3}).Return(mappings[2:], nil)
	req.PageToken = first.NextPageToken
	last, err := f.reader.ListChangeRequests(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, last.Requests, 1)
	assert.Equal(t, "1", last.Requests[0].RequestID)
	assert.Empty(t, last.NextPageToken)
	assert.True(t, last.IndexedOnly)
}

func TestListChangeRequestsPinAndEmptyCoverage(t *testing.T) {
	for _, version := range []string{"", strings.Repeat("b", 40)} {
		t.Run("version="+version, func(t *testing.T) {
			f := newChangeRequestsFixture(t)
			f.queues.EXPECT().Get(gomock.Any(), "q").Return(entity.QueueConfig{}, nil)
			f.changes.EXPECT().List(gomock.Any(), basestorage.ChangeRequestRange{ChangeURI: historyLogicalURI, ChangeVersion: version, ReceivedBeforeMs: 400000001, Limit: 51}).Return([]entity.ChangeRequest{}, nil)
			result, err := f.reader.ListChangeRequests(context.Background(), entity.ListChangeRequestsRequest{Queue: "q", ChangeURI: historyLogicalURI, ChangeVersion: version})
			require.NoError(t, err)
			assert.Empty(t, result.Requests)
			assert.Empty(t, result.NextPageToken)
			assert.True(t, result.IndexedOnly)
		})
	}
}

func TestListChangeRequestsInvalidScope(t *testing.T) {
	base := entity.ListChangeRequestsRequest{Queue: "q", ChangeURI: historyLogicalURI}
	for _, mutate := range []func(*entity.ListChangeRequestsRequest){
		func(r *entity.ListChangeRequestsRequest) { r.Queue = "" }, func(r *entity.ListChangeRequestsRequest) { r.ChangeURI = "phab://review.example.com/D1/2" },
		func(r *entity.ListChangeRequestsRequest) { r.ChangeVersion = "wrong" }, func(r *entity.ListChangeRequestsRequest) { r.PageSize = 201 },
	} {
		f := newChangeRequestsFixture(t)
		req := base
		mutate(&req)
		_, err := f.reader.ListChangeRequests(context.Background(), req)
		require.ErrorIs(t, err, ErrInvalidRequest)
	}
	token := changeRequestToken{Version: 1, Queue: "q", ChangeURI: historyLogicalURI, ReceivedBeforeMs: 400000001, LastReceivedAtMs: 100, LastRequestID: "1"}
	for _, tt := range []struct {
		name   string
		mutate func(*changeRequestToken)
	}{
		{"foreign queue", func(t *changeRequestToken) { t.Queue = "other" }}, {"foreign logical change", func(t *changeRequestToken) { t.ChangeURI = "phab://review.example.com/D1" }},
		{"foreign pin", func(t *changeRequestToken) { t.ChangeVersion = strings.Repeat("a", 40) }}, {"unsupported token version", func(t *changeRequestToken) { t.Version = 2 }},
		{"out of range cursor", func(t *changeRequestToken) { t.LastReceivedAtMs = t.ReceivedBeforeMs }}, {"missing cursor", func(t *changeRequestToken) { t.LastRequestID = "" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			copy := token
			tt.mutate(&copy)
			encoded, err := encodeChangeRequestToken(copy)
			require.NoError(t, err)
			req := base
			req.PageToken = encoded
			_, err = resolveChangeRequestRange(req, 500000000)
			require.ErrorIs(t, err, ErrInvalidRequest)
		})
	}
	for _, raw := range []string{"%%%", strings.Repeat("a", 4097)} {
		req := base
		req.PageToken = raw
		_, err := resolveChangeRequestRange(req, 500000000)
		require.ErrorIs(t, err, ErrInvalidRequest)
	}
}

func TestListChangeRequestsReadFailures(t *testing.T) {
	mapping := entity.ChangeRequest{Queue: "q", ChangeURI: historyLogicalURI, ReceivedAtMs: 100, RequestID: "1"}
	summary := entity.RequestSummary{Queue: "q", RequestID: "1", ReceivedAtMs: 100, Status: entity.RequestStatusLanded, ChangeURIs: []string{historyLogicalURI + "/" + strings.Repeat("a", 40)}}
	for _, tt := range []struct {
		name    string
		mapping entity.ChangeRequest
		summary entity.RequestSummary
		err     error
	}{
		{"missing summary is not an empty result", mapping, summary, basestorage.ErrNotFound},
		{"hidden accepting summary", mapping, func() entity.RequestSummary { s := summary; s.Status = entity.RequestStatusAccepting; return s }(), nil},
		{"foreign summary", mapping, func() entity.RequestSummary { s := summary; s.Queue = "other"; return s }(), nil},
		{"wrong identity", mapping, func() entity.RequestSummary {
			s := summary
			s.ChangeURIs = []string{"phab://review.example.com/D1/2"}
			return s
		}(), nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newChangeRequestsFixture(t)
			f.queues.EXPECT().Get(gomock.Any(), "q").Return(entity.QueueConfig{}, nil)
			f.changes.EXPECT().List(gomock.Any(), gomock.Any()).Return([]entity.ChangeRequest{tt.mapping}, nil)
			f.summaries.EXPECT().Get(gomock.Any(), "1").Return(tt.summary, tt.err)
			_, err := f.reader.ListChangeRequests(context.Background(), entity.ListChangeRequestsRequest{Queue: "q", ChangeURI: historyLogicalURI})
			require.True(t, IsInternalConsistency(err))
		})
	}
	t.Run("unknown queue", func(t *testing.T) {
		f := newChangeRequestsFixture(t)
		f.queues.EXPECT().Get(gomock.Any(), "q").Return(entity.QueueConfig{}, queueconfig.ErrNotFound)
		_, err := f.reader.ListChangeRequests(context.Background(), entity.ListChangeRequestsRequest{Queue: "q", ChangeURI: historyLogicalURI})
		require.Error(t, err)
	})
	t.Run("index outage", func(t *testing.T) {
		f := newChangeRequestsFixture(t)
		f.queues.EXPECT().Get(gomock.Any(), "q").Return(entity.QueueConfig{}, nil)
		failure := errors.New("unavailable")
		f.changes.EXPECT().List(gomock.Any(), gomock.Any()).Return(nil, failure)
		_, err := f.reader.ListChangeRequests(context.Background(), entity.ListChangeRequestsRequest{Queue: "q", ChangeURI: historyLogicalURI})
		require.ErrorIs(t, err, failure)
	})
}
