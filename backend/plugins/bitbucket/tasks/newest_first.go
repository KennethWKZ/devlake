/*
Licensed to the Apache Software Foundation (ASF) under one or more
contributor license agreements.  See the NOTICE file distributed with
this work for additional information regarding copyright ownership.
The ASF licenses this file to You under the Apache License, Version 2.0
(the "License"); you may not use this file except in compliance with
the License.  You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package tasks

import (
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/apache/devlake/core/errors"
	helper "github.com/apache/devlake/helpers/pluginhelper/api"
)

// NewestFirstLookback is how far before the last collection an incremental run still re-reads records, so one that
// was paused at a manual step (for example a production deploy) and finished later is updated.
const NewestFirstLookback = 30 * 24 * time.Hour

// readNewestFirst makes a collector read records newest first and stop at the first page that reaches one dated
// before since minus NewestFirstLookback. Bitbucket ignores the `q` date filter on pipelines and deployments but
// honours `sort`.
func readNewestFirst(
	args *helper.ApiCollectorArgs, fields string, sort string, since time.Time,
	dateOf func(record json.RawMessage) (*time.Time, errors.Error),
) {
	cutoff := since.Add(-NewestFirstLookback)
	args.Query = func(reqData *helper.RequestData) (url.Values, errors.Error) {
		query, err := GetQueryFields(fields)(reqData)
		if err != nil {
			return nil, err
		}
		query.Set("sort", sort)
		return query, nil
	}
	args.GetTotalPages = nil
	args.Concurrency = 1 // the default asks for 10 pages at once, although most repositories need one
	args.ResponseParser = func(res *http.Response) ([]json.RawMessage, errors.Error) {
		records, err := GetRawMessageFromResponse(res)
		if err != nil {
			return nil, err
		}
		return keepSince(records, cutoff, dateOf)
	}
}

// keepSince drops the records dated before cutoff, and those without a date, which Bitbucket sorts last. A page left
// with fewer records than the page size ends the collection.
func keepSince(
	records []json.RawMessage, cutoff time.Time, dateOf func(record json.RawMessage) (*time.Time, errors.Error),
) ([]json.RawMessage, errors.Error) {
	kept := make([]json.RawMessage, 0, len(records))
	for _, record := range records {
		date, err := dateOf(record)
		if err != nil {
			return nil, err
		}
		if date != nil && !date.Before(cutoff) {
			kept = append(kept, record)
		}
	}
	return kept, nil
}
