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

package storage

import (
	"strings"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"
	"github.com/uber/submitqueue/submitqueue/entity"
	qcmock "github.com/uber/submitqueue/submitqueue/extension/queueconfig/mock"
	"github.com/uber/submitqueue/submitqueue/gateway/controller"
	requestcore "github.com/uber/submitqueue/submitqueue/gateway/core/request"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
)

func (s *StorageContractSuite) TestStorage_LogicalChangeMaterializationAndRead() {
	queue := "logical-history"
	logical := "github://github.example.com/team/repo/pull/1"
	stores := s.forGatewayQueue(queue)
	materializer := requestcore.NewMaterializer(s.gatewayFactory)
	shaA, shaB := strings.Repeat("a", 40), strings.Repeat("b", 40)
	inputs := []struct {
		id, version string
		received    int64
	}{{"1", shaA, 100}, {"10", shaB, 200}, {"9", shaB, 200}}
	for _, input := range inputs {
		summary := entity.RequestSummary{Queue: queue, RequestID: input.id, ReceivedAtMs: input.received, Status: entity.RequestStatusAccepting, StatusTimestampMs: input.received, Version: 1, ChangeURIs: []string{logical + "/" + input.version}}
		require.NoError(s.T(), stores.GetRequestSummaryStore().Create(s.ctx, summary))
		log := entity.RequestLog{Queue: queue, RequestID: input.id, TimestampMs: 300, Type: entity.RequestLogTypeStatus, Status: entity.RequestStatusAccepted}
		require.NoError(s.T(), materializer.PersistLog(s.ctx, log))
		require.NoError(s.T(), materializer.PersistLog(s.ctx, log))
	}
	configs := qcmock.NewMockStore(gomock.NewController(s.T()))
	configs.EXPECT().Get(gomock.Any(), queue).Return(entity.QueueConfig{Name: queue}, nil).AnyTimes()
	reader := controller.NewChangeRequestsController(zap.NewNop().Sugar(), tally.NoopScope, s.gatewayFactory, configs)
	first, err := reader.ListChangeRequests(s.ctx, entity.ListChangeRequestsRequest{Queue: queue, ChangeURI: logical, PageSize: 2})
	require.NoError(s.T(), err)
	require.Len(s.T(), first.Requests, 2)
	assert.Equal(s.T(), "9", first.Requests[0].RequestID)
	assert.Equal(s.T(), "10", first.Requests[1].RequestID)
	assert.True(s.T(), first.IndexedOnly)
	require.NotEmpty(s.T(), first.NextPageToken)
	last, err := reader.ListChangeRequests(s.ctx, entity.ListChangeRequestsRequest{Queue: queue, ChangeURI: logical, PageSize: 2, PageToken: first.NextPageToken})
	require.NoError(s.T(), err)
	require.Len(s.T(), last.Requests, 1)
	assert.Equal(s.T(), "1", last.Requests[0].RequestID)
	assert.Empty(s.T(), last.NextPageToken)
	pinned, err := reader.ListChangeRequests(s.ctx, entity.ListChangeRequestsRequest{Queue: queue, ChangeURI: logical, ChangeVersion: shaB})
	require.NoError(s.T(), err)
	assert.Len(s.T(), pinned.Requests, 2)
	exact := controller.NewRequestSummaryController(zap.NewNop().Sugar(), tally.NoopScope, s.gatewayFactory)
	original, err := exact.GetRequestSummaryByChangeURI(s.ctx, entity.GetRequestSummaryByChangeURIRequest{Queue: queue, ChangeURI: logical + "/" + shaB})
	require.NoError(s.T(), err)
	assert.Equal(s.T(), original, pinned.Requests)
}

func (s *StorageContractSuite) TestStorage_GitPinnedHistoryIgnoresDecorationsWithoutCollapsingRefs() {
	queue := "logical-git-history"
	sha := strings.Repeat("a", 40)
	logical := "git://git.example.com/team/repo/refs%2Fheads%2Ffeature%252Fname"
	other := "git://git.example.com/team/repo/refs%2Fheads%2Ffeature%2Fname"
	stores := s.forGatewayQueue(queue)
	materializer := requestcore.NewMaterializer(s.gatewayFactory)
	for _, input := range []struct{ id, logical string }{{"1", logical}, {"2", other}} {
		summary := entity.RequestSummary{Queue: queue, RequestID: input.id, ReceivedAtMs: 100, Status: entity.RequestStatusAccepting, Version: 1, ChangeURIs: []string{input.logical + "/" + sha + "?sq-files=example.go"}}
		require.NoError(s.T(), stores.GetRequestSummaryStore().Create(s.ctx, summary))
		require.NoError(s.T(), materializer.PersistLog(s.ctx, entity.RequestLog{Queue: queue, RequestID: input.id, TimestampMs: 200, Type: entity.RequestLogTypeStatus, Status: entity.RequestStatusAccepted}))
	}
	configs := qcmock.NewMockStore(gomock.NewController(s.T()))
	configs.EXPECT().Get(gomock.Any(), queue).Return(entity.QueueConfig{Name: queue}, nil).AnyTimes()
	reader := controller.NewChangeRequestsController(zap.NewNop().Sugar(), tally.NoopScope, s.gatewayFactory, configs)
	for _, input := range []struct{ id, logical string }{{"1", logical}, {"2", other}} {
		page, err := reader.ListChangeRequests(s.ctx, entity.ListChangeRequestsRequest{Queue: queue, ChangeURI: input.logical, ChangeVersion: sha})
		require.NoError(s.T(), err)
		require.Len(s.T(), page.Requests, 1)
		assert.Equal(s.T(), input.id, page.Requests[0].RequestID)
	}
}
