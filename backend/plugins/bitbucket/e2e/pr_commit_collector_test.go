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

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/devlake/core/dal"
	coremodels "github.com/apache/devlake/core/models"
	"github.com/apache/devlake/core/runner"
	"github.com/apache/devlake/helpers/e2ehelper"
	"github.com/apache/devlake/helpers/pluginhelper/api"
	contextimpl "github.com/apache/devlake/impls/context"
	"github.com/apache/devlake/plugins/bitbucket/impl"
	"github.com/apache/devlake/plugins/bitbucket/models"
	"github.com/apache/devlake/plugins/bitbucket/tasks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakePrCommits serves one PR's commits in pages, and like Bitbucket returns only the top-level keys
// named in the fields query (values, next), so a fields list without next ends paging after page one.
type fakePrCommits struct {
	path    string
	commits int
}

func (f *fakePrCommits) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != f.path {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	pagelen, _ := strconv.Atoi(q.Get("pagelen"))
	page := 1
	if p := q.Get("page"); p != "" {
		page, _ = strconv.Atoi(p)
	}
	values := []map[string]any{}
	for i := (page - 1) * pagelen; i < page*pagelen && i < f.commits; i++ {
		values = append(values, map[string]any{"hash": fmt.Sprintf("c%03d", i), "date": "2026-12-01T00:00:00+00:00"})
	}
	full := map[string]any{"values": values, "page": page, "pagelen": pagelen}
	if page*pagelen < f.commits {
		next := *r.URL
		nq := next.Query()
		nq.Set("page", strconv.Itoa(page+1))
		next.RawQuery = nq.Encode()
		full["next"] = "http://" + r.Host + next.String()
	}
	body := map[string]any{}
	for _, field := range strings.Split(q.Get("fields"), ",") {
		key := strings.SplitN(field, ".", 2)[0]
		if v, ok := full[key]; ok {
			body[key] = v
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func TestCollectPrCommitsPagesPastOneHundred(t *testing.T) {
	var plugin impl.Bitbucket
	dataflowTester := e2ehelper.NewDataFlowTester(t, "bitbucket", plugin)
	dataflowTester.Cfg.Set("API_REQUESTS_PER_HOUR", 360000)
	dataflowTester.Cfg.Set("API_RETRY", 0)
	const rawTable = "_raw_bitbucket_api_pull_request_commits"
	const repo, prId, commits = "likyh/likyhphp", 7, 250
	dataflowTester.FlushRawTable(rawTable)
	dataflowTester.FlushTabler(&coremodels.CollectorLatestState{})
	dataflowTester.FlushTabler(&models.BitbucketPullRequest{})
	require.Nil(t, dataflowTester.Dal.Create(&models.BitbucketPullRequest{
		ConnectionId: 1, RepoId: repo, BitbucketId: prId, Number: prId, State: "MERGED",
		BitbucketCreatedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), BitbucketUpdatedAt: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
	}))

	httpServer := httptest.NewServer(&fakePrCommits{
		path:    fmt.Sprintf("/repositories/%s/pullrequests/%d/commits", repo, prId),
		commits: commits,
	})
	defer httpServer.Close()

	basicRes := runner.CreateBasicRes(dataflowTester.Cfg, dataflowTester.Log, dataflowTester.Db)
	taskData := &tasks.BitbucketTaskData{Options: &tasks.BitbucketOptions{ConnectionId: 1, FullName: repo}}
	fullSync := &coremodels.SyncPolicy{TriggerSyncPolicy: coremodels.TriggerSyncPolicy{FullSync: true}}
	ctx := contextimpl.NewStandaloneSubTaskContext(context.Background(), basicRes, "bitbucket", taskData, "bitbucket", fullSync)
	apiClient, err := api.NewApiClient(context.Background(), httpServer.URL+"/", nil, 0, "", basicRes)
	require.Nil(t, err)
	taskData.ApiClient, err = api.CreateAsyncApiClient(ctx.TaskContext(), apiClient, nil)
	require.Nil(t, err)
	defer taskData.ApiClient.Release()

	require.Nil(t, tasks.CollectApiPrCommitsMeta.EntryPoint(ctx))

	var rows []api.RawData
	require.Nil(t, dataflowTester.Dal.All(&rows, dal.From(rawTable)))
	hashes := map[string]bool{}
	for _, row := range rows {
		var c struct {
			Hash string `json:"hash"`
		}
		require.Nil(t, json.Unmarshal(row.Data, &c))
		hashes[c.Hash] = true
	}
	assert.Equal(t, commits, len(rows), "every commit of the PR is collected, across 3 pages of 100")
	assert.Equal(t, commits, len(hashes))
	assert.True(t, hashes["c249"])
}
