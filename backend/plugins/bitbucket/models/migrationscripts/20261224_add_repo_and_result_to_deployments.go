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
	"github.com/apache/devlake/core/errors"
	"github.com/apache/devlake/core/plugin"
)

var _ plugin.MigrationScript = (*addRepoAndResultToDeployments)(nil)

type deployment20261224 struct {
	RepoId string `gorm:"index;type:varchar(255)"`
	Result string `gorm:"type:varchar(100)"`
}

func (deployment20261224) TableName() string {
	return "_tool_bitbucket_deployments"
}

type addRepoAndResultToDeployments struct{}

// Up also removes the releases that were never deployed: a scope that has nothing else converts no rows, so its old
// ones would stay. Collecting again fills the new columns.
func (*addRepoAndResultToDeployments) Up(basicRes context.BasicRes) errors.Error {
	db := basicRes.GetDal()
	if err := db.AutoMigrate(&deployment20261224{}); err != nil {
		return err
	}
	for _, statement := range []string{
		"DELETE FROM _tool_bitbucket_deployments WHERE started_on IS NULL",
		"DELETE FROM cicd_deployment_commits WHERE id LIKE 'bitbucket:BitbucketDeployment:%' AND started_date IS NULL",
		"DELETE FROM cicd_deployments WHERE id LIKE 'bitbucket:BitbucketDeployment:%' AND started_date IS NULL",
	} {
		if err := db.Exec(statement); err != nil {
			return err
		}
	}
	return nil
}

func (*addRepoAndResultToDeployments) Version() uint64 {
	return 20261224200000
}

func (*addRepoAndResultToDeployments) Name() string {
	return "add repo_id and result to _tool_bitbucket_deployments, drop releases never deployed"
}
