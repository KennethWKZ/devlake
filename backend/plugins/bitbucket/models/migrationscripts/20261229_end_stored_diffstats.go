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

package migrationscripts

import (
	"github.com/apache/devlake/core/context"
	"github.com/apache/devlake/core/dal"
	"github.com/apache/devlake/core/errors"
	"github.com/apache/devlake/core/plugin"
)

var _ plugin.MigrationScript = (*endStoredDiffstats)(nil)

const rawDiffstatTable20261229 = "_raw_bitbucket_api_pull_request_diffstats"

type rawDiffstat20261229 struct {
	ID     uint64
	Params string
	Input  string
}

type endStoredDiffstats struct{}

// Up ends every diffstat collected before collections had an end row. Without one the extractor skips them, and
// "Re-transform Data" would drop the file rows of those PRs.
func (*endStoredDiffstats) Up(basicRes context.BasicRes) errors.Error {
	db := basicRes.GetDal()
	if !db.HasTable(rawDiffstatTable20261229) {
		return nil
	}
	lastRows, err := lastDiffstatRows(db)
	if err != nil {
		return err
	}
	const batchSize = 500
	for start := 0; start < len(lastRows); start += batchSize {
		batch := lastRows[start:min(start+batchSize, len(lastRows))]
		err := db.Exec(
			"INSERT INTO "+rawDiffstatTable20261229+" (params, data, url, input, created_at) "+
				"SELECT params, ?, url, input, created_at FROM "+rawDiffstatTable20261229+" WHERE id IN ?",
			[]byte(`{"end_of_diffstat":true}`), batch,
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func lastDiffstatRows(db dal.Dal) ([]uint64, errors.Error) {
	cursor, err := db.Cursor(dal.Select("id, params, input"), dal.From(rawDiffstatTable20261229), dal.Orderby("id"))
	if err != nil {
		return nil, err
	}
	defer cursor.Close()
	type pullRequest struct{ params, input string }
	last := map[pullRequest]uint64{}
	for cursor.Next() {
		row := &rawDiffstat20261229{}
		if err := db.Fetch(cursor, row); err != nil {
			return nil, err
		}
		last[pullRequest{row.Params, row.Input}] = row.ID
	}
	ids := make([]uint64, 0, len(last))
	for _, id := range last {
		ids = append(ids, id)
	}
	return ids, errors.Convert(cursor.Err())
}

func (*endStoredDiffstats) Version() uint64 {
	return 20261229200000
}

func (*endStoredDiffstats) Name() string {
	return "end the bitbucket diffstats stored without an end row"
}
