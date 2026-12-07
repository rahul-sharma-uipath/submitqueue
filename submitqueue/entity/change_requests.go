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

package entity

// ListChangeRequestsRequest selects one bounded logical-change history page.
type ListChangeRequestsRequest struct {
	// Queue is the exact queue to search.
	Queue string
	// ChangeURI is the canonical logical provider URI without a version.
	ChangeURI string
	// ChangeVersion optionally restricts results to one pinned version.
	ChangeVersion string
	// PageSize is the maximum results; zero uses the server default.
	PageSize int32
	// PageToken is an opaque continuation bound to the queue, identity and version.
	PageToken string
}

// ListChangeRequestsResult is a page of indexed public request summaries.
type ListChangeRequestsResult struct {
	// Requests are ordered by receipt time descending, then bytewise request ID descending.
	Requests []RequestSummary
	// NextPageToken resumes the same bounded traversal; empty means its index range is exhausted.
	NextPageToken string
	// IndexedOnly means unindexed retained requests may be missing, even from an empty page.
	IndexedOnly bool
}
