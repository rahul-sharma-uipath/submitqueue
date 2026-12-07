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
	"fmt"
	"time"

	"github.com/uber-go/tally"
	"github.com/uber/submitqueue/platform/errs"
	"github.com/uber/submitqueue/platform/metrics"
	"github.com/uber/submitqueue/submitqueue/entity"
	"github.com/uber/submitqueue/submitqueue/extension/queueconfig"
	basestorage "github.com/uber/submitqueue/submitqueue/extension/storage"
	"github.com/uber/submitqueue/submitqueue/gateway/core/changeidentity"
	storage "github.com/uber/submitqueue/submitqueue/gateway/extension/storage"
	"go.uber.org/zap"
)

// ChangeRequestsController reads bounded pages of indexed logical-change history.
type ChangeRequestsController interface {
	ListChangeRequests(context.Context, entity.ListChangeRequestsRequest) (entity.ListChangeRequestsResult, error)
}

type changeRequestsController struct {
	logger *zap.SugaredLogger
	scope  tally.Scope
	stores storage.Factory
	queues queueconfig.Store
	now    func() time.Time
}

// NewChangeRequestsController creates a queue-scoped logical-change history reader.
func NewChangeRequestsController(logger *zap.SugaredLogger, scope tally.Scope, stores storage.Factory, queues queueconfig.Store) ChangeRequestsController {
	return &changeRequestsController{logger: logger, scope: scope.SubScope("change_requests_controller"), stores: stores, queues: queues, now: time.Now}
}

func (c *changeRequestsController) ListChangeRequests(ctx context.Context, req entity.ListChangeRequestsRequest) (result entity.ListChangeRequestsResult, retErr error) {
	op := metrics.Begin(c.scope, "list", metrics.StorageLatencyBuckets)
	defer func() { op.Complete(retErr) }()
	if err := validateQueueIdentifier(req.Queue); err != nil {
		return result, err
	}
	if err := validateStoredIdentifier("logical change URI", req.ChangeURI); err != nil {
		return result, err
	}
	if err := changeidentity.ValidateLogical(req.ChangeURI, req.ChangeVersion); err != nil {
		return result, fmt.Errorf("invalid logical change identity: %w", ErrInvalidRequest)
	}
	pageSize := int(req.PageSize)
	if pageSize == 0 {
		pageSize = defaultListPageSize
	}
	if pageSize < 0 || pageSize > maxListPageSize {
		return result, fmt.Errorf("invalid page size: %w", ErrInvalidRequest)
	}
	if _, err := c.queues.Get(ctx, req.Queue); err != nil {
		if errors.Is(err, queueconfig.ErrNotFound) {
			return result, errs.NewUserError(&UnrecognizedQueueError{Queue: req.Queue})
		}
		return result, fmt.Errorf("failed to look up queue %q: %w", req.Queue, err)
	}
	bounds, err := resolveChangeRequestRange(req, c.now().UnixMilli()+1)
	if err != nil {
		return result, err
	}
	bounds.Limit = pageSize + 1
	stores, err := c.stores.For(storage.Config{QueueName: req.Queue})
	if err != nil {
		return result, fmt.Errorf("failed to resolve logical-change storage: %w", err)
	}
	mappings, err := stores.GetChangeRequestStore().List(ctx, bounds)
	if err != nil {
		return result, fmt.Errorf("failed to list logical-change mappings: %w", err)
	}
	if len(mappings) > bounds.Limit {
		return result, &InternalConsistencyError{Message: "logical-change mapping page exceeded its read bound"}
	}
	result.Requests = make([]entity.RequestSummary, 0, min(len(mappings), pageSize))
	result.IndexedOnly = true
	summaries := stores.GetRequestSummaryStore()
	for _, mapping := range mappings[:min(len(mappings), pageSize)] {
		summary, err := readChangeRequestSummary(ctx, summaries, req, bounds, mapping)
		if err != nil {
			return entity.ListChangeRequestsResult{}, err
		}
		result.Requests = append(result.Requests, summary)
	}
	if len(mappings) > pageSize {
		last := mappings[pageSize-1]
		result.NextPageToken, err = encodeChangeRequestToken(changeRequestToken{Version: 1, Queue: req.Queue, ChangeURI: req.ChangeURI, ChangeVersion: req.ChangeVersion, ReceivedBeforeMs: bounds.ReceivedBeforeMs, LastReceivedAtMs: last.ReceivedAtMs, LastRequestID: last.RequestID})
		if err != nil {
			return entity.ListChangeRequestsResult{}, fmt.Errorf("failed to encode logical-change cursor: %w", err)
		}
	}
	c.logger.Debugw("logical-change requests listed", "queue", req.Queue, "request_count", len(result.Requests), "has_next_page", result.NextPageToken != "")
	return result, nil
}

func readChangeRequestSummary(ctx context.Context, store basestorage.RequestSummaryStore, req entity.ListChangeRequestsRequest, bounds basestorage.ChangeRequestRange, mapping entity.ChangeRequest) (entity.RequestSummary, error) {
	if mapping.Queue != req.Queue || mapping.ChangeURI != req.ChangeURI || mapping.ChangeVersion != req.ChangeVersion || mapping.ReceivedAtMs <= 0 || mapping.ReceivedAtMs >= bounds.ReceivedBeforeMs || mapping.RequestID == "" ||
		(bounds.Before.ReceivedAtMs > 0 && (mapping.ReceivedAtMs > bounds.Before.ReceivedAtMs || (mapping.ReceivedAtMs == bounds.Before.ReceivedAtMs && mapping.RequestID >= bounds.Before.RequestID))) {
		return entity.RequestSummary{}, &InternalConsistencyError{Message: "logical-change mapping disagrees with its key range"}
	}
	summary, err := readListSummary(ctx, store, req.Queue, entity.RequestReceipt{Queue: mapping.Queue, ReceivedAtMs: mapping.ReceivedAtMs, RequestID: mapping.RequestID})
	if err != nil {
		return entity.RequestSummary{}, err
	}
	if !summaryMatchesChange(summary, req) {
		return entity.RequestSummary{}, &InternalConsistencyError{Message: "logical-change mapping disagrees with its public summary"}
	}
	return summary, nil
}

func summaryMatchesChange(summary entity.RequestSummary, req entity.ListChangeRequestsRequest) bool {
	for _, uri := range summary.ChangeURIs {
		logical, version, err := changeidentity.ParsePinned(uri)
		if err == nil && logical == req.ChangeURI && (req.ChangeVersion == "" || version == req.ChangeVersion) {
			return true
		}
	}
	return false
}
