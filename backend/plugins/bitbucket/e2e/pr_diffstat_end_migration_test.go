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
	"fmt"
	"testing"
	"time"

	coremodels "github.com/apache/devlake/core/models"
	"github.com/apache/devlake/core/runner"
	"github.com/apache/devlake/helpers/e2ehelper"
	helper "github.com/apache/devlake/helpers/pluginhelper/api"
	"github.com/apache/devlake/plugins/bitbucket/impl"
	"github.com/apache/devlake/plugins/bitbucket/models"
	"github.com/apache/devlake/plugins/bitbucket/models/migrationscripts"
	"github.com/apache/devlake/plugins/bitbucket/tasks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "Re-transform Data" after the upgrade reads the diffstats stored before it.
func TestPrDiffstatStoredWithoutEndRowSurvivesReTransform(t *testing.T) {
	var plugin impl.Bitbucket
	dataflowTester := e2ehelper.NewDataFlowTester(t, "bitbucket", plugin)
	taskData := prDiffstatTaskData()
	dataflowTester.FlushTabler(&coremodels.SubtaskState{})
	dataflowTester.FlushTabler(&models.BitbucketPrFile{})
	dataflowTester.ImportCsvIntoRawTable("./raw_tables/_raw_bitbucket_api_pull_request_diffstats.csv", rawPrDiffstatTable)
	template := &helper.RawData{}
	require.NoError(t, dataflowTester.Db.Table(rawPrDiffstatTable).First(template).Error)
	require.NoError(t, dataflowTester.Db.Migrator().DropTable(rawPrDiffstatTable))
	require.NoError(t, dataflowTester.Db.Table(rawPrDiffstatTable).AutoMigrate(&helper.RawData{}))

	older := time.Now().Add(-time.Hour).Truncate(time.Second)
	newer := older.Add(time.Minute)
	for _, row := range []struct {
		pullRequest int
		at          time.Time
		page, path  string
	}{
		{1, older, "", "src/Old.php"},
		{1, newer, "", "src/A.php"},
		{2, newer, "", "src/Other.php"},
		{1, newer.Add(time.Second), "?page=2", "src/B.php"},
	} {
		require.NoError(t, dataflowTester.Db.Table(rawPrDiffstatTable).Create(&helper.RawData{
			Params:    template.Params,
			Data:      []byte(fmt.Sprintf(`{"lines_added":1,"lines_removed":2,"status":"modified","new":{"path":%q}}`, row.path)),
			Url:       "https://api.bitbucket.org/2.0/repositories/a/b/diffstat/x" + row.page,
			Input:     []byte(fmt.Sprintf(`{"BitbucketId":%d}`, row.pullRequest)),
			CreatedAt: row.at,
		}).Error)
	}

	basicRes := runner.CreateBasicRes(dataflowTester.Cfg, dataflowTester.Log, dataflowTester.Db)
	for _, script := range migrationscripts.All() {
		if script.Version() == 20261229200000 {
			require.Nil(t, script.Up(basicRes))
		}
	}

	dataflowTester.Subtask(tasks.ExtractApiPrDiffstatsMeta, taskData)
	assert.Equal(t, map[string][2]int{"src/A.php": {1, 2}, "src/B.php": {1, 2}}, prFileLines(t, dataflowTester, 1))
	assert.Equal(t, map[string][2]int{"src/Other.php": {1, 2}}, prFileLines(t, dataflowTester, 2))
}
