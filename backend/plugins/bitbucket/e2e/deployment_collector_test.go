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
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/devlake/core/dal"
	coremodels "github.com/apache/devlake/core/models"
	"github.com/apache/devlake/core/models/domainlayer/devops"
	"github.com/apache/devlake/core/plugin"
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

type fakeDeployment struct {
	id      int
	started *time.Time
	state   string
	result  string
}

// fakeDeployments answers like Bitbucket: it ignores `q`, sorts newest start first only when asked, and puts the
// releases nobody has deployed last.
type fakeDeployments struct {
	list     []fakeDeployment
	requests atomic.Int32
}

func (f *fakeDeployments) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.requests.Add(1)
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	pagelen, _ := strconv.Atoi(q.Get("pagelen"))
	list := slices.Clone(f.list)
	if q.Get("sort") == "-state.started_on" {
		slices.SortStableFunc(list, func(a, b fakeDeployment) int {
			switch {
			case a.started == nil && b.started == nil:
				return 0
			case a.started == nil:
				return 1
			case b.started == nil:
				return -1
			}
			return b.started.Compare(*a.started)
		})
	}
	values := []map[string]any{}
	for i := (page - 1) * pagelen; i < page*pagelen && i < len(list); i++ {
		state := map[string]any{"name": list[i].state}
		if list[i].started != nil {
			state["started_on"] = list[i].started.Format(time.RFC3339)
		}
		if list[i].result != "" {
			state["status"] = map[string]any{"name": list[i].result}
			state["completed_on"] = list[i].started.Add(time.Minute).Format(time.RFC3339)
		}
		values = append(values, map[string]any{
			"uuid":        fmt.Sprintf("{%d}", list[i].id),
			"environment": map[string]any{"name": "Production"},
			"state":       state,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"values": values, "page": page, "pagelen": pagelen, "size": len(list)})
}

func TestDeploymentsIncrementally(t *testing.T) {
	const rawTable = "_raw_bitbucket_api_deployments"
	var bitbucket impl.Bitbucket
	dataflowTester := e2ehelper.NewDataFlowTester(t, "bitbucket", bitbucket)
	dataflowTester.Cfg.Set("API_REQUESTS_PER_HOUR", 360000)
	dataflowTester.FlushRawTable(rawTable)
	dataflowTester.FlushTabler(&coremodels.CollectorLatestState{})
	dataflowTester.FlushTabler(&coremodels.SubtaskState{})
	dataflowTester.FlushTabler(&models.BitbucketDeployment{})
	dataflowTester.FlushTabler(&models.BitbucketPipeline{})
	dataflowTester.FlushTabler(&models.BitbucketRepo{})
	dataflowTester.ImportCsvIntoTabler("./snapshot_tables/_tool_bitbucket_repos_for_deployment.csv", &models.BitbucketRepo{})
	dataflowTester.FlushTabler(&devops.CicdDeploymentCommit{})
	dataflowTester.FlushTabler(&devops.CICDDeployment{})

	newest := time.Now().Add(-time.Hour)
	at := func(age time.Duration) *time.Time { started := newest.Add(-age); return &started }
	fake := &fakeDeployments{list: []fakeDeployment{
		{id: 1000, state: "UNDEPLOYED"},
		{id: 1001, state: "UNDEPLOYED"},
		{id: 1002, state: "IN_PROGRESS", started: at(0)},
	}}
	for i := 0; i < 400; i++ { // one every 6 hours, so 100 days of history
		fake.list = append(fake.list, fakeDeployment{
			id: i, state: "COMPLETED", result: "SUCCESSFUL", started: at(time.Duration(i+1) * 6 * time.Hour),
		})
	}
	server := httptest.NewServer(fake)
	defer server.Close()
	basicRes := runner.CreateBasicRes(dataflowTester.Cfg, dataflowTester.Log, dataflowTester.Db)

	timeAfter := time.Now().Add(-10 * 24 * time.Hour).Truncate(time.Second) // MySQL rounds, and a later stored date means a full read
	run := func() int {
		fake.requests.Store(0)
		taskData := &tasks.BitbucketTaskData{Options: &tasks.BitbucketOptions{ConnectionId: 1, FullName: "likyh/likyhphp"}}
		for _, subtask := range []plugin.SubTaskMeta{
			tasks.CollectApiDeploymentsMeta, tasks.ExtractApiDeploymentsMeta, tasks.ConvertiDeploymentMeta,
		} {
			ctx := contextimpl.NewStandaloneSubTaskContext(context.Background(), basicRes, "bitbucket", taskData, subtask.Name,
				&coremodels.SyncPolicy{TimeAfter: &timeAfter})
			apiClient, err := api.NewApiClient(context.Background(), server.URL+"/", nil, 0, "", basicRes)
			require.Nil(t, err)
			taskData.ApiClient, err = api.CreateAsyncApiClient(ctx.TaskContext(), apiClient, nil)
			require.Nil(t, err)
			require.Nil(t, subtask.EntryPoint(ctx))
			taskData.ApiClient.Release()
		}
		return int(fake.requests.Load())
	}
	count := func(table string, clauses ...dal.Clause) int {
		n, err := dataflowTester.Dal.Count(append([]dal.Clause{dal.From(table)}, clauses...)...)
		require.Nil(t, err)
		return int(n)
	}
	result := func(id int) string {
		var commit devops.CicdDeploymentCommit
		err := dataflowTester.Dal.First(&commit, dal.Where("id = ?", fmt.Sprintf("bitbucket:BitbucketDeployment:1:{%d}", id)))
		require.Nil(t, err)
		return commit.Result
	}

	assert.Equal(t, 5, run(), "the first run reads every page")
	assert.Equal(t, 401, count("_tool_bitbucket_deployments"), "all the history, also from before timeAfter, but no undeployed release")
	assert.Equal(t, 401, count("cicd_deployment_commits"), "converted although DevLake holds none of the pipelines")
	assert.Equal(t, 401, count("cicd_deployments"))
	assert.Equal(t, "", result(1002))

	fake.list[1] = fakeDeployment{id: 1001, state: "COMPLETED", result: "SUCCESSFUL", started: at(-time.Minute)}
	fake.list[2] = fakeDeployment{id: 1002, state: "COMPLETED", result: "FAILED", started: at(0)}
	rawBefore := count(rawTable)

	assert.Equal(t, 2, run(), "the next run stops at the first page that reaches older deployments")
	assert.Equal(t, 121, count(rawTable)-rawBefore, "and collects only the last 30 days")
	assert.Equal(t, 402, count("_tool_bitbucket_deployments"), "older deployments stay")
	assert.Equal(t, 402, count("cicd_deployment_commits"))
	assert.Equal(t, "SUCCESS", result(1001), "an old release deployed later is found")
	assert.Equal(t, "FAILURE", result(1002), "COMPLETED is not a success by itself")
}
