// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import "github.com/justinjdev/outis/internal/actions"

type (
	Job        = actions.Job
	JobManager = actions.JobManager
)

const (
	JobStatusCompleted = actions.JobStatusCompleted
	JobStatusCancelled = actions.JobStatusCancelled
	JobStatusPaused    = actions.JobStatusPaused
)

func NewJobManager() *JobManager { return actions.NewJobManager() }
